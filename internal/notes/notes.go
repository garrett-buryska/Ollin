package notes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/garrett-buryska/ollin/internal/audit"
	"github.com/garrett-buryska/ollin/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Visibility controls who in the Household can access a Note.
type Visibility string

const (
	VisibilityPrivate       Visibility = "private"
	VisibilityHouseholdView Visibility = "household_view"
	VisibilityHouseholdEdit Visibility = "household_edit"
)

func parseVisibility(raw string) (Visibility, bool) {
	switch Visibility(raw) {
	case VisibilityPrivate, VisibilityHouseholdView, VisibilityHouseholdEdit:
		return Visibility(raw), true
	default:
		return "", false
	}
}

// Note represents a Member's Markdown note stored in PostgreSQL.
type Note struct {
	ID                   string     `json:"id"`
	OwnerID              string     `json:"owner_id"`
	OwnerUsername        string     `json:"owner_username"`
	LastEditedBy         string     `json:"last_edited_by,omitempty"`
	LastEditedByUsername string     `json:"last_edited_by_username,omitempty"`
	Title                string     `json:"title"`
	Body                 string     `json:"body"`
	Visibility           Visibility `json:"visibility"`
	Tags                 []string   `json:"tags"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

// Handler serves HTTP endpoints for Notes.
type Handler struct {
	pool  *pgxpool.Pool
	auth  *auth.Handler
	audit *audit.Store
}

// NewHandler creates a notes Handler.
func NewHandler(pool *pgxpool.Pool, authHandler *auth.Handler) *Handler {
	return &Handler{pool: pool, auth: authHandler, audit: audit.NewStore(pool)}
}

type noteInput struct {
	Title      string   `json:"title"`
	Body       string   `json:"body"`
	Visibility string   `json:"visibility"`
	Tags       []string `json:"tags"`
}

func decodeNoteInput(w http.ResponseWriter, r *http.Request) (noteInput, bool) {
	var req noteInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return noteInput{}, false
	}

	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" {
		writeJSONError(w, http.StatusBadRequest, "title is required")
		return noteInput{}, false
	}
	return req, true
}

const noteSelectColumns = `
	n.id::text, n.owner_id::text, m.username, COALESCE(n.last_edited_by::text, ''), COALESCE(le.username, ''), n.title, n.body, n.visibility, n.tags, n.created_at, n.updated_at
`

func scanNote(row pgx.Row) (Note, error) {
	var n Note
	err := row.Scan(
		&n.ID,
		&n.OwnerID,
		&n.OwnerUsername,
		&n.LastEditedBy,
		&n.LastEditedByUsername,
		&n.Title,
		&n.Body,
		&n.Visibility,
		&n.Tags,
		&n.CreatedAt,
		&n.UpdatedAt,
	)
	if n.Tags == nil {
		n.Tags = []string{}
	}
	return n, err
}

func (h *Handler) fetchNoteByID(ctx context.Context, id string) (Note, error) {
	return scanNote(h.pool.QueryRow(ctx, `
		SELECT `+noteSelectColumns+`
		FROM notes n
		JOIN members m ON m.id = n.owner_id
		LEFT JOIN members le ON le.id = n.last_edited_by
		WHERE n.id::text = $1
	`, id))
}

func normalizeTags(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, t := range raw {
		clean := strings.ToLower(strings.TrimSpace(t))
		if clean == "" {
			continue
		}
		if _, exists := seen[clean]; exists {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func (h *Handler) fetchAccessibleNote(w http.ResponseWriter, r *http.Request, member auth.Member) (Note, bool) {
	existing, err := h.fetchNoteByID(r.Context(), r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && existing.OwnerID != member.ID && existing.Visibility == VisibilityPrivate) {
		writeJSONError(w, http.StatusNotFound, "note not found")
		return Note{}, false
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return Note{}, false
	}
	return existing, true
}

// List returns all Notes the authenticated Member is authorized to view.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	tagFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("tag")))
	searchQuery := strings.TrimSpace(r.URL.Query().Get("q"))

	rows, err := h.pool.Query(r.Context(), `
		SELECT `+noteSelectColumns+`
		FROM notes n
		JOIN members m ON m.id = n.owner_id
		LEFT JOIN members le ON le.id = n.last_edited_by
		WHERE (n.owner_id = $1 OR n.visibility IN ('household_view', 'household_edit'))
		  AND ($2 = '' OR $2 = ANY(n.tags))
		  AND ($3 = '' OR n.search_vector @@ websearch_to_tsquery('english', $3))
		ORDER BY
			CASE WHEN $3 = '' THEN 0 ELSE ts_rank(n.search_vector, websearch_to_tsquery('english', $3)) END DESC,
			n.updated_at DESC,
			n.created_at DESC
	`, member.ID, tagFilter, searchQuery)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()

	items := make([]Note, 0)
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "database error")
			return
		}
		items = append(items, n)
	}
	if err := rows.Err(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"notes": items})
}

// Create inserts a new Note owned by the authenticated Member (Private by default).
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	input, ok := decodeNoteInput(w, r)
	if !ok {
		return
	}

	vis := VisibilityPrivate
	if input.Visibility != "" {
		parsed, valid := parseVisibility(input.Visibility)
		if !valid {
			writeJSONError(w, http.StatusBadRequest, "invalid visibility")
			return
		}
		vis = parsed
	}

	tags := normalizeTags(input.Tags)

	var id string
	err := h.pool.QueryRow(r.Context(), `
		INSERT INTO notes (owner_id, last_edited_by, title, body, visibility, tags)
		VALUES ($1, $1, $2, $3, $4, $5)
		RETURNING id::text
	`, member.ID, input.Title, input.Body, string(vis), tags).Scan(&id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create note")
		return
	}

	n, err := h.fetchNoteByID(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to load created note")
		return
	}

	h.audit.RecordSharedMutation(r.Context(), audit.SharedMutation{
		ActorID: actorIDOrEmpty(member), ActorUsername: member.Username, Category: audit.CategoryNote,
		TargetID: n.ID, Title: n.Title, NewVisibility: string(n.Visibility), Action: "note.created",
	})

	writeJSON(w, http.StatusCreated, map[string]any{"note": n})
}

// Get returns a single Note if the authenticated Member is authorized to view it.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	n, err := scanNote(h.pool.QueryRow(r.Context(), `
		SELECT `+noteSelectColumns+`
		FROM notes n
		JOIN members m ON m.id = n.owner_id
		LEFT JOIN members le ON le.id = n.last_edited_by
		WHERE n.id::text = $1
		  AND (n.owner_id = $2 OR n.visibility IN ('household_view', 'household_edit'))
	`, r.PathValue("id"), member.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "note not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"note": n})
}

// Update modifies the title and Markdown body of an editable Note.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	input, ok := decodeNoteInput(w, r)
	if !ok {
		return
	}

	existing, ok := h.fetchAccessibleNote(w, r, member)
	if !ok {
		return
	}

	if existing.OwnerID != member.ID && existing.Visibility == VisibilityHouseholdView {
		writeJSONError(w, http.StatusForbidden, "note is read-only")
		return
	}

	nextVis := existing.Visibility
	if input.Visibility != "" {
		parsed, valid := parseVisibility(input.Visibility)
		if !valid {
			writeJSONError(w, http.StatusBadRequest, "invalid visibility")
			return
		}
		if parsed != existing.Visibility && !canManageVisibilityOrDelete(existing, member) {
			writeJSONError(w, http.StatusForbidden, "only the owner or an admin can change visibility")
			return
		}
		nextVis = parsed
	}

	nextTags := existing.Tags
	if input.Tags != nil {
		nextTags = normalizeTags(input.Tags)
	}

	_, err := h.pool.Exec(r.Context(), `
		UPDATE notes
		SET title = $1, body = $2, visibility = $3, tags = $4, last_edited_by = $5, updated_at = now()
		WHERE id::text = $6
	`, input.Title, input.Body, string(nextVis), nextTags, member.ID, existing.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to update note")
		return
	}

	updated, err := h.fetchNoteByID(r.Context(), existing.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to load updated note")
		return
	}

	h.audit.RecordSharedMutation(r.Context(), audit.SharedMutation{
		ActorID: actorIDOrEmpty(member), ActorUsername: member.Username, Category: audit.CategoryNote,
		TargetID: updated.ID, Title: updated.Title, OldVisibility: string(existing.Visibility), NewVisibility: string(updated.Visibility), Action: "note.updated",
	})

	writeJSON(w, http.StatusOK, map[string]any{"note": updated})
}

func canManageVisibilityOrDelete(n Note, member auth.Member) bool {
	if n.OwnerID == member.ID {
		return true
	}
	return n.Visibility == VisibilityHouseholdEdit && member.Role == auth.RoleAdmin
}

// ChangeVisibility updates a Note's visibility (allowed only for the owner, or an Admin on household_edit).
func (h *Handler) ChangeVisibility(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	var req struct {
		Visibility string `json:"visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	vis, valid := parseVisibility(req.Visibility)
	if !valid {
		writeJSONError(w, http.StatusBadRequest, "invalid visibility")
		return
	}

	existing, ok := h.fetchAccessibleNote(w, r, member)
	if !ok {
		return
	}

	if !canManageVisibilityOrDelete(existing, member) {
		writeJSONError(w, http.StatusForbidden, "only the owner or an admin can change visibility")
		return
	}

	if _, err := h.pool.Exec(r.Context(), `
		UPDATE notes
		SET visibility = $1, last_edited_by = $2, updated_at = now()
		WHERE id::text = $3
	`, string(vis), member.ID, existing.ID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to update visibility")
		return
	}

	updated, err := h.fetchNoteByID(r.Context(), existing.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to load updated note")
		return
	}

	h.audit.RecordSharedMutation(r.Context(), audit.SharedMutation{
		ActorID: actorIDOrEmpty(member), ActorUsername: member.Username, Category: audit.CategoryNote,
		TargetID: updated.ID, Title: updated.Title, OldVisibility: string(existing.Visibility), NewVisibility: string(updated.Visibility), Action: "note.visibility_changed",
	})

	writeJSON(w, http.StatusOK, map[string]any{"note": updated})
}

// Delete removes a Note (allowed for the owner, or an Admin on Household-shared Notes).
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	existing, ok := h.fetchAccessibleNote(w, r, member)
	if !ok {
		return
	}

	if !canManageVisibilityOrDelete(existing, member) {
		writeJSONError(w, http.StatusForbidden, "only the owner or an admin can delete this note")
		return
	}

	if _, err := h.pool.Exec(r.Context(), `DELETE FROM notes WHERE id::text = $1`, existing.ID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to delete note")
		return
	}

	h.audit.RecordSharedMutation(r.Context(), audit.SharedMutation{
		ActorID: actorIDOrEmpty(member), ActorUsername: member.Username, Category: audit.CategoryNote,
		TargetID: existing.ID, Title: existing.Title, OldVisibility: string(existing.Visibility), Action: "note.deleted",
	})

	w.WriteHeader(http.StatusNoContent)
}

func actorIDOrEmpty(m auth.Member) string {
	return m.ID
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
