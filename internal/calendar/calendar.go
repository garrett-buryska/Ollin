package calendar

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

// Visibility controls who in the Household can view or edit an Event.
type Visibility string

const (
	VisibilityPrivate       Visibility = "private"
	VisibilityHouseholdView Visibility = "household_view"
	VisibilityHouseholdEdit Visibility = "household_edit"
)

func (v Visibility) isValid() bool {
	switch v {
	case VisibilityPrivate, VisibilityHouseholdView, VisibilityHouseholdEdit:
		return true
	default:
		return false
	}
}

// Event represents a scheduled Calendar Event owned by a Member.
type Event struct {
	ID          string     `json:"id"`
	OwnerID     string     `json:"owner_id"`
	OwnerName   string     `json:"owner_name,omitempty"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	StartAt     time.Time  `json:"start_at"`
	EndAt       time.Time  `json:"end_at"`
	AllDay      bool       `json:"all_day"`
	Timezone    string     `json:"timezone"`
	Visibility  Visibility `json:"visibility"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// Handler serves HTTP endpoints for Calendar Events.
type Handler struct {
	pool *pgxpool.Pool
	auth *auth.Handler
}

// NewHandler creates a calendar Handler.
func NewHandler(pool *pgxpool.Pool, authHandler *auth.Handler) *Handler {
	return &Handler{pool: pool, auth: authHandler}
}

type eventInput struct {
	Title       string     `json:"title"`
	Description string     `json:"description"`
	StartAt     time.Time  `json:"start_at"`
	EndAt       time.Time  `json:"end_at"`
	AllDay      bool       `json:"all_day"`
	Timezone    string     `json:"timezone"`
	Visibility  Visibility `json:"visibility"`
}

func decodeEventInput(w http.ResponseWriter, r *http.Request, defaultVisibility Visibility) (eventInput, bool) {
	var req eventInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request body")
		return eventInput{}, false
	}

	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" {
		writeJSONError(w, http.StatusBadRequest, "title is required")
		return eventInput{}, false
	}

	if req.StartAt.IsZero() || req.EndAt.IsZero() {
		writeJSONError(w, http.StatusBadRequest, "start_at and end_at are required")
		return eventInput{}, false
	}
	if req.EndAt.Before(req.StartAt) {
		writeJSONError(w, http.StatusBadRequest, "end_at must not be before start_at")
		return eventInput{}, false
	}

	req.Timezone = strings.TrimSpace(req.Timezone)
	if req.Timezone == "" {
		req.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(req.Timezone); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid timezone")
		return eventInput{}, false
	}

	if req.Visibility == "" {
		req.Visibility = defaultVisibility
	}
	if !req.Visibility.isValid() {
		writeJSONError(w, http.StatusBadRequest, "invalid visibility")
		return eventInput{}, false
	}

	return req, true
}

func scanEvent(row pgx.Row) (Event, error) {
	var ev Event
	err := row.Scan(
		&ev.ID,
		&ev.OwnerID,
		&ev.OwnerName,
		&ev.Title,
		&ev.Description,
		&ev.StartAt,
		&ev.EndAt,
		&ev.AllDay,
		&ev.Timezone,
		&ev.Visibility,
		&ev.CreatedAt,
		&ev.UpdatedAt,
	)
	return ev, err
}

// List returns all Events visible to the authenticated Member, optionally filtered by start/end range.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	var startFilter, endFilter *time.Time
	if s := strings.TrimSpace(r.URL.Query().Get("start")); s != "" {
		parsed, err := time.Parse(time.RFC3339, s)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid start query parameter")
			return
		}
		startFilter = &parsed
	}
	if e := strings.TrimSpace(r.URL.Query().Get("end")); e != "" {
		parsed, err := time.Parse(time.RFC3339, e)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid end query parameter")
			return
		}
		endFilter = &parsed
	}

	rows, err := h.pool.Query(r.Context(), `
		SELECT e.id::text, e.owner_id::text, m.username, e.title, e.description,
		       e.start_at, e.end_at, e.all_day, e.timezone, e.visibility, e.created_at, e.updated_at
		FROM events e
		JOIN members m ON m.id = e.owner_id
		WHERE (e.owner_id = $1 OR e.visibility IN ('household_view', 'household_edit'))
		  AND ($2::timestamptz IS NULL OR e.end_at >= $2)
		  AND ($3::timestamptz IS NULL OR e.start_at <= $3)
		ORDER BY e.start_at ASC, e.created_at ASC
	`, member.ID, startFilter, endFilter)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()

	items := make([]Event, 0)
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "database error")
			return
		}
		items = append(items, ev)
	}
	if err := rows.Err(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"events": items})
}

// Create inserts a new Event owned by the authenticated Member (Private by default).
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	input, ok := decodeEventInput(w, r, VisibilityPrivate)
	if !ok {
		return
	}

	ev, err := scanEvent(h.pool.QueryRow(r.Context(), `
		WITH inserted AS (
			INSERT INTO events (owner_id, title, description, start_at, end_at, all_day, timezone, visibility)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id, owner_id, title, description, start_at, end_at, all_day, timezone, visibility, created_at, updated_at
		)
		SELECT i.id::text, i.owner_id::text, m.username, i.title, i.description,
		       i.start_at, i.end_at, i.all_day, i.timezone, i.visibility, i.created_at, i.updated_at
		FROM inserted i
		JOIN members m ON m.id = i.owner_id
	`, member.ID, input.Title, input.Description, input.StartAt, input.EndAt, input.AllDay, input.Timezone, string(input.Visibility)))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create event")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{"event": ev})
}

// Get returns a single Event if visible to the authenticated Member.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	ev, err := h.fetchEvent(r, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "event not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	if ev.OwnerID != member.ID && ev.Visibility == VisibilityPrivate {
		writeJSONError(w, http.StatusNotFound, "event not found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

func (h *Handler) fetchEvent(r *http.Request, id string) (Event, error) {
	return scanEvent(h.pool.QueryRow(r.Context(), `
		SELECT e.id::text, e.owner_id::text, m.username, e.title, e.description,
		       e.start_at, e.end_at, e.all_day, e.timezone, e.visibility, e.created_at, e.updated_at
		FROM events e
		JOIN members m ON m.id = e.owner_id
		WHERE e.id::text = $1
	`, id))
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// Update modifies an existing Event, enforcing 3-way visibility permissions.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	ev, err := h.fetchEvent(r, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "event not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	if ev.Visibility == VisibilityPrivate && ev.OwnerID != member.ID {
		writeJSONError(w, http.StatusNotFound, "event not found")
		return
	}
	if ev.Visibility == VisibilityHouseholdView && ev.OwnerID != member.ID {
		writeJSONError(w, http.StatusForbidden, "only the owner can edit this event")
		return
	}

	input, ok := decodeEventInput(w, r, ev.Visibility)
	if !ok {
		return
	}

	if input.Visibility != ev.Visibility && ev.OwnerID != member.ID && member.Role != "admin" {
		writeJSONError(w, http.StatusForbidden, "only the owner or an admin can change visibility")
		return
	}

	updated, err := scanEvent(h.pool.QueryRow(r.Context(), `
		WITH upd AS (
			UPDATE events
			SET title = $1, description = $2, start_at = $3, end_at = $4,
			    all_day = $5, timezone = $6, visibility = $7, updated_at = now()
			WHERE id::text = $8
			RETURNING id, owner_id, title, description, start_at, end_at, all_day, timezone, visibility, created_at, updated_at
		)
		SELECT u.id::text, u.owner_id::text, m.username, u.title, u.description,
		       u.start_at, u.end_at, u.all_day, u.timezone, u.visibility, u.created_at, u.updated_at
		FROM upd u
		JOIN members m ON m.id = u.owner_id
	`, input.Title, input.Description, input.StartAt, input.EndAt, input.AllDay, input.Timezone, string(input.Visibility), ev.ID))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to update event")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"event": updated})
}

// Delete immediately removes an Event, enforcing 3-way visibility permissions.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	ev, err := h.fetchEvent(r, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "event not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	if ev.Visibility == VisibilityPrivate && ev.OwnerID != member.ID {
		writeJSONError(w, http.StatusNotFound, "event not found")
		return
	}
	if ev.Visibility == VisibilityHouseholdView && ev.OwnerID != member.ID {
		writeJSONError(w, http.StatusForbidden, "only the owner can delete this event")
		return
	}
	if ev.Visibility == VisibilityHouseholdEdit && ev.OwnerID != member.ID && member.Role != "admin" {
		writeJSONError(w, http.StatusForbidden, "only the owner or an admin can delete this event")
		return
	}

	if _, err := h.pool.Exec(r.Context(), `DELETE FROM events WHERE id::text = $1`, ev.ID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to delete event")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
