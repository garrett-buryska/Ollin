package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/garrett-buryska/ollin/internal/audit"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pquerna/otp/totp"
	"github.com/skip2/go-qrcode"
	"golang.org/x/crypto/bcrypt"
)

const (
	SessionCookieName      = "ollin_session"
	sessionDuration        = 30 * 24 * time.Hour
	pendingSessionDuration = 15 * time.Minute
	recoveryCodeCount      = 8
)

// SessionState represents the authentication stage of a session.
type SessionState string

const (
	SessionAuthenticated      SessionState = "authenticated"
	SessionTOTPEnrollRequired SessionState = "totp_enroll_required"
	SessionTOTPVerifyRequired SessionState = "totp_verify_required"
)

// Role represents a Member's permission level in the Household.
type Role string

const (
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

// Member represents an authenticated Household Member.
type Member struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     Role   `json:"role"`
}

// Handler serves authentication HTTP endpoints.
type Handler struct {
	pool  *pgxpool.Pool
	cfg   config.Config
	audit *audit.Store
}

// NewHandler creates an auth Handler.
func NewHandler(pool *pgxpool.Pool, cfg config.Config) *Handler {
	return &Handler{pool: pool, cfg: cfg, audit: audit.NewStore(pool)}
}

// Login authenticates a Member by username and password and sets a session cookie.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	var member Member
	var passwordHash string
	var totpEnrolled bool
	err := h.pool.QueryRow(r.Context(), `
		SELECT id::text, username, role, password_hash, totp_enrolled_at IS NOT NULL
		FROM members
		WHERE username = $1 AND disabled_at IS NULL
	`, strings.TrimSpace(req.Username)).Scan(&member.ID, &member.Username, &member.Role, &passwordHash, &totpEnrolled)
	if errors.Is(err, pgx.ErrNoRows) {
		h.recordSecurityAudit(r.Context(), nil, strings.TrimSpace(req.Username), "auth.login.failed", "member", "", strings.TrimSpace(req.Username), nil)
		writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)); err != nil {
		h.recordSecurityAudit(r.Context(), &member, member.Username, "auth.login.failed", "member", member.ID, member.Username, nil)
		writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	state := SessionTOTPEnrollRequired
	if totpEnrolled {
		state = SessionTOTPVerifyRequired
	}

	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	expiresAt := time.Now().UTC().Add(pendingSessionDuration)
	if _, err := h.pool.Exec(r.Context(), `
		INSERT INTO sessions (token_hash, member_id, state, expires_at)
		VALUES ($1, $2, $3, $4)
	`, tokenHash, member.ID, string(state), expiresAt); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to store session")
		return
	}

	h.setSessionCookie(w, r, rawToken, expiresAt, int(pendingSessionDuration.Seconds()))
	h.recordSecurityAudit(r.Context(), &member, member.Username, "auth.login.success", "member", member.ID, member.Username, map[string]any{"method": "password"})

	writeJSON(w, http.StatusOK, map[string]any{
		"status": state,
		"member": member,
	})
}

type sessionInfo struct {
	TokenHash string
	RawToken  string
	State     SessionState
	Member    Member
}

func (h *Handler) lookupSession(r *http.Request) (sessionInfo, error) {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		return sessionInfo{}, pgx.ErrNoRows
	}

	tokenHash := hashToken(cookie.Value)
	info := sessionInfo{
		TokenHash: tokenHash,
		RawToken:  cookie.Value,
	}

	err = h.pool.QueryRow(r.Context(), `
		SELECT m.id::text, m.username, m.role, s.state
		FROM sessions s
		JOIN members m ON m.id = s.member_id
		WHERE s.token_hash = $1
		  AND s.expires_at > now()
		  AND m.disabled_at IS NULL
	`, tokenHash).Scan(&info.Member.ID, &info.Member.Username, &info.Member.Role, &info.State)
	if err != nil {
		return sessionInfo{}, err
	}
	return info, nil
}

func (h *Handler) requireSession(w http.ResponseWriter, r *http.Request, allowedStates ...SessionState) (sessionInfo, bool) {
	info, err := h.lookupSession(r)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
		return sessionInfo{}, false
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return sessionInfo{}, false
	}

	if len(allowedStates) > 0 {
		matched := false
		for _, s := range allowedStates {
			if info.State == s {
				matched = true
				break
			}
		}
		if !matched {
			writeJSONError(w, http.StatusForbidden, "session state does not allow this action")
			return sessionInfo{}, false
		}
	}

	return info, true
}

// RequireAuthenticated verifies that the request carries a valid, fully
// authenticated session cookie and returns the corresponding Member.
func (h *Handler) RequireAuthenticated(w http.ResponseWriter, r *http.Request) (Member, bool) {
	info, ok := h.requireSession(w, r, SessionAuthenticated)
	if !ok {
		return Member{}, false
	}
	return info.Member, true
}

// Me returns the currently authenticated Member and session state from the session cookie.
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": info.State,
		"member": info.Member,
	})
}

// Verify validates the Member's session for reverse-proxy forward_auth requests,
// returning 200 OK with identity headers when authenticated, 401 for API/XHR requests,
// or 302 Found to the Ollin login page for browser navigations.
func (h *Handler) Verify(w http.ResponseWriter, r *http.Request) {
	info, err := h.lookupSession(r)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	if err == nil && info.State == SessionAuthenticated {
		w.Header().Set("X-Ollin-Member-ID", info.Member.ID)
		w.Header().Set("X-Ollin-Username", info.Member.Username)
		w.Header().Set("X-Ollin-Role", string(info.Member.Role))
		w.WriteHeader(http.StatusOK)
		return
	}
	if isBrowserNavigation(r) {
		http.Redirect(w, r, buildLoginRedirectURL(r, h.cfg), http.StatusFound)
		return
	}
	w.WriteHeader(http.StatusUnauthorized)
}

func isBrowserNavigation(r *http.Request) bool {
	if r.Header.Get("X-Requested-With") != "" {
		return false
	}
	if secFetchMode := strings.TrimSpace(r.Header.Get("Sec-Fetch-Mode")); secFetchMode != "" {
		return strings.EqualFold(secFetchMode, "navigate")
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
}

func buildLoginRedirectURL(r *http.Request, cfg config.Config) string {
	loginBase := cfg.OllinOrigin() + "/login"
	if cfg.OllinOrigin() == "" {
		loginBase = "/login"
	}

	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" || strings.ContainsAny(host, "/?#@, \t\r\n") {
		return loginBase
	}

	proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
	if proto == "" {
		if d := strings.TrimSpace(cfg.Domain); d != "" && !strings.EqualFold(d, "localhost") {
			proto = "https"
		} else {
			proto = "http"
		}
	}
	if proto != "http" && proto != "https" {
		return loginBase
	}

	uri := r.Header.Get("X-Forwarded-Uri")
	if uri == "" {
		uri = "/"
	}
	if !strings.HasPrefix(uri, "/") {
		return loginBase
	}

	parsed, err := url.Parse(proto + "://" + host + uri)
	if err != nil || parsed.User != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return loginBase
	}
	if !cfg.IsAllowedRedirectHost(parsed.Hostname()) {
		return loginBase
	}

	return loginBase + "?redirect=" + url.QueryEscape(parsed.String())
}

// TOTPEnrollSetup generates a pending TOTP secret and an offline QR code for an un-enrolled Member.
func (h *Handler) TOTPEnrollSetup(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r, SessionTOTPEnrollRequired)
	if !ok {
		return
	}

	setup, err := h.generateAndStorePendingTOTP(r.Context(), info.Member)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to generate TOTP setup")
		return
	}

	writeJSON(w, http.StatusOK, setup)
}

// TOTPEnrollVerify validates the initial TOTP code, enables 2FA, generates backup codes, and upgrades the session.
func (h *Handler) TOTPEnrollVerify(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r, SessionTOTPEnrollRequired)
	if !ok {
		return
	}

	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	pendingSecret, ok := h.verifyPendingTOTP(w, r, info.Member.ID, req.Code)
	if !ok {
		return
	}

	codes, expiresAt, err := h.activatePendingTOTP(r.Context(), info.Member.ID, pendingSecret, info.TokenHash)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to complete enrollment")
		return
	}

	h.setSessionCookie(w, r, info.RawToken, expiresAt, int(sessionDuration.Seconds()))
	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "auth.totp.enrolled", "member", info.Member.ID, info.Member.Username, nil)

	writeJSON(w, http.StatusOK, map[string]any{
		"status":         SessionAuthenticated,
		"member":         info.Member,
		"recovery_codes": codes,
	})
}

// TOTPVerify validates a TOTP code or one-time backup recovery code for a pending login session.
func (h *Handler) TOTPVerify(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r, SessionTOTPVerifyRequired)
	if !ok {
		return
	}

	var req struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeJSONError(w, http.StatusUnauthorized, "invalid verification code")
		return
	}

	var secret *string
	if err := h.pool.QueryRow(r.Context(), `
		SELECT totp_secret FROM members WHERE id = $1
	`, info.Member.ID).Scan(&secret); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	usedRecoveryCode := false
	verified := secret != nil && totp.Validate(code, *secret)
	if !verified {
		var redeemedID string
		err := h.pool.QueryRow(r.Context(), `
			UPDATE recovery_codes
			SET used_at = now()
			WHERE id = (
				SELECT id FROM recovery_codes
				WHERE member_id = $1 AND code_hash = $2 AND used_at IS NULL
				LIMIT 1
			)
			RETURNING id::text
		`, info.Member.ID, hashToken(normalizeRecoveryCode(code))).Scan(&redeemedID)
		if err == nil && redeemedID != "" {
			verified = true
			usedRecoveryCode = true
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeJSONError(w, http.StatusInternalServerError, "database error")
			return
		}
	}

	if !verified {
		h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "auth.login.failed", "member", info.Member.ID, info.Member.Username, map[string]any{"method": "totp"})
		writeJSONError(w, http.StatusUnauthorized, "invalid verification code")
		return
	}

	expiresAt := time.Now().UTC().Add(sessionDuration)
	if _, err := h.pool.Exec(r.Context(), `
		UPDATE sessions SET state = $1, expires_at = $2 WHERE token_hash = $3
	`, string(SessionAuthenticated), expiresAt, info.TokenHash); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to upgrade session")
		return
	}

	h.setSessionCookie(w, r, info.RawToken, expiresAt, int(sessionDuration.Seconds()))
	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "auth.totp.verified", "member", info.Member.ID, info.Member.Username, map[string]any{"used_recovery_code": usedRecoveryCode})

	writeJSON(w, http.StatusOK, map[string]any{
		"status":             SessionAuthenticated,
		"member":             info.Member,
		"used_recovery_code": usedRecoveryCode,
	})
}

// TOTPRotateSetup re-authenticates the Member by password and generates a new pending TOTP secret + QR code.
func (h *Handler) TOTPRotateSetup(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r, SessionAuthenticated)
	if !ok {
		return
	}

	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if !h.verifyMemberPassword(w, r, info.Member.ID, req.Password) {
		return
	}

	setup, err := h.generateAndStorePendingTOTP(r.Context(), info.Member)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to generate TOTP setup")
		return
	}

	writeJSON(w, http.StatusOK, setup)
}

// TOTPRotateConfirm re-authenticates by password, verifies a code from the new secret, and replaces TOTP + backup codes.
func (h *Handler) TOTPRotateConfirm(w http.ResponseWriter, r *http.Request) {
	info, ok := h.requireSession(w, r, SessionAuthenticated)
	if !ok {
		return
	}

	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if !h.verifyMemberPassword(w, r, info.Member.ID, req.Password) {
		return
	}

	pendingSecret, ok := h.verifyPendingTOTP(w, r, info.Member.ID, req.Code)
	if !ok {
		return
	}

	codes, _, err := h.activatePendingTOTP(r.Context(), info.Member.ID, pendingSecret, "")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to rotate TOTP secret")
		return
	}

	h.recordSecurityAudit(r.Context(), &info.Member, info.Member.Username, "auth.totp.rotated", "member", info.Member.ID, info.Member.Username, nil)

	writeJSON(w, http.StatusOK, map[string]any{
		"recovery_codes": codes,
	})
}

func (h *Handler) verifyPendingTOTP(w http.ResponseWriter, r *http.Request, memberID, code string) (string, bool) {
	var pendingSecret *string
	if err := h.pool.QueryRow(r.Context(), `
		SELECT totp_pending_secret FROM members WHERE id = $1
	`, memberID).Scan(&pendingSecret); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return "", false
	}
	if pendingSecret == nil || !totp.Validate(strings.TrimSpace(code), *pendingSecret) {
		writeJSONError(w, http.StatusUnauthorized, "invalid TOTP code")
		return "", false
	}
	return *pendingSecret, true
}

func (h *Handler) verifyMemberPassword(w http.ResponseWriter, r *http.Request, memberID, password string) bool {
	var passwordHash string
	if err := h.pool.QueryRow(r.Context(), `
		SELECT password_hash FROM members WHERE id = $1 AND disabled_at IS NULL
	`, memberID).Scan(&passwordHash); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return false
	}
	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(password)); err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid password")
		return false
	}
	return true
}

func (h *Handler) activatePendingTOTP(ctx context.Context, memberID, pendingSecret, upgradeSessionTokenHash string) ([]string, time.Time, error) {
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		UPDATE members
		SET totp_secret = $1, totp_pending_secret = NULL, totp_enrolled_at = now(), updated_at = now()
		WHERE id = $2
	`, pendingSecret, memberID); err != nil {
		return nil, time.Time{}, err
	}

	codes, err := replaceRecoveryCodes(ctx, tx, memberID)
	if err != nil {
		return nil, time.Time{}, err
	}

	var expiresAt time.Time
	if upgradeSessionTokenHash != "" {
		expiresAt = time.Now().UTC().Add(sessionDuration)
		if _, err := tx.Exec(ctx, `
			UPDATE sessions SET state = $1, expires_at = $2 WHERE token_hash = $3
		`, string(SessionAuthenticated), expiresAt, upgradeSessionTokenHash); err != nil {
			return nil, time.Time{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, time.Time{}, err
	}
	return codes, expiresAt, nil
}

type totpSetup struct {
	Secret     string `json:"secret"`
	OtpauthURL string `json:"otpauth_url"`
	QRDataURL  string `json:"qr_data_url"`
}

func (h *Handler) generateAndStorePendingTOTP(ctx context.Context, member Member) (totpSetup, error) {
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "Ollin",
		AccountName: member.Username,
	})
	if err != nil {
		return totpSetup{}, err
	}

	pngBytes, err := qrcode.Encode(key.URL(), qrcode.Medium, 200)
	if err != nil {
		return totpSetup{}, err
	}

	if _, err := h.pool.Exec(ctx, `
		UPDATE members SET totp_pending_secret = $1, updated_at = now() WHERE id = $2
	`, key.Secret(), member.ID); err != nil {
		return totpSetup{}, err
	}

	return totpSetup{
		Secret:     key.Secret(),
		OtpauthURL: key.URL(),
		QRDataURL:  "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes),
	}, nil
}

func replaceRecoveryCodes(ctx context.Context, tx pgx.Tx, memberID string) ([]string, error) {
	if _, err := tx.Exec(ctx, `DELETE FROM recovery_codes WHERE member_id = $1`, memberID); err != nil {
		return nil, err
	}

	codes := make([]string, 0, recoveryCodeCount)
	for range recoveryCodeCount {
		buf := make([]byte, 5)
		if _, err := rand.Read(buf); err != nil {
			return nil, err
		}
		raw := strings.ToUpper(hex.EncodeToString(buf))
		formatted := raw[:5] + "-" + raw[5:]
		if _, err := tx.Exec(ctx, `
			INSERT INTO recovery_codes (member_id, code_hash) VALUES ($1, $2)
		`, memberID, hashToken(normalizeRecoveryCode(formatted))); err != nil {
			return nil, err
		}
		codes = append(codes, formatted)
	}
	return codes, nil
}

func normalizeRecoveryCode(code string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(code), "-", "")
	cleaned = strings.ReplaceAll(cleaned, " ", "")
	return strings.ToUpper(cleaned)
}

// Logout invalidates the current session in PostgreSQL and clears the session cookie.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(SessionCookieName); err == nil && cookie.Value != "" {
		var member Member
		err := h.pool.QueryRow(r.Context(), `
			DELETE FROM sessions s
			USING members m
			WHERE s.token_hash = $1 AND m.id = s.member_id
			RETURNING m.id::text, m.username, m.role
		`, hashToken(cookie.Value)).Scan(&member.ID, &member.Username, &member.Role)
		if err == nil && member.ID != "" {
			h.recordSecurityAudit(r.Context(), &member, member.Username, "auth.logout", "member", member.ID, member.Username, nil)
		}
	}

	h.setSessionCookie(w, r, "", time.Unix(0, 0), -1)

	w.WriteHeader(http.StatusNoContent)
}

// RevokeOtherSessions invalidates all PostgreSQL sessions for the current Member except the active one.
func (h *Handler) RevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	member, ok := h.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		writeJSONError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	tag, err := h.pool.Exec(r.Context(), `
		DELETE FROM sessions
		WHERE member_id = $1 AND token_hash <> $2
	`, member.ID, hashToken(cookie.Value))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to revoke other sessions")
		return
	}

	revoked := tag.RowsAffected()
	h.recordSecurityAudit(r.Context(), &member, member.Username, "auth.sessions_revoked_others", "member", member.ID, member.Username, map[string]any{
		"revoked_count": revoked,
	})

	writeJSON(w, http.StatusOK, map[string]any{"revoked_count": revoked})
}

func (h *Handler) recordSecurityAudit(ctx context.Context, actor *Member, actorUsername, action, targetType, targetID, targetLabel string, meta map[string]any) {
	if h.audit == nil {
		return
	}
	var actorID *string
	if actor != nil && actor.ID != "" {
		id := actor.ID
		actorID = &id
		if actorUsername == "" {
			actorUsername = actor.Username
		}
	}
	_ = h.audit.Record(ctx, audit.Input{
		ActorID:       actorID,
		ActorUsername: actorUsername,
		Category:      audit.CategorySecurity,
		Action:        action,
		TargetType:    targetType,
		TargetID:      targetID,
		TargetLabel:   targetLabel,
		Metadata:      meta,
	})
}

func (h *Handler) setSessionCookie(w http.ResponseWriter, r *http.Request, value string, expires time.Time, maxAge int) {
	cookie := &http.Cookie{
		Name:     SessionCookieName,
		Value:    value,
		Path:     "/",
		Expires:  expires,
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r, h.cfg),
	}
	if domain := h.cfg.CookieDomain(); domain != "" {
		cookie.Domain = domain
	}
	http.SetCookie(w, cookie)
}

func generateSessionToken() (raw string, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	hash = hashToken(raw)
	return raw, hash, nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func isSecureRequest(r *http.Request, cfg config.Config) bool {
	if r.TLS != nil {
		return true
	}
	if strings.HasPrefix(strings.ToLower(cfg.Origin), "https://") {
		return true
	}
	if cfg.TrustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
