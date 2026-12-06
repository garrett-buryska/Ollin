package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"
)

const challengeTTL = 5 * time.Minute

// PasskeySummary is the public metadata for a registered Passkey.
type PasskeySummary struct {
	ID         string     `json:"id"`
	Label      string     `json:"label"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type webauthnMember struct {
	member      Member
	credentials []webauthn.Credential
}

func (m webauthnMember) WebAuthnID() []byte {
	return []byte(m.member.ID)
}

func (m webauthnMember) WebAuthnName() string {
	return m.member.Username
}

func (m webauthnMember) WebAuthnDisplayName() string {
	return m.member.Username
}

func (m webauthnMember) WebAuthnCredentials() []webauthn.Credential {
	return m.credentials
}

func (h *Handler) newWebAuthn() (*webauthn.WebAuthn, error) {
	rpID := strings.TrimSpace(h.cfg.RPID)
	if rpID == "" {
		if d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(h.cfg.Domain)), "."); d != "" {
			rpID = d
		} else {
			rpID = config.DefaultRPID(h.cfg.Origin)
		}
	}
	return webauthn.New(&webauthn.Config{
		RPID:          rpID,
		RPDisplayName: "Ollin",
		RPOrigins:     h.cfg.EffectiveOrigins(),
	})
}

func (h *Handler) storeWebAuthnChallenge(ctx context.Context, memberID *string, kind string, sessionData *webauthn.SessionData) (string, error) {
	sessionJSON, err := json.Marshal(sessionData)
	if err != nil {
		return "", err
	}
	var challengeID string
	err = h.pool.QueryRow(ctx, `
		INSERT INTO webauthn_challenges (member_id, kind, session_data, expires_at)
		VALUES ($1, $2, $3, $4)
		RETURNING id::text
	`, memberID, kind, sessionJSON, time.Now().UTC().Add(challengeTTL)).Scan(&challengeID)
	return challengeID, err
}

func (h *Handler) consumeWebAuthnChallenge(ctx context.Context, challengeID string, memberID *string, kind string) (webauthn.SessionData, error) {
	var sessionJSON []byte
	var err error
	if memberID != nil {
		err = h.pool.QueryRow(ctx, `
			DELETE FROM webauthn_challenges
			WHERE id = $1 AND member_id = $2 AND kind = $3 AND expires_at > now()
			RETURNING session_data
		`, challengeID, *memberID, kind).Scan(&sessionJSON)
	} else {
		err = h.pool.QueryRow(ctx, `
			DELETE FROM webauthn_challenges
			WHERE id = $1 AND kind = $2 AND expires_at > now()
			RETURNING session_data
		`, challengeID, kind).Scan(&sessionJSON)
	}
	if err != nil {
		return webauthn.SessionData{}, err
	}
	var sessionData webauthn.SessionData
	if err := json.Unmarshal(sessionJSON, &sessionData); err != nil {
		return webauthn.SessionData{}, err
	}
	return sessionData, nil
}

func (h *Handler) loadMemberCredentials(ctx context.Context, memberID string) ([]webauthn.Credential, error) {
	rows, err := h.pool.Query(ctx, `
		SELECT credential
		FROM passkeys
		WHERE member_id = $1
		ORDER BY created_at ASC
	`, memberID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var creds []webauthn.Credential
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var cred webauthn.Credential
		if err := json.Unmarshal(raw, &cred); err != nil {
			return nil, err
		}
		creds = append(creds, cred)
	}
	return creds, rows.Err()
}

// PasskeyRegisterBegin starts a WebAuthn registration ceremony for an authenticated Member.
func (h *Handler) PasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r, SessionAuthenticated)
	if !ok {
		return
	}

	wa, err := h.newWebAuthn()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "webauthn configuration error")
		return
	}

	creds, err := h.loadMemberCredentials(r.Context(), info.Member.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	member := webauthnMember{
		member:      info.Member,
		credentials: creds,
	}

	creation, sessionData, err := wa.BeginRegistration(
		member,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
			UserVerification: protocol.VerificationPreferred,
		}),
	)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to start passkey registration")
		return
	}

	challengeID, err := h.storeWebAuthnChallenge(r.Context(), &info.Member.ID, "register", sessionData)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to store challenge")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"challenge_id": challengeID,
		"publicKey":    creation.Response,
	})
}

// PasskeyRegisterFinish verifies a WebAuthn attestation response and stores the Passkey.
func (h *Handler) PasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r, SessionAuthenticated)
	if !ok {
		return
	}

	var req struct {
		ChallengeID string          `json:"challenge_id"`
		Label       string          `json:"label"`
		Credential  json.RawMessage `json:"credential"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	label := strings.TrimSpace(req.Label)
	if label == "" {
		writeJSONError(w, http.StatusBadRequest, "label is required")
		return
	}
	if len(label) > 100 {
		writeJSONError(w, http.StatusBadRequest, "label must be 100 characters or fewer")
		return
	}
	if req.ChallengeID == "" || len(req.Credential) == 0 {
		writeJSONError(w, http.StatusBadRequest, "challenge_id and credential are required")
		return
	}

	sessionData, err := h.consumeWebAuthnChallenge(r.Context(), req.ChallengeID, &info.Member.ID, "register")
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusBadRequest, "invalid or expired challenge")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	wa, err := h.newWebAuthn()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "webauthn configuration error")
		return
	}

	parsed, err := protocol.ParseCredentialCreationResponseBytes(req.Credential)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid passkey attestation")
		return
	}

	creds, err := h.loadMemberCredentials(r.Context(), info.Member.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	cred, err := wa.CreateCredential(webauthnMember{
		member:      info.Member,
		credentials: creds,
	}, sessionData, parsed)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "passkey verification failed")
		return
	}

	credJSON, err := json.Marshal(cred)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to encode passkey")
		return
	}

	var summary PasskeySummary
	err = h.pool.QueryRow(r.Context(), `
		INSERT INTO passkeys (member_id, credential_id, credential, label)
		VALUES ($1, $2, $3, $4)
		RETURNING id::text, label, created_at, last_used_at
	`, info.Member.ID, cred.ID, credJSON, label).Scan(&summary.ID, &summary.Label, &summary.CreatedAt, &summary.LastUsedAt)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to store passkey")
		return
	}

	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "auth.passkey.registered", "passkey", summary.ID, summary.Label, nil)

	writeJSON(w, http.StatusCreated, summary)
}

// PasskeyList returns all registered Passkeys for the authenticated Member.
func (h *Handler) PasskeyList(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r, SessionAuthenticated)
	if !ok {
		return
	}

	rows, err := h.pool.Query(r.Context(), `
		SELECT id::text, label, created_at, last_used_at
		FROM passkeys
		WHERE member_id = $1
		ORDER BY created_at ASC
	`, info.Member.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()

	passkeys := []PasskeySummary{}
	for rows.Next() {
		var p PasskeySummary
		if err := rows.Scan(&p.ID, &p.Label, &p.CreatedAt, &p.LastUsedAt); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "database error")
			return
		}
		passkeys = append(passkeys, p)
	}
	if err := rows.Err(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"passkeys": passkeys,
	})
}

// PasskeyDelete removes a registered Passkey owned by the authenticated Member.
func (h *Handler) PasskeyDelete(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r, SessionAuthenticated)
	if !ok {
		return
	}

	id := r.PathValue("id")
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "passkey id is required")
		return
	}

	tag, err := h.pool.Exec(r.Context(), `
		DELETE FROM passkeys
		WHERE id = $1 AND member_id = $2
	`, id, info.Member.ID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid passkey id")
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSONError(w, http.StatusNotFound, "passkey not found")
		return
	}

	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "auth.passkey.deleted", "passkey", id, "", nil)

	w.WriteHeader(http.StatusNoContent)
}

// PasskeyLoginBegin starts a discoverable WebAuthn assertion ceremony for passwordless login.
func (h *Handler) PasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	wa, err := h.newWebAuthn()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "webauthn configuration error")
		return
	}

	assertion, sessionData, err := wa.BeginDiscoverableLogin(
		webauthn.WithUserVerification(protocol.VerificationPreferred),
	)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to start passkey login")
		return
	}

	challengeID, err := h.storeWebAuthnChallenge(r.Context(), nil, "login", sessionData)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to store challenge")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"challenge_id": challengeID,
		"publicKey":    assertion.Response,
	})
}

// PasskeyLoginFinish verifies a WebAuthn assertion and issues an authenticated session cookie.
func (h *Handler) PasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChallengeID string          `json:"challenge_id"`
		Credential  json.RawMessage `json:"credential"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.ChallengeID == "" || len(req.Credential) == 0 {
		writeJSONError(w, http.StatusBadRequest, "challenge_id and credential are required")
		return
	}

	sessionData, err := h.consumeWebAuthnChallenge(r.Context(), req.ChallengeID, nil, "login")
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusBadRequest, "invalid or expired challenge")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	wa, err := h.newWebAuthn()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "webauthn configuration error")
		return
	}

	parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid passkey assertion")
		return
	}

	var matchedMember Member
	verifiedMember, cred, err := wa.ValidatePasskeyLogin(func(rawID, userHandle []byte) (webauthn.User, error) {
		var m Member
		err := h.pool.QueryRow(r.Context(), `
			SELECT m.id::text, m.username, m.role
			FROM passkeys p
			JOIN members m ON m.id = p.member_id
			WHERE p.credential_id = $1 AND m.disabled_at IS NULL
		`, rawID).Scan(&m.ID, &m.Username, &m.Role)
		if err != nil {
			return nil, err
		}
		if len(userHandle) > 0 && string(userHandle) != m.ID {
			return nil, errors.New("user handle mismatch")
		}
		creds, err := h.loadMemberCredentials(r.Context(), m.ID)
		if err != nil {
			return nil, err
		}
		matchedMember = m
		return webauthnMember{member: m, credentials: creds}, nil
	}, sessionData, parsed)
	if err != nil || verifiedMember == nil || cred == nil {
		h.recordSecurityAudit(r.Context(), nil, "", "auth.passkey.login.failed", "member", "", "", nil)
		writeJSONError(w, http.StatusUnauthorized, "passkey authentication failed")
		return
	}

	if updatedJSON, err := json.Marshal(cred); err == nil {
		_, _ = h.pool.Exec(r.Context(), `
			UPDATE passkeys
			SET credential = $1, last_used_at = now()
			WHERE credential_id = $2 AND member_id = $3
		`, updatedJSON, cred.ID, matchedMember.ID)
	}

	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	expiresAt := time.Now().UTC().Add(sessionDuration)
	if _, err := h.pool.Exec(r.Context(), `
		INSERT INTO sessions (token_hash, member_id, state, expires_at)
		VALUES ($1, $2, $3, $4)
	`, tokenHash, matchedMember.ID, string(SessionAuthenticated), expiresAt); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to store session")
		return
	}

	h.setSessionCookie(w, r, rawToken, expiresAt, int(sessionDuration.Seconds()))
	h.recordSecurityAudit(r.Context(), &matchedMember, matchedMember.Username, "auth.passkey.login.success", "member", matchedMember.ID, matchedMember.Username, nil)

	writeJSON(w, http.StatusOK, map[string]any{
		"status": SessionAuthenticated,
		"member": matchedMember,
	})
}
