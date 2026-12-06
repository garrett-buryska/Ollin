package notes

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/garrett-buryska/ollin/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Note represents a Member's Markdown note stored in PostgreSQL.
type Note struct {
	ID         string    `json:"id"`
	OwnerID    string    `json:"owner_id"`
	Title      string    `json:"title"`
	Body       string    `json:"body"`
	Visibility string    `json:"visibility"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Handler serves HTTP endpoints for Notes.
type Handler struct {
	pool *pgxpool.Pool
	auth *auth.Handler
}

// NewHandler creates a notes Handler.
func NewHandler(pool *pgxpool.Pool, authHandler *auth.Handler) *Handler {
	return &Handler{pool: pool, auth: authHandler}
}

// List returns all Private Notes owned by the authenticated Member.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	rows, err := h.pool.Query(r.Context(), `
		SELECT id::text, owner_id::text, title, body, visibility, created_at, updated_at
		FROM notes
		WHERE owner_id = $1 AND visibility = 'private'
		ORDER BY updated_at DESC, created_at DESC
	`, member.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()

	items := make([]Note, 0)
	for rows.Next() {
		var n Note
		if err := rows.Scan(&n.ID, &n.OwnerID, &n.Title, &n.Body, &n.Visibility, &n.CreatedAt, &n.UpdatedAt); err != nil {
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

// Create inserts a new Private Note owned by the authenticated Member.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		writeJSONError(w, http.StatusBadRequest, "title is required")
		return
	}

	var n Note
	err := h.pool.QueryRow(r.Context(), `
		INSERT INTO notes (owner_id, title, body, visibility)
		VALUES ($1, $2, $3, 'private')
		RETURNING id::text, owner_id::text, title, body, visibility, created_at, updated_at
	`, member.ID, title, req.Body).Scan(
		&n.ID, &n.OwnerID, &n.Title, &n.Body, &n.Visibility, &n.CreatedAt, &n.UpdatedAt,
	)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create note")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{"note": n})
}

// Get returns a single Private Note owned by the authenticated Member.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	noteID := r.PathValue("id")
	var n Note
	err := h.pool.QueryRow(r.Context(), `
		SELECT id::text, owner_id::text, title, body, visibility, created_at, updated_at
		FROM notes
		WHERE id::text = $1 AND owner_id = $2 AND visibility = 'private'
	`, noteID, member.ID).Scan(
		&n.ID, &n.OwnerID, &n.Title, &n.Body, &n.Visibility, &n.CreatedAt, &n.UpdatedAt,
	)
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

// Update modifies the title and Markdown body of a Private Note owned by the authenticated Member.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	var req struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	title := strings.TrimSpace(req.Title)
	if title == "" {
		writeJSONError(w, http.StatusBadRequest, "title is required")
		return
	}

	noteID := r.PathValue("id")
	var n Note
	err := h.pool.QueryRow(r.Context(), `
		UPDATE notes
		SET title = $1, body = $2, updated_at = now()
		WHERE id::text = $3 AND owner_id = $4 AND visibility = 'private'
		RETURNING id::text, owner_id::text, title, body, visibility, created_at, updated_at
	`, title, req.Body, noteID, member.ID).Scan(
		&n.ID, &n.OwnerID, &n.Title, &n.Body, &n.Visibility, &n.CreatedAt, &n.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "note not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to update note")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"note": n})
}

// Delete immediately removes a Private Note owned by the authenticated Member.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	noteID := r.PathValue("id")
	tag, err := h.pool.Exec(r.Context(), `
		DELETE FROM notes
		WHERE id::text = $1 AND owner_id = $2 AND visibility = 'private'
	`, noteID, member.ID)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to delete note")
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSONError(w, http.StatusNotFound, "note not found")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
