package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/garrett-buryska/ollin/internal/apps"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/internal/db"
	"github.com/garrett-buryska/ollin/internal/server"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		log.Fatal(err)
	}
}

type appsManagerFactory func(pool *pgxpool.Pool, cfg config.Config) *apps.Manager

func run(ctx context.Context, args []string, stdout io.Writer) error {
	return runWithDeps(ctx, args, stdout, apps.NewDefaultManager)
}

func runWithDeps(ctx context.Context, args []string, stdout io.Writer, newAppsMgr appsManagerFactory) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer pool.Close()

	if err := db.Migrate(ctx, pool); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}

	if len(args) > 0 {
		switch args[0] {
		case "reset-admin":
			if err := db.ResetAdmin(ctx, pool, cfg.AdminUsername, cfg.AdminPassword); err != nil {
				return fmt.Errorf("reset-admin: %w", err)
			}
			_, _ = fmt.Fprintln(stdout, "Admin credentials, 2FA, passkeys, and active sessions reset.")
			return nil
		case "update-apps":
			if len(args) > 2 {
				return fmt.Errorf("usage: ollin update-apps [slug]")
			}
			slug := ""
			if len(args) == 2 {
				slug = args[1]
			}
			if newAppsMgr == nil {
				newAppsMgr = apps.NewDefaultManager
			}
			appsMgr := newAppsMgr(pool, cfg)
			actor := apps.Actor{Username: cfg.AdminUsername, IsAdmin: true}
			summary, err := appsMgr.UpdateAll(ctx, actor, slug)
			if err != nil {
				return fmt.Errorf("update-apps: %w", err)
			}
			for _, item := range summary.Succeeded {
				_, _ = fmt.Fprintf(stdout, "succeeded: %s (%s)\n", item.Slug, item.Image)
			}
			for _, item := range summary.Failed {
				_, _ = fmt.Fprintf(stdout, "failed: %s (%s): %s\n", item.Slug, item.Image, item.Error)
			}
			if len(summary.Succeeded) == 0 && len(summary.Failed) == 0 {
				_, _ = fmt.Fprintln(stdout, "No attached apps to update.")
			}
			if len(summary.Failed) > 0 {
				return fmt.Errorf("update-apps: %d app(s) failed to update", len(summary.Failed))
			}
			return nil
		default:
			return fmt.Errorf("unknown subcommand %q", args[0])
		}
	}

	if err := db.SeedAdmin(ctx, pool, cfg.AdminUsername, cfg.AdminPassword); err != nil {
		return fmt.Errorf("seed admin: %w", err)
	}

	appsMgr := apps.NewDefaultManager(pool, cfg)
	if err := appsMgr.ReconcileRoutes(ctx); err != nil {
		log.Printf("app route reconciliation warning: %v", err)
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.NewWithDeps(pool, cfg, server.Deps{Apps: appsMgr}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("Ollin listening on %s (origin: %s)", cfg.Addr, cfg.Origin)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown error: %w", err)
	}
	return nil
}
