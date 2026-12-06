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
	CategoryApp      Category = "app"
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
	AppSlug       string         `json:"app_slug,omitempty"`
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
	AppSlug       string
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
			target_type, target_id, target_label, visibility, app_slug, metadata
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, createdAt.UTC(), in.ActorID, in.ActorUsername, string(in.Category), in.Action,
		in.TargetType, in.TargetID, in.TargetLabel, in.Visibility, in.AppSlug, metaJSON)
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
	AppSlug    string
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
		conds = append(conds, fmt.Sprintf(
			`(a.category = 'security' AND (a.actor_id::text = %s OR (a.target_type = 'member' AND a.target_id = %s)))`,
			mArg, mArg,
		))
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
	if f.AppSlug != "" {
		conds = append(conds, "a.app_slug = "+addArg(f.AppSlug))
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
		       a.visibility, a.app_slug, a.metadata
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
			&e.Visibility, &e.AppSlug, &metaRaw,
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
			AppSlug:    strings.TrimSpace(q.Get("app_slug")),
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
