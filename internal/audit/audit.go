package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Category classifies an Audit Entry.
type Category string

const (
	CategorySecurity Category = "security"
	CategoryNote     Category = "note"
	CategoryEvent    Category = "event"
)

// Entry represents an immutable Audit Entry stored in PostgreSQL.
type Entry struct {
	ID            string         `json:"id"`
	CreatedAt     time.Time      `json:"created_at"`
	ActorID       *string        `json:"actor_id,omitempty"`
	ActorUsername string         `json:"actor_username"`
	Category      Category       `json:"category"`
	Action        string         `json:"action"`
	TargetType    string         `json:"target_type,omitempty"`
	TargetID      string         `json:"target_id,omitempty"`
	TargetLabel   string         `json:"target_label,omitempty"`
	Visibility    string         `json:"visibility,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// Input describes a new Audit Entry to append.
type Input struct {
	ActorID       *string
	ActorUsername string
	Category      Category
	Action        string
	TargetType    string
	TargetID      string
	TargetLabel   string
	Visibility    string
	Metadata      map[string]any
}

// Store appends and queries immutable Audit Entries.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore creates a Store backed by pool.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Record appends an immutable Audit Entry at the current time.
func (s *Store) Record(ctx context.Context, in Input) error {
	return s.RecordAt(ctx, in, time.Now().UTC())
}

// RecordSharedMutation logs a Note or Event mutation only when the item is or was Household-shared.
// Private item titles and contents are never recorded.
func (s *Store) RecordSharedMutation(ctx context.Context, actorID, actorUsername string, category Category, targetID, title, oldVisibility, newVisibility, action string) {
	if s == nil {
		return
	}
	var actorPtr *string
	if actorID != "" {
		id := actorID
		actorPtr = &id
	}

	// Create
	if oldVisibility == "" {
		if newVisibility == "" || newVisibility == "private" {
			return
		}
		_ = s.Record(ctx, Input{
			ActorID:       actorPtr,
			ActorUsername: actorUsername,
			Category:      category,
			Action:        action,
			TargetType:    string(category),
			TargetID:      targetID,
			TargetLabel:   title,
			Visibility:    newVisibility,
		})
		return
	}

	// Delete
	if newVisibility == "" {
		if oldVisibility == "private" {
			return
		}
		_ = s.Record(ctx, Input{
			ActorID:       actorPtr,
			ActorUsername: actorUsername,
			Category:      category,
			Action:        action,
			TargetType:    string(category),
			TargetID:      targetID,
			TargetLabel:   title,
			Visibility:    oldVisibility,
		})
		return
	}

	// Visibility change
	if oldVisibility != newVisibility {
		label := title
		if newVisibility == "private" {
			label = ""
		}
		_ = s.Record(ctx, Input{
			ActorID:       actorPtr,
			ActorUsername: actorUsername,
			Category:      category,
			Action:        string(category) + ".visibility_changed",
			TargetType:    string(category),
			TargetID:      targetID,
			TargetLabel:   label,
			Visibility:    newVisibility,
			Metadata: map[string]any{
				"from_visibility": oldVisibility,
				"to_visibility":   newVisibility,
			},
		})
		return
	}

	// Update while staying private -> do not log.
	if newVisibility == "private" {
		return
	}

	_ = s.Record(ctx, Input{
		ActorID:       actorPtr,
		ActorUsername: actorUsername,
		Category:      category,
		Action:        action,
		TargetType:    string(category),
		TargetID:      targetID,
		TargetLabel:   title,
		Visibility:    newVisibility,
	})
}

// RecordAt appends an immutable Audit Entry at the given timestamp.
func (s *Store) RecordAt(ctx context.Context, in Input, createdAt time.Time) error {
	if s == nil || s.pool == nil {
		return nil
	}

	meta := in.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return fmt.Errorf("marshal audit metadata: %w", err)
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO audit_entries (
			created_at, actor_id, actor_username, category, action,
			target_type, target_id, target_label, visibility, metadata
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, createdAt.UTC(), in.ActorID, in.ActorUsername, string(in.Category), in.Action,
		in.TargetType, in.TargetID, in.TargetLabel, in.Visibility, metaJSON)
	if err != nil {
		return fmt.Errorf("insert audit entry: %w", err)
	}
	return nil
}

// PruneExpired deletes Audit Entries older than retentionDays relative to now.
// A retentionDays <= 0 disables pruning and returns 0.
func (s *Store) PruneExpired(ctx context.Context, retentionDays int, now time.Time) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	cutoff := now.UTC().Add(-time.Duration(retentionDays) * 24 * time.Hour)
	tag, err := s.pool.Exec(ctx, `DELETE FROM audit_entries WHERE created_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune audit entries: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Actor identifies the authenticated Member requesting audit entries.
type Actor struct {
	ID      string
	IsAdmin bool
}

// ListFilter constrains which Audit Entries are returned.
type ListFilter struct {
	Category   string
	Action     string
	ActorID    string
	TargetType string
	TargetID   string
	Limit      int
	Offset     int
}

// List returns Audit Entries visible to actor matching filter, ordered newest-first.
func (s *Store) List(ctx context.Context, actor Actor, f ListFilter) ([]Entry, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	var conds []string
	var args []any
	addArg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	if !actor.IsAdmin {
		mArg := addArg(actor.ID)
		conds = append(conds, fmt.Sprintf(`(
			(a.category = 'security' AND (a.actor_id::text = %s OR (a.target_type = 'member' AND a.target_id = %s)))
			OR (a.category = 'note' AND EXISTS (
				SELECT 1 FROM notes n
				WHERE n.id::text = a.target_id
				  AND (n.owner_id::text = %s OR n.visibility IN ('household_view', 'household_edit'))
			))
			OR (a.category = 'event' AND EXISTS (
				SELECT 1 FROM events e
				WHERE e.id::text = a.target_id
				  AND (e.owner_id::text = %s OR e.visibility IN ('household_view', 'household_edit'))
			))
		)`, mArg, mArg, mArg, mArg))
	} else if f.ActorID != "" {
		conds = append(conds, "a.actor_id::text = "+addArg(f.ActorID))
	}

	if f.Category != "" {
		conds = append(conds, "a.category = "+addArg(f.Category))
	}
	if f.Action != "" {
		conds = append(conds, "a.action = "+addArg(f.Action))
	}
	if f.TargetType != "" {
		conds = append(conds, "a.target_type = "+addArg(f.TargetType))
	}
	if f.TargetID != "" {
		conds = append(conds, "a.target_id = "+addArg(f.TargetID))
	}

	whereClause := ""
	if len(conds) > 0 {
		whereClause = "WHERE " + strings.Join(conds, " AND ")
	}

	limitArg := addArg(limit)
	offsetArg := addArg(offset)
	query := fmt.Sprintf(`
		SELECT a.id::text, a.created_at, a.actor_id::text, a.actor_username,
		       a.category, a.action, a.target_type, a.target_id, a.target_label,
		       a.visibility, a.metadata
		FROM audit_entries a
		%s
		ORDER BY a.created_at DESC, a.id DESC
		LIMIT %s OFFSET %s
	`, whereClause, limitArg, offsetArg)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query audit entries: %w", err)
	}
	defer rows.Close()

	entries := make([]Entry, 0)
	for rows.Next() {
		var e Entry
		var metaRaw []byte
		if err := rows.Scan(
			&e.ID, &e.CreatedAt, &e.ActorID, &e.ActorUsername,
			&e.Category, &e.Action, &e.TargetType, &e.TargetID, &e.TargetLabel,
			&e.Visibility, &metaRaw,
		); err != nil {
			return nil, fmt.Errorf("scan audit entry: %w", err)
		}
		if len(metaRaw) > 0 {
			_ = json.Unmarshal(metaRaw, &e.Metadata)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate audit entries: %w", err)
	}
	return entries, nil
}

// ListHandler returns an http.HandlerFunc serving GET /api/audit.
func (s *Store) ListHandler(requireAuth func(http.ResponseWriter, *http.Request) (Actor, bool)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := requireAuth(w, r)
		if !ok {
			return
		}

		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		offset, _ := strconv.Atoi(q.Get("offset"))

		entries, err := s.List(r.Context(), actor, ListFilter{
			Category:   strings.TrimSpace(q.Get("category")),
			Action:     strings.TrimSpace(q.Get("action")),
			ActorID:    strings.TrimSpace(q.Get("actor_id")),
			TargetType: strings.TrimSpace(q.Get("target_type")),
			TargetID:   strings.TrimSpace(q.Get("target_id")),
			Limit:      limit,
			Offset:     offset,
		})
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"database error"}`))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"entries": entries})
	}
}
