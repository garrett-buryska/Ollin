package calendar

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/garrett-buryska/ollin/internal/audit"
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

// RecurrenceRule controls how often a Calendar Event repeats.
type RecurrenceRule string

const (
	RecurrenceNone    RecurrenceRule = "none"
	RecurrenceDaily   RecurrenceRule = "daily"
	RecurrenceWeekly  RecurrenceRule = "weekly"
	RecurrenceMonthly RecurrenceRule = "monthly"
	RecurrenceYearly  RecurrenceRule = "yearly"
)

func (r RecurrenceRule) isValid() bool {
	switch r {
	case RecurrenceNone, RecurrenceDaily, RecurrenceWeekly, RecurrenceMonthly, RecurrenceYearly:
		return true
	default:
		return false
	}
}

const eventSelectColumns = `e.id::text, e.owner_id::text, m.username, COALESCE(e.last_edited_by::text, ''), COALESCE(le.username, ''), e.title, e.description,
	e.start_at, e.end_at, e.all_day, e.timezone, e.visibility, e.recurrence, e.created_at, e.updated_at`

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
	ID               string     `json:"id"`
	OwnerID          string     `json:"owner_id"`
	OwnerName        string     `json:"owner_name,omitempty"`
	LastEditedBy     string     `json:"last_edited_by,omitempty"`
	LastEditedByName string     `json:"last_edited_by_name,omitempty"`
	Title            string     `json:"title"`
	Description string     `json:"description"`
	StartAt       time.Time      `json:"start_at"`
	EndAt         time.Time      `json:"end_at"`
	SeriesStartAt *time.Time     `json:"series_start_at,omitempty"`
	SeriesEndAt   *time.Time     `json:"series_end_at,omitempty"`
	AllDay        bool           `json:"all_day"`
	Timezone    string         `json:"timezone"`
	Visibility  Visibility     `json:"visibility"`
	Recurrence  RecurrenceRule `json:"recurrence"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// Handler serves HTTP endpoints for Calendar Events.
type Handler struct {
	pool  *pgxpool.Pool
	auth  *auth.Handler
	audit *audit.Store
}

// NewHandler creates a calendar Handler.
func NewHandler(pool *pgxpool.Pool, authHandler *auth.Handler) *Handler {
	return &Handler{pool: pool, auth: authHandler, audit: audit.NewStore(pool)}
}

type eventInput struct {
	Title       string         `json:"title"`
	Description string         `json:"description"`
	StartAt     time.Time      `json:"start_at"`
	EndAt       time.Time      `json:"end_at"`
	AllDay      bool           `json:"all_day"`
	Timezone    string         `json:"timezone"`
	Visibility  Visibility     `json:"visibility"`
	Recurrence  RecurrenceRule `json:"recurrence"`
}

func decodeEventInput(w http.ResponseWriter, r *http.Request, defaultVisibility Visibility, defaultRecurrence RecurrenceRule) (eventInput, bool) {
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

	if req.Recurrence == "" {
		req.Recurrence = defaultRecurrence
	}
	if !req.Recurrence.isValid() {
		writeJSONError(w, http.StatusBadRequest, "invalid recurrence")
		return eventInput{}, false
	}

	return req, true
}

func parseOptionalRFC3339Query(w http.ResponseWriter, r *http.Request, name string) (*time.Time, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return nil, true
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid "+name+" query parameter")
		return nil, false
	}
	return &parsed, true
}

func scanEvent(row pgx.Row) (Event, error) {
	var ev Event
	err := row.Scan(
		&ev.ID,
		&ev.OwnerID,
		&ev.OwnerName,
		&ev.LastEditedBy,
		&ev.LastEditedByName,
		&ev.Title,
		&ev.Description,
		&ev.StartAt,
		&ev.EndAt,
		&ev.AllDay,
		&ev.Timezone,
		&ev.Visibility,
		&ev.Recurrence,
		&ev.CreatedAt,
		&ev.UpdatedAt,
	)
	return ev, err
}

func canManageVisibilityOrDelete(ev Event, member auth.Member) bool {
	if ev.OwnerID == member.ID {
		return true
	}
	return ev.Visibility == VisibilityHouseholdEdit && member.Role == auth.RoleAdmin
}

// List returns all Events visible to the authenticated Member, optionally filtered by start/end range.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	startFilter, ok := parseOptionalRFC3339Query(w, r, "start")
	if !ok {
		return
	}
	endFilter, ok := parseOptionalRFC3339Query(w, r, "end")
	if !ok {
		return
	}

	rows, err := h.pool.Query(r.Context(), `
		SELECT `+eventSelectColumns+`
		FROM events e
		JOIN members m ON m.id = e.owner_id
		LEFT JOIN members le ON le.id = e.last_edited_by
		WHERE (e.owner_id = $1 OR e.visibility IN ('household_view', 'household_edit'))
		  AND (
			(e.recurrence = 'none' AND ($2::timestamptz IS NULL OR e.end_at >= $2) AND ($3::timestamptz IS NULL OR e.start_at <= $3))
			OR
			(e.recurrence <> 'none' AND ($3::timestamptz IS NULL OR e.start_at <= $3))
		  )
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
		if ev.Recurrence != RecurrenceNone && startFilter != nil && endFilter != nil {
			items = append(items, expandRecurringEvent(ev, *startFilter, *endFilter)...)
		} else {
			items = append(items, ev)
		}
	}
	if err := rows.Err(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return
	}

	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].StartAt.Equal(items[j].StartAt) {
			return items[i].StartAt.Before(items[j].StartAt)
		}
		return items[i].CreatedAt.Before(items[j].CreatedAt)
	})

	writeJSON(w, http.StatusOK, map[string]any{"events": items})
}

// Create inserts a new Event owned by the authenticated Member (Private by default).
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	input, ok := decodeEventInput(w, r, VisibilityPrivate, RecurrenceNone)
	if !ok {
		return
	}

	ev, err := scanEvent(h.pool.QueryRow(r.Context(), `
		WITH inserted AS (
			INSERT INTO events (owner_id, last_edited_by, title, description, start_at, end_at, all_day, timezone, visibility, recurrence)
			VALUES ($1, $1, $2, $3, $4, $5, $6, $7, $8, $9)
			RETURNING id, owner_id, last_edited_by, title, description, start_at, end_at, all_day, timezone, visibility, recurrence, created_at, updated_at
		)
		SELECT i.id::text, i.owner_id::text, m.username, COALESCE(i.last_edited_by::text, ''), COALESCE(le.username, ''), i.title, i.description,
		       i.start_at, i.end_at, i.all_day, i.timezone, i.visibility, i.recurrence, i.created_at, i.updated_at
		FROM inserted i
		JOIN members m ON m.id = i.owner_id
		LEFT JOIN members le ON le.id = i.last_edited_by
	`, member.ID, input.Title, input.Description, input.StartAt, input.EndAt, input.AllDay, input.Timezone, string(input.Visibility), string(input.Recurrence)))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to create event")
		return
	}

	h.audit.RecordSharedMutation(r.Context(), audit.SharedMutation{
		ActorID: member.ID, ActorUsername: member.Username, Category: audit.CategoryEvent,
		TargetID: ev.ID, Title: ev.Title, NewVisibility: string(ev.Visibility), Action: "event.created",
	})

	writeJSON(w, http.StatusCreated, map[string]any{"event": ev})
}

// Get returns a single Event if visible to the authenticated Member.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	ev, ok := h.loadVisibleEvent(w, r, r.PathValue("id"), member)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"event": ev})
}

// Update modifies an existing Event, enforcing 3-way visibility permissions.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	ev, ok := h.loadVisibleEvent(w, r, r.PathValue("id"), member)
	if !ok {
		return
	}

	if ev.Visibility == VisibilityHouseholdView && ev.OwnerID != member.ID {
		writeJSONError(w, http.StatusForbidden, "only the owner can edit this event")
		return
	}

	input, ok := decodeEventInput(w, r, ev.Visibility, ev.Recurrence)
	if !ok {
		return
	}

	if input.Visibility != ev.Visibility && !canManageVisibilityOrDelete(ev, member) {
		writeJSONError(w, http.StatusForbidden, "only the owner or an admin can change visibility")
		return
	}

	updated, err := scanEvent(h.pool.QueryRow(r.Context(), `
		WITH upd AS (
			UPDATE events
			SET title = $1, description = $2, start_at = $3, end_at = $4,
			    all_day = $5, timezone = $6, visibility = $7, recurrence = $8, last_edited_by = $9, updated_at = now()
			WHERE id::text = $10
			RETURNING id, owner_id, last_edited_by, title, description, start_at, end_at, all_day, timezone, visibility, recurrence, created_at, updated_at
		)
		SELECT u.id::text, u.owner_id::text, m.username, COALESCE(u.last_edited_by::text, ''), COALESCE(le.username, ''), u.title, u.description,
		       u.start_at, u.end_at, u.all_day, u.timezone, u.visibility, u.recurrence, u.created_at, u.updated_at
		FROM upd u
		JOIN members m ON m.id = u.owner_id
		LEFT JOIN members le ON le.id = u.last_edited_by
	`, input.Title, input.Description, input.StartAt, input.EndAt, input.AllDay, input.Timezone, string(input.Visibility), string(input.Recurrence), member.ID, ev.ID))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to update event")
		return
	}

	h.audit.RecordSharedMutation(r.Context(), audit.SharedMutation{
		ActorID: member.ID, ActorUsername: member.Username, Category: audit.CategoryEvent,
		TargetID: updated.ID, Title: updated.Title, OldVisibility: string(ev.Visibility), NewVisibility: string(updated.Visibility), Action: "event.updated",
	})

	writeJSON(w, http.StatusOK, map[string]any{"event": updated})
}

// Delete immediately removes an Event, enforcing 3-way visibility permissions.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	member, ok := h.auth.RequireAuthenticated(w, r)
	if !ok {
		return
	}

	ev, ok := h.loadVisibleEvent(w, r, r.PathValue("id"), member)
	if !ok {
		return
	}

	if !canManageVisibilityOrDelete(ev, member) {
		writeJSONError(w, http.StatusForbidden, "only the owner or an admin can delete this event")
		return
	}

	if _, err := h.pool.Exec(r.Context(), `DELETE FROM events WHERE id::text = $1`, ev.ID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to delete event")
		return
	}

	h.audit.RecordSharedMutation(r.Context(), audit.SharedMutation{
		ActorID: member.ID, ActorUsername: member.Username, Category: audit.CategoryEvent,
		TargetID: ev.ID, Title: ev.Title, OldVisibility: string(ev.Visibility), Action: "event.deleted",
	})

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) loadVisibleEvent(w http.ResponseWriter, r *http.Request, id string, member auth.Member) (Event, bool) {
	ev, err := scanEvent(h.pool.QueryRow(r.Context(), `
		SELECT `+eventSelectColumns+`
		FROM events e
		JOIN members m ON m.id = e.owner_id
		LEFT JOIN members le ON le.id = e.last_edited_by
		WHERE e.id::text = $1
	`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "event not found")
		return Event{}, false
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "database error")
		return Event{}, false
	}
	if ev.OwnerID != member.ID && ev.Visibility == VisibilityPrivate {
		writeJSONError(w, http.StatusNotFound, "event not found")
		return Event{}, false
	}
	return ev, true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func expandRecurringEvent(ev Event, rangeStart, rangeEnd time.Time) []Event {
	loc := time.UTC
	if !ev.AllDay {
		if loaded, err := time.LoadLocation(ev.Timezone); err == nil {
			loc = loaded
		}
	}

	duration := ev.EndAt.Sub(ev.StartAt)
	baseStart := ev.StartAt.In(loc)
	seriesStart := ev.StartAt
	seriesEnd := ev.EndAt

	step := 0
	if period := recurrencePeriodDuration(ev.Recurrence); period > 0 && rangeStart.After(ev.EndAt) {
		bufferSteps := int(duration/period) + 2
		if skipped := int(rangeStart.Sub(ev.EndAt)/period) - bufferSteps; skipped > 0 {
			step = skipped
		}
	}

	const maxExpandedOccurrences = 2000
	var out []Event
	for ; len(out) < maxExpandedOccurrences; step++ {
		occStart := stepOccurrenceStart(baseStart, ev.Recurrence, step)
		if occStart.After(rangeEnd) {
			break
		}
		occEnd := occStart.Add(duration)
		if !occEnd.Before(rangeStart) {
			occ := ev
			occ.StartAt = occStart.UTC()
			occ.EndAt = occEnd.UTC()
			occ.SeriesStartAt = &seriesStart
			occ.SeriesEndAt = &seriesEnd
			out = append(out, occ)
		}
	}
	return out
}

func recurrencePeriodDuration(rule RecurrenceRule) time.Duration {
	switch rule {
	case RecurrenceDaily:
		return 24 * time.Hour
	case RecurrenceWeekly:
		return 7 * 24 * time.Hour
	default:
		return 0
	}
}

func stepOccurrenceStart(base time.Time, rule RecurrenceRule, step int) time.Time {
	switch rule {
	case RecurrenceDaily:
		return base.AddDate(0, 0, step)
	case RecurrenceWeekly:
		return base.AddDate(0, 0, step*7)
	case RecurrenceMonthly:
		return addMonthsClamped(base, step)
	case RecurrenceYearly:
		return addMonthsClamped(base, step*12)
	default:
		return base
	}
}

func addMonthsClamped(base time.Time, months int) time.Time {
	year, month, day := base.Date()
	totalMonths := year*12 + int(month-1) + months
	targetYear := totalMonths / 12
	targetMonth := time.Month(totalMonths%12 + 1)
	lastDay := time.Date(targetYear, targetMonth+1, 0, 0, 0, 0, 0, base.Location()).Day()
	if day > lastDay {
		day = lastDay
	}
	return time.Date(targetYear, targetMonth, day, base.Hour(), base.Minute(), base.Second(), base.Nanosecond(), base.Location())
}
