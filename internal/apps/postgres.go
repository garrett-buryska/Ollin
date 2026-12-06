package apps

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type provisionedDB struct {
	DatabaseName string
	RoleName     string
	DatabaseURL  string
	CreatedNew   bool
}

func provisionAppDatabase(ctx context.Context, pool *pgxpool.Pool, baseDatabaseURL, slug string) (provisionedDB, error) {
	dbName := "ollin_app_" + slug
	roleName := "ollin_app_" + slug

	password, err := generateRandomHex(24)
	if err != nil {
		return provisionedDB{}, fmt.Errorf("generate database password: %w", err)
	}

	roleIdent := pgx.Identifier{roleName}.Sanitize()
	dbIdent := pgx.Identifier{dbName}.Sanitize()

	var roleExists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname = $1)`, roleName).Scan(&roleExists); err != nil {
		return provisionedDB{}, fmt.Errorf("check role %s: %w", roleName, err)
	}

	// password is strictly lowercase hex [0-9a-f], safe inside single quotes.
	if roleExists {
		if _, err := pool.Exec(ctx, fmt.Sprintf(`ALTER ROLE %s WITH LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT`, roleIdent, password)); err != nil {
			return provisionedDB{}, fmt.Errorf("alter role %s: %w", roleName, err)
		}
	} else {
		if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s WITH LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT`, roleIdent, password)); err != nil {
			return provisionedDB{}, fmt.Errorf("create role %s: %w", roleName, err)
		}
	}

	var dbExists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname = $1)`, dbName).Scan(&dbExists); err != nil {
		if !roleExists {
			_, _ = pool.Exec(context.Background(), `DROP ROLE IF EXISTS `+roleIdent)
		}
		return provisionedDB{}, fmt.Errorf("check database %s: %w", dbName, err)
	}

	createdNew := false
	if !dbExists {
		if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, dbIdent, roleIdent)); err != nil {
			if !roleExists {
				_, _ = pool.Exec(context.Background(), `DROP ROLE IF EXISTS `+roleIdent)
			}
			return provisionedDB{}, fmt.Errorf("create database %s: %w", dbName, err)
		}
		createdNew = true
	}

	if _, err := pool.Exec(ctx, fmt.Sprintf(`REVOKE ALL ON DATABASE %s FROM PUBLIC`, dbIdent)); err != nil {
		return provisionedDB{}, fmt.Errorf("revoke public on database %s: %w", dbName, err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(`GRANT ALL ON DATABASE %s TO %s`, dbIdent, roleIdent)); err != nil {
		return provisionedDB{}, fmt.Errorf("grant database %s to %s: %w", dbName, roleName, err)
	}

	var currentDB string
	if err := pool.QueryRow(ctx, `SELECT current_database()`).Scan(&currentDB); err == nil && currentDB != "" {
		coreIdent := pgx.Identifier{currentDB}.Sanitize()
		_, _ = pool.Exec(ctx, fmt.Sprintf(`GRANT CONNECT ON DATABASE %s TO CURRENT_USER`, coreIdent))
		_, _ = pool.Exec(ctx, fmt.Sprintf(`REVOKE CONNECT ON DATABASE %s FROM PUBLIC`, coreIdent))
	}

	appURL, err := buildAppDatabaseURL(baseDatabaseURL, roleName, password, dbName)
	if err != nil {
		return provisionedDB{}, err
	}

	return provisionedDB{
		DatabaseName: dbName,
		RoleName:     roleName,
		DatabaseURL:  appURL,
		CreatedNew:   createdNew,
	}, nil
}

func dropAppDatabase(ctx context.Context, pool *pgxpool.Pool, dbName, roleName string) error {
	if dbName != "" {
		if _, err := pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, dbName); err != nil {
			return fmt.Errorf("terminate connections to %s: %w", dbName, err)
		}
		if _, err := pool.Exec(ctx, `DROP DATABASE IF EXISTS `+pgx.Identifier{dbName}.Sanitize()); err != nil {
			return fmt.Errorf("drop database %s: %w", dbName, err)
		}
	}
	if roleName != "" {
		if _, err := pool.Exec(ctx, `DROP ROLE IF EXISTS `+pgx.Identifier{roleName}.Sanitize()); err != nil {
			return fmt.Errorf("drop role %s: %w", roleName, err)
		}
	}
	return nil
}

func buildAppDatabaseURL(baseDatabaseURL, user, password, dbName string) (string, error) {
	u, err := url.Parse(baseDatabaseURL)
	if err != nil {
		return "", fmt.Errorf("parse base DATABASE_URL: %w", err)
	}
	u.User = url.UserPassword(user, password)
	u.Path = "/" + dbName
	return u.String(), nil
}

func generateRandomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
