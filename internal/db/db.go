package db

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Open creates and verifies a PostgreSQL connection pool.
func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// Migrate applies any unapplied embedded SQL migrations in lexical order.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`)
	if err != nil {
		return fmt.Errorf("ensure schema_migrations: %w", err)
	}

	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		version := entry.Name()
		var applied bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version).Scan(&applied); err != nil {
			return fmt.Errorf("check migration %s: %w", version, err)
		}
		if applied {
			continue
		}

		sqlBytes, err := fs.ReadFile(migrationsFS, "migrations/"+version)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", version, err)
		}

		tx, err := pool.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", version, err)
		}
		if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("exec migration %s: %w", version, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, version); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("record migration %s: %w", version, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit migration %s: %w", version, err)
		}
	}

	return nil
}

// SeedAdmin creates the initial Admin Member if no Admin exists yet.
// It is idempotent across restarts.
func SeedAdmin(ctx context.Context, pool *pgxpool.Pool, username, password string) error {
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE role = 'admin')`).Scan(&exists); err != nil {
		return fmt.Errorf("check admin exists: %w", err)
	}
	if exists {
		return nil
	}
	if username == "" || password == "" {
		return fmt.Errorf("ADMIN_USERNAME and ADMIN_PASSWORD must be set when no Admin exists")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash admin password: %w", err)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO members (username, password_hash, role)
		VALUES ($1, $2, 'admin')
	`, username, string(hash))
	if err != nil {
		return fmt.Errorf("insert admin member: %w", err)
	}

	return nil
}

// ResetAdmin resets the Admin Member's password, clears 2FA/passkeys/disabled state, and revokes active sessions.
func ResetAdmin(ctx context.Context, pool *pgxpool.Pool, username, password string) error {
	if password == "" {
		return fmt.Errorf("ADMIN_PASSWORD must be set in .env or environment")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash admin password: %w", err)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin reset-admin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var adminID string
	err = tx.QueryRow(ctx, `
		UPDATE members
		SET username = COALESCE(NULLIF($1, ''), username),
		    password_hash = $2,
		    disabled_at = NULL,
		    updated_at = now()
		WHERE role = 'admin'
		RETURNING id::text
	`, username, string(hash)).Scan(&adminID)
	if err != nil {
		return fmt.Errorf("reset admin member: %w", err)
	}

	if err := ClearMemberAuth(ctx, tx, adminID); err != nil {
		return fmt.Errorf("clear admin auth data: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit reset-admin: %w", err)
	}

	return nil
}

// ClearMemberAuth clears a Member's TOTP secret/enrollment, recovery codes, passkeys, and active sessions.
func ClearMemberAuth(ctx context.Context, tx pgx.Tx, memberID string) error {
	if _, err := tx.Exec(ctx, `
		UPDATE members
		SET totp_secret = NULL,
		    totp_pending_secret = NULL,
		    totp_enrolled_at = NULL,
		    updated_at = now()
		WHERE id = $1
	`, memberID); err != nil {
		return err
	}

	for _, query := range []string{
		`DELETE FROM recovery_codes WHERE member_id = $1`,
		`DELETE FROM passkeys WHERE member_id = $1`,
		`DELETE FROM sessions WHERE member_id = $1`,
	} {
		if _, err := tx.Exec(ctx, query, memberID); err != nil {
			return err
		}
	}
	return nil
}
