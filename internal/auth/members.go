package auth

import (
	"net/http"
	"time"

	"github.com/garrett-buryska/ollin/internal/db"
)

// MemberSummary is the Admin-facing representation of a Household Member.
type MemberSummary struct {
	ID           string     `json:"id"`
	Username     string     `json:"username"`
	Role         Role       `json:"role"`
	DisabledAt   *time.Time `json:"disabled_at,omitempty"`
	TotpEnrolled bool       `json:"totp_enrolled"`
	PasskeyCount int        `json:"passkey_count"`
	CreatedAt    time.Time  `json:"created_at"`
}

// ListMembers returns all Household Members with their 2FA/Passkey status.
func (h *Handler) ListMembers(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireAdmin(w, r); !ok {
		return
	}

	rows, err := h.pool.Query(r.Context(), `
		SELECT m.id::text, m.username, m.role, m.disabled_at,
		       m.totp_enrolled_at IS NOT NULL,
		       (SELECT count(*) FROM passkeys p WHERE p.member_id = m.id)::int,
		       m.created_at
		FROM members m
		ORDER BY m.created_at ASC
	`)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()

	members := make([]MemberSummary, 0)
	for rows.Next() {
		var m MemberSummary
		if err := rows.Scan(&m.ID, &m.Username, &m.Role, &m.DisabledAt, &m.TotpEnrolled, &m.PasskeyCount, &m.CreatedAt); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "database error")
			return
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

// DisableMember disables a Member and revokes all of their active sessions.
func (h *Handler) DisableMember(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	targetID := r.PathValue("id")
	if targetID == info.Member.ID {
		writeJSONError(w, http.StatusBadRequest, "cannot disable your own account")
		return
	}

	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var targetUsername string
	err = tx.QueryRow(r.Context(), `
		UPDATE members SET disabled_at = now(), updated_at = now()
		WHERE id = $1
		RETURNING username
	`, targetID).Scan(&targetUsername)
	if err != nil {
		if err.Error() == "no rows in result set" {
			writeJSONError(w, http.StatusNotFound, "member not found")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid member id")
		return
	}

	if _, err := tx.Exec(r.Context(), `DELETE FROM sessions WHERE member_id = $1`, targetID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "admin.member.disabled", "member", targetID, targetUsername, nil)

	w.WriteHeader(http.StatusNoContent)
}

// EnableMember re-enables a disabled Member.
func (h *Handler) EnableMember(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	targetID := r.PathValue("id")
	var targetUsername string
	err := h.pool.QueryRow(r.Context(), `
		UPDATE members SET disabled_at = NULL, updated_at = now()
		WHERE id = $1
		RETURNING username
	`, targetID).Scan(&targetUsername)
	if err != nil {
		if err.Error() == "no rows in result set" {
			writeJSONError(w, http.StatusNotFound, "member not found")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid member id")
		return
	}

	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "admin.member.enabled", "member", targetID, targetUsername, nil)

	w.WriteHeader(http.StatusNoContent)
}

// DeleteMember permanently removes a Member and cascades their sessions, passkeys, and recovery codes.
func (h *Handler) DeleteMember(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	targetID := r.PathValue("id")
	if targetID == info.Member.ID {
		writeJSONError(w, http.StatusBadRequest, "cannot delete your own account")
		return
	}

	var targetUsername string
	err := h.pool.QueryRow(r.Context(), `DELETE FROM members WHERE id = $1 RETURNING username`, targetID).Scan(&targetUsername)
	if err != nil {
		if err.Error() == "no rows in result set" {
			writeJSONError(w, http.StatusNotFound, "member not found")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid member id")
		return
	}

	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "admin.member.deleted", "member", targetID, targetUsername, nil)

	w.WriteHeader(http.StatusNoContent)
}

// ResetMemberAuth clears a Member's TOTP secret, recovery codes, passkeys, and active sessions.
func (h *Handler) ResetMemberAuth(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}

	targetID := r.PathValue("id")

	tx, err := h.pool.Begin(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var targetUsername string
	if err := tx.QueryRow(r.Context(), `SELECT username FROM members WHERE id = $1`, targetID).Scan(&targetUsername); err != nil {
		if err.Error() == "no rows in result set" {
			writeJSONError(w, http.StatusNotFound, "member not found")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid member id")
		return
	}

	if err := db.ClearMemberAuth(r.Context(), tx, targetID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "admin.member.reset_auth", "member", targetID, targetUsername, nil)

	w.WriteHeader(http.StatusNoContent)
}
