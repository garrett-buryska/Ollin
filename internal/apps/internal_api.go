package apps

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

// InternalMember is the minimal Household Member representation exposed to attached Apps.
type InternalMember struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

// InternalMembersHandler handles GET /api/internal/members for attached Apps.
func (m *Manager) InternalMembersHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := m.authenticateAppRequest(w, r); !ok {
			return
		}

		rows, err := m.pool.Query(r.Context(), `
			SELECT id::text, username, role
			FROM members
			WHERE disabled_at IS NULL
			ORDER BY created_at ASC, username ASC
		`)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "database error")
			return
		}
		defer rows.Close()

		members := make([]InternalMember, 0)
		for rows.Next() {
			var member InternalMember
			if err := rows.Scan(&member.ID, &member.Username, &member.Role); err != nil {
				writeJSONError(w, http.StatusInternalServerError, "database error")
				return
			}
			members = append(members, member)
		}
		if err := rows.Err(); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "database error")
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{"members": members})
	}
}

func (m *Manager) authenticateAppRequest(w http.ResponseWriter, r *http.Request) (App, bool) {
	rawToken, ok := parseBearerToken(r.Header.Get("Authorization"))
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return App{}, false
	}

	app, err := m.getAppByTokenHash(r.Context(), hashAppToken(rawToken))
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return App{}, false
		}
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return App{}, false
	}
	return app, true
}

func (m *Manager) getAppByTokenHash(ctx context.Context, tokenHash string) (App, error) {
	if tokenHash == "" {
		return App{}, errNotFound
	}
	row := m.pool.QueryRow(ctx, `
		SELECT `+appColumns+`
		FROM installed_apps
		WHERE app_token_hash = $1 AND app_token_hash <> ''
	`, tokenHash)
	app, err := m.scanApp(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return App{}, errNotFound
		}
		return App{}, err
	}
	return app, nil
}

func parseBearerToken(header string) (string, bool) {
	scheme, token, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	return token, true
}
