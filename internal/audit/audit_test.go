package audit_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/garrett-buryska/ollin/internal/audit"
	"github.com/garrett-buryska/ollin/internal/db"
	"github.com/jackc/pgx/v5/pgxpool"
)

func setupAuditTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()

	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://localhost:5432/ollin_test?sslmode=disable"
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}

	if _, err := pool.Exec(ctx, "TRUNCATE TABLE audit_entries, members RESTART IDENTITY CASCADE"); err != nil {
		t.Fatalf("truncate tables: %v", err)
	}

	return pool
}

func TestPruneExpired(t *testing.T) {
	pool := setupAuditTestDB(t)
	ctx := context.Background()
	store := audit.NewStore(pool)

	now := time.Now().UTC()
	oldTime := now.Add(-100 * 24 * time.Hour)
	recentTime := now.Add(-10 * 24 * time.Hour)

	if err := store.RecordAt(ctx, audit.Input{
		ActorUsername: "admin",
		Category:      audit.CategorySecurity,
		Action:        "auth.login.success",
	}, oldTime); err != nil {
		t.Fatalf("RecordAt(old): %v", err)
	}

	if err := store.RecordAt(ctx, audit.Input{
		ActorUsername: "admin",
		Category:      audit.CategorySecurity,
		Action:        "auth.logout",
	}, recentTime); err != nil {
		t.Fatalf("RecordAt(recent): %v", err)
	}

	// 0 retention disables pruning.
	pruned, err := store.PruneExpired(ctx, 0, now)
	if err != nil {
		t.Fatalf("PruneExpired(0): %v", err)
	}
	if pruned != 0 {
		t.Fatalf("PruneExpired(0) = %d, want 0", pruned)
	}

	// 90-day retention prunes the 100-day-old entry and keeps the 10-day-old entry.
	pruned, err = store.PruneExpired(ctx, 90, now)
	if err != nil {
		t.Fatalf("PruneExpired(90): %v", err)
	}
	if pruned != 1 {
		t.Fatalf("PruneExpired(90) = %d, want 1", pruned)
	}

	var remaining int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM audit_entries`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("remaining entries = %d, want 1", remaining)
	}
}
