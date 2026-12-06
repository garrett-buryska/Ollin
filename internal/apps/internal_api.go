package apps

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"

	"github.com/garrett-buryska/ollin/internal/audit"
	"github.com/jackc/pgx/v5"
)

// InternalMember is the minimal Household Member representation exposed to attached Apps.
type InternalMember struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

type internalAuditInput struct {
	ActorID       string         `json:"actor_id"`
	ActorUsername string         `json:"actor_username"`
	Category      string         `json:"category"`
	Action        string         `json:"action"`
	TargetType    string         `json:"target_type"`
	TargetID      string         `json:"target_id"`
	TargetLabel   string         `json:"target_label"`
	Visibility    string         `json:"visibility"`
	Metadata      map[string]any `json:"metadata"`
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

// InternalAuditHandler handles POST /api/internal/audit for attached Apps.
func (m *Manager) InternalAuditHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		app, ok := m.authenticateAppRequest(w, r)
		if !ok {
			return
		}

		var in internalAuditInput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}

		action := strings.TrimSpace(in.Action)
		if action == "" {
			writeJSONError(w, http.StatusBadRequest, "action is required")
			return
		}

		category, err := normalizeAppAuditCategory(in.Category)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		var actorID *string
		actorUsername := strings.TrimSpace(in.ActorUsername)
		if rawActorID := strings.TrimSpace(in.ActorID); rawActorID != "" {
			var foundID, foundUsername string
			err := m.pool.QueryRow(r.Context(), `
				SELECT id::text, username
				FROM members
				WHERE id::text = $1
			`, rawActorID).Scan(&foundID, &foundUsername)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					writeJSONError(w, http.StatusBadRequest, "unknown actor_id")
					return
				}
				writeJSONError(w, http.StatusInternalServerError, "database error")
				return
			}
			actorID = &foundID
			actorUsername = foundUsername
		} else if actorUsername == "" {
			actorUsername = app.Slug
		}

		meta := maps.Clone(in.Metadata)
		if meta == nil {
			meta = make(map[string]any)
		}
		meta["app_id"] = app.ID
		meta["app_slug"] = app.Slug

		if err := m.audit.Record(r.Context(), audit.Input{
			ActorID:       actorID,
			ActorUsername: actorUsername,
			Category:      category,
			Action:        action,
			TargetType:    strings.TrimSpace(in.TargetType),
			TargetID:      strings.TrimSpace(in.TargetID),
			TargetLabel:   strings.TrimSpace(in.TargetLabel),
			Visibility:    strings.TrimSpace(in.Visibility),
			AppSlug:       app.Slug,
			Metadata:      meta,
		}); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to record audit entry")
			return
		}

		writeJSON(w, http.StatusCreated, map[string]any{
			"recorded": true,
			"app_slug": app.Slug,
		})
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

func normalizeAppAuditCategory(raw string) (audit.Category, error) {
	cat := strings.ToLower(strings.TrimSpace(raw))
	if cat == "" {
		return audit.CategoryApp, nil
	}
	switch audit.Category(cat) {
	case audit.CategoryApp, audit.Category("note"), audit.Category("event"):
		return audit.Category(cat), nil
	default:
		return "", errors.New("category must be app, note, or event")
	}
}
