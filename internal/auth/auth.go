package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

const (
	SessionCookieName = "ollin_session"
	sessionDuration   = 30 * 24 * time.Hour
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
	pool *pgxpool.Pool
	cfg  config.Config
}

// NewHandler creates an auth Handler.
func NewHandler(pool *pgxpool.Pool, cfg config.Config) *Handler {
	return &Handler{pool: pool, cfg: cfg}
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
	err := h.pool.QueryRow(r.Context(), `
		SELECT id::text, username, role, password_hash
		FROM members
		WHERE username = $1 AND disabled_at IS NULL
	`, strings.TrimSpace(req.Username)).Scan(&member.ID, &member.Username, &member.Role, &passwordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)); err != nil {
		writeJSONError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	expiresAt := time.Now().UTC().Add(sessionDuration)
	if _, err := h.pool.Exec(r.Context(), `
		INSERT INTO sessions (token_hash, member_id, expires_at)
		VALUES ($1, $2, $3)
	`, tokenHash, member.ID, expiresAt); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to store session")
		return
	}

	h.setSessionCookie(w, r, rawToken, expiresAt, int(sessionDuration.Seconds()))

	writeJSON(w, http.StatusOK, map[string]any{"member": member})
}

// Me returns the currently authenticated Member from the session cookie.
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
		return
	}

	var member Member
	err = h.pool.QueryRow(r.Context(), `
		SELECT m.id::text, m.username, m.role
		FROM sessions s
		JOIN members m ON m.id = s.member_id
		WHERE s.token_hash = $1
		  AND s.expires_at > now()
		  AND m.disabled_at IS NULL
	`, hashToken(cookie.Value)).Scan(&member.ID, &member.Username, &member.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"member": member})
}

// Logout invalidates the current session in PostgreSQL and clears the session cookie.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(SessionCookieName); err == nil && cookie.Value != "" {
		_, _ = h.pool.Exec(r.Context(), `DELETE FROM sessions WHERE token_hash = $1`, hashToken(cookie.Value))
	}

	h.setSessionCookie(w, r, "", time.Unix(0, 0), -1)

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) setSessionCookie(w http.ResponseWriter, r *http.Request, value string, expires time.Time, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    value,
		Path:     "/",
		Expires:  expires,
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isSecureRequest(r, h.cfg),
	})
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
