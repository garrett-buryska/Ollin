package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

const defaultInviteHours = 168 // 7 days

// InviteStatus represents the lifecycle state of an Invite.
type InviteStatus string

const (
	InvitePending InviteStatus = "pending"
	InviteUsed    InviteStatus = "used"
	InviteRevoked InviteStatus = "revoked"
	InviteExpired InviteStatus = "expired"
)

// InviteSummary is the Admin-facing representation of a Household Invite.
type InviteSummary struct {
	ID             string       `json:"id"`
	Status         InviteStatus `json:"status"`
	ExpiresAt      time.Time    `json:"expires_at"`
	CreatedAt      time.Time    `json:"created_at"`
	UsedAt         *time.Time   `json:"used_at,omitempty"`
	UsedByUsername *string      `json:"used_by_username,omitempty"`
	RevokedAt      *time.Time   `json:"revoked_at,omitempty"`
}

func (h *Handler) requireAdmin(w http.ResponseWriter, r *http.Request) (sessionInfo, bool) {
	info, ok := h.requireSession(w, r, SessionAuthenticated)
	if !ok {
		return sessionInfo{}, false
	}
	if info.Member.Role != RoleAdmin {
		writeJSONError(w, http.StatusForbidden, "admin privileges required")
		return sessionInfo{}, false
	}
	return info, true
}

func inviteStatus(expiresAt time.Time, usedAt, revokedAt *time.Time) InviteStatus {
	if usedAt != nil {
		return InviteUsed
	}
	if revokedAt != nil {
		return InviteRevoked
	}
	if !expiresAt.After(time.Now().UTC()) {
		return InviteExpired
	}
	return InvitePending
}

// CreateInvite generates a new single-use, expiring Household Invite.
func (h *Handler) CreateInvite(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	var req struct {
		ExpiresInHours int `json:"expires_in_hours"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}

	hours := req.ExpiresInHours
	if hours <= 0 {
		hours = defaultInviteHours
	}
	if hours > 24*30 {
		hours = 24 * 30
	}

	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to generate invite")
		return
	}

	expiresAt := time.Now().UTC().Add(time.Duration(hours) * time.Hour)
	var inv InviteSummary
	err = h.pool.QueryRow(r.Context(), `
		INSERT INTO invites (token_hash, created_by, expires_at)
		VALUES ($1, $2, $3)
		RETURNING id::text, expires_at, created_at
	`, tokenHash, info.Member.ID, expiresAt).Scan(&inv.ID, &inv.ExpiresAt, &inv.CreatedAt)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create invite")
		return
	}
	inv.Status = InvitePending
	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "admin.invite.created", "invite", inv.ID, "", map[string]any{"expires_in_hours": hours})

	writeJSON(w, http.StatusCreated, map[string]any{
		"token":       rawToken,
		"invite_path": "/invite/" + rawToken,
		"invite":      inv,
	})
}

// ListInvites returns all Household Invites ordered by creation time descending.
func (h *Handler) ListInvites(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	rows, err := h.pool.Query(r.Context(), `
		SELECT i.id::text, i.expires_at, i.created_at, i.used_at, m.username, i.revoked_at
		FROM invites i
		LEFT JOIN members m ON m.id = i.used_by
		ORDER BY i.created_at DESC
	`)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()

	invites := make([]InviteSummary, 0)
	for rows.Next() {
		var inv InviteSummary
		if err := rows.Scan(&inv.ID, &inv.ExpiresAt, &inv.CreatedAt, &inv.UsedAt, &inv.UsedByUsername, &inv.RevokedAt); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "database error")
			return
		}
		inv.Status = inviteStatus(inv.ExpiresAt, inv.UsedAt, inv.RevokedAt)
		invites = append(invites, inv)
	}
	if err := rows.Err(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"invites": invites})
}

// RevokeInvite marks an unused, unrevoked Invite as revoked.
func (h *Handler) RevokeInvite(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	inviteID := r.PathValue("id")
	tag, err := h.pool.Exec(r.Context(), `
		UPDATE invites
		SET revoked_at = now()
		WHERE id = $1 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > now()
	`, inviteID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid invite id")
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSONError(w, http.StatusNotFound, "invite not found or already used")
		return
	}

	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "admin.invite.revoked", "invite", inviteID, "", nil)

	w.WriteHeader(http.StatusNoContent)
}

// GetInvite validates an Invite token without consuming it.
func (h *Handler) GetInvite(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	if token == "" {
		writeJSONError(w, http.StatusNotFound, "invite not found")
		return
	}

	var expiresAt time.Time
	var usedAt, revokedAt *time.Time
	err := h.pool.QueryRow(r.Context(), `
		SELECT expires_at, used_at, revoked_at
		FROM invites
		WHERE token_hash = $1
	`, hashToken(token)).Scan(&expiresAt, &usedAt, &revokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "invite not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	status := inviteStatus(expiresAt, usedAt, revokedAt)
	if status != InvitePending {
		writeJSONError(w, http.StatusGone, "invite is "+string(status))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"valid":      true,
		"expires_at": expiresAt,
	})
}

// AcceptInvite redeems a single-use Invite, creates a new Member, and starts a TOTP enrollment session.
func (h *Handler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.PathValue("token"))
	if token == "" {
		writeJSONError(w, http.StatusNotFound, "invite not found")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	username := strings.TrimSpace(req.Username)
	if username == "" {
		writeJSONError(w, http.StatusBadRequest, "username is required")
		return
	}
	if len(req.Password) < 8 {
		writeJSONError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}

	passwordHash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}

	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var inviteID string
	var expiresAt time.Time
	var usedAt, revokedAt *time.Time
	err = tx.QueryRow(r.Context(), `
		SELECT id::text, expires_at, used_at, revoked_at
		FROM invites
		WHERE token_hash = $1
		FOR UPDATE
	`, hashToken(token)).Scan(&inviteID, &expiresAt, &usedAt, &revokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "invite not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	if status := inviteStatus(expiresAt, usedAt, revokedAt); status != InvitePending {
		writeJSONError(w, http.StatusGone, "invite is "+string(status))
		return
	}

	var member Member
	err = tx.QueryRow(r.Context(), `
		INSERT INTO members (username, password_hash, role)
		VALUES ($1, $2, 'member')
		RETURNING id::text, username, role
	`, username, string(passwordHash)).Scan(&member.ID, &member.Username, &member.Role)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeJSONError(w, http.StatusConflict, "username is already taken")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to create member")
		return
	}

	if _, err := tx.Exec(r.Context(), `
		UPDATE invites
		SET used_at = now(), used_by = $2
		WHERE id = $1
	`, inviteID, member.ID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to redeem invite")
		return
	}

	rawToken, sessionHash, err := generateSessionToken()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	sessionExpiresAt := time.Now().UTC().Add(pendingSessionDuration)
	if _, err := tx.Exec(r.Context(), `
		INSERT INTO sessions (token_hash, member_id, state, expires_at)
		VALUES ($1, $2, $3, $4)
	`, sessionHash, member.ID, string(SessionTOTPEnrollRequired), sessionExpiresAt); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to store session")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to complete onboarding")
		return
	}

	h.setSessionCookie(w, r, rawToken, sessionExpiresAt, int(pendingSessionDuration.Seconds()))
	h.recordSecurityAudit(r.Context(), &member, member.Username, "invite.accepted", "invite", inviteID, member.Username, nil)

	writeJSON(w, http.StatusCreated, map[string]any{
		"status": SessionTOTPEnrollRequired,
		"member": member,
	})
}
