package apps

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/garrett-buryska/ollin/internal/audit"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	minHostPort = 8081
	maxHostPort = 8999
)

// Status represents the lifecycle state of an attached App.
type Status string

const (
	StatusPulling Status = "pulling"
	StatusRunning Status = "running"
	StatusStopped Status = "stopped"
)

// AuthMode controls how Caddy forward_auth and Ollin Core authenticate requests to an App.
type AuthMode string

const (
	AuthModeProxyOnly AuthMode = "proxy_only"
	AuthModeHeaders   AuthMode = "headers"
)

const appColumns = `id::text, slug, subdomain, name, description, version, image, previous_image, source_type,
	manifest_url, icon, icon_content_type, container_id, host_port, container_port, healthcheck,
	database_name, database_user, auth_mode, inject_launcher, env_config, volumes, status, created_at, updated_at`

var (
	subdomainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	reservedSlugs    = map[string]bool{
		"ollin": true,
		"www":   true,
		"api":   true,
		"admin": true,
	}

	errValidation    = errors.New("validation error")
	errConflict      = errors.New("conflict")
	errNotFound      = errors.New("app not found")
	errOrchestration = errors.New("orchestration failed")
)

// App represents an attached containerized application stored in installed_apps.
type App struct {
	ID            string            `json:"id"`
	Slug          string            `json:"slug"`
	Subdomain     string            `json:"subdomain"`
	Name          string            `json:"name"`
	Description   string            `json:"description,omitempty"`
	Version       string            `json:"version,omitempty"`
	Image         string            `json:"image"`
	PreviousImage string            `json:"previous_image,omitempty"`
	SourceType    string            `json:"source_type"`
	ManifestURL   string            `json:"manifest_url,omitempty"`
	Icon          string            `json:"icon,omitempty"`
	IconURL       string            `json:"icon_url,omitempty"`
	ContainerID   string            `json:"container_id,omitempty"`
	HostPort      int               `json:"host_port"`
	ContainerPort int               `json:"container_port"`
	Healthcheck   string            `json:"healthcheck,omitempty"`
	DatabaseName  string            `json:"database_name,omitempty"`
	DatabaseUser  string            `json:"database_user,omitempty"`
	AuthMode       AuthMode          `json:"auth_mode"`
	InjectLauncher bool              `json:"inject_launcher"`
	EnvConfig      map[string]string `json:"env_config,omitempty"`
	Volumes       []string          `json:"volumes,omitempty"`
	Status        Status            `json:"status"`
	URL           string            `json:"url"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// AttachRawOCIInput describes a request to attach a prebuilt OCI image.
type AttachRawOCIInput struct {
	Name          string            `json:"name"`
	Subdomain     string            `json:"subdomain"`
	Image         string            `json:"image"`
	ContainerPort int               `json:"container_port"`
	Database      string            `json:"database,omitempty"`
	AuthMode       AuthMode          `json:"auth_mode,omitempty"`
	InjectLauncher *bool             `json:"inject_launcher,omitempty"`
	Icon           string            `json:"icon,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Volumes       []string          `json:"volumes,omitempty"`
}

// SourceType identifies how an App was attached to Ollin Core.
type SourceType string

const (
	SourceTypeOCI      SourceType = "oci"
	SourceTypeManifest SourceType = "manifest"
	SourceTypeCatalog  SourceType = "catalog"
)

// AttachManifestInput describes a request to attach an App from an ollin-app.json manifest or Catalog entry.
type AttachManifestInput struct {
	ManifestURL string            `json:"manifest_url"`
	SourceType  SourceType        `json:"source_type,omitempty"`
	Subdomain      string            `json:"subdomain,omitempty"`
	InjectLauncher *bool             `json:"inject_launcher,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
}

type attachSpec struct {
	Slug          string
	Subdomain     string
	Name          string
	Description   string
	Version       string
	Image         string
	SourceType    SourceType
	ManifestURL   string
	Icon          string
	ContainerPort int
	Healthcheck   string
	Database      string
	AuthMode       AuthMode
	InjectLauncher bool
	Env            map[string]string
	Volumes       []string
}

// Manager orchestrates App persistence, Docker containers, and Caddy routes.
type Manager struct {
	pool                *pgxpool.Pool
	cfg                 config.Config
	docker              DockerClient
	caddy               CaddyClient
	audit               *audit.Store
	HTTP                *http.Client
	GitHubRawBaseURL    string
	HealthcheckTimeout  time.Duration
	HealthcheckInterval time.Duration
}

// NewManager constructs an Apps Manager backed by PostgreSQL, Docker, and Caddy.
func NewManager(pool *pgxpool.Pool, cfg config.Config, docker DockerClient, caddy CaddyClient) *Manager {
	return &Manager{
		pool:   pool,
		cfg:    cfg,
		docker: docker,
		caddy:  caddy,
		audit:  audit.NewStore(pool),
	}
}

// NewDefaultManager constructs an Apps Manager wired to the configured Docker socket and Caddy Admin API.
func NewDefaultManager(pool *pgxpool.Pool, cfg config.Config) *Manager {
	return NewManager(
		pool,
		cfg,
		NewHTTPDockerClient(cfg.DockerSocket),
		NewHTTPCaddyClient(cfg.CaddyAdminURL, "127.0.0.1:8080"),
	)
}

// AttachRawOCI persists an App, pulls and starts its container, and syncs its Caddy route.
// If pull, start, or Caddy sync fails, created resources and the DB row are rolled back.
func (m *Manager) AttachRawOCI(ctx context.Context, actor Actor, in AttachRawOCIInput) (App, error) {
	norm, err := normalizeRawOCIInput(in)
	if err != nil {
		return App{}, fmt.Errorf("%w: %v", errValidation, err)
	}
	injectLauncher := true
	if in.InjectLauncher != nil {
		injectLauncher = *in.InjectLauncher
	}
	return m.attachNormalized(ctx, actor, attachSpec{
		Slug:           norm.Subdomain,
		Subdomain:      norm.Subdomain,
		Name:           norm.Name,
		Image:          norm.Image,
		SourceType:     SourceTypeOCI,
		Icon:           norm.Icon,
		ContainerPort:  norm.ContainerPort,
		Database:       norm.Database,
		AuthMode:       norm.AuthMode,
		InjectLauncher: injectLauncher,
		Env:            norm.Env,
		Volumes:        norm.Volumes,
	})
}

// AttachFromManifest resolves and validates an ollin-app.json manifest, merges defaults and
// required env inputs, and attaches the App.
func (m *Manager) AttachFromManifest(ctx context.Context, actor Actor, in AttachManifestInput) (App, error) {
	manifest, resolvedURL, err := m.ResolveAndFetchManifest(ctx, in.ManifestURL)
	if err != nil {
		return App{}, err
	}

	sub := manifest.Slug
	if strings.TrimSpace(in.Subdomain) != "" {
		sub, err = validateSubdomainSlug(in.Subdomain, "subdomain")
		if err != nil {
			return App{}, fmt.Errorf("%w: %v", errValidation, err)
		}
	}

	sourceType := SourceType(strings.ToLower(strings.TrimSpace(string(in.SourceType))))
	if sourceType == "" {
		sourceType = SourceTypeManifest
	}
	if sourceType != SourceTypeManifest && sourceType != SourceTypeCatalog {
		return App{}, fmt.Errorf("%w: source_type must be manifest or catalog", errValidation)
	}

	mergedEnv, err := mergeManifestEnv(manifest.Env, in.Env)
	if err != nil {
		return App{}, fmt.Errorf("%w: %v", errValidation, err)
	}

	injectLauncher := false
	if in.InjectLauncher != nil {
		injectLauncher = *in.InjectLauncher
	}
	return m.attachNormalized(ctx, actor, attachSpec{
		Slug:           manifest.Slug,
		Subdomain:      sub,
		Name:           manifest.Name,
		Description:    manifest.Description,
		Version:        manifest.Version,
		Image:          manifest.Image,
		SourceType:     sourceType,
		ManifestURL:    resolvedURL,
		Icon:           manifest.Icon,
		ContainerPort:  manifest.Port,
		Healthcheck:    manifest.Healthcheck,
		Database:       manifest.Database,
		AuthMode:       manifest.AuthMode,
		InjectLauncher: injectLauncher,
		Env:            mergedEnv,
		Volumes:        manifest.Volumes,
	})
}

func mergeManifestEnv(schema map[string]ManifestEnvVar, provided map[string]string) (map[string]string, error) {
	merged := normalizeEnv(provided)
	for key, spec := range schema {
		val, exists := merged[key]
		if (!exists || val == "") && spec.Default != "" {
			merged[key] = spec.Default
			val = spec.Default
		}
		if spec.Required && strings.TrimSpace(val) == "" {
			return nil, fmt.Errorf("required environment variable %q is missing", key)
		}
	}
	return merged, nil
}

func (m *Manager) attachNormalized(ctx context.Context, actor Actor, in attachSpec) (App, error) {
	rawToken, tokenHash, err := generateAppToken()
	if err != nil {
		return App{}, fmt.Errorf("%w: generate app token: %v", errOrchestration, err)
	}

	appID, hostPort, err := m.insertPullingApp(ctx, in, tokenHash)
	if err != nil {
		return App{}, err
	}

	rollbackRow := func() {
		_, _ = m.pool.Exec(context.Background(), `DELETE FROM installed_apps WHERE id = $1`, appID)
	}

	var prov provisionedDB
	if in.Database == "postgres" {
		prov, err = provisionAppDatabase(ctx, m.pool, m.cfg.DatabaseURL, in.Subdomain)
		if err != nil {
			rollbackRow()
			return App{}, fmt.Errorf("%w: provision database: %v", errOrchestration, err)
		}
	}

	rollbackAll := func() {
		rollbackRow()
		if prov.CreatedNew {
			_ = dropAppDatabase(context.Background(), m.pool, prov.DatabaseName, prov.RoleName)
		}
	}

	if err := m.docker.PullImage(ctx, in.Image); err != nil {
		rollbackAll()
		return App{}, fmt.Errorf("%w: pull image: %v", errOrchestration, err)
	}

	containerEnv := buildContainerEnv(in.Env, prov.DatabaseURL, m.cfg.CoreURL(), rawToken)

	containerSpec := ContainerSpec{
		Name:          "ollin-app-" + in.Subdomain,
		Image:         in.Image,
		HostPort:      hostPort,
		ContainerPort: in.ContainerPort,
		Env:           formatEnvSlice(containerEnv),
		Binds:         in.Volumes,
		Network:       m.cfg.AppNetwork,
	}
	containerID, err := m.docker.CreateContainer(ctx, containerSpec)
	if err != nil {
		rollbackAll()
		return App{}, fmt.Errorf("%w: create container: %v", errOrchestration, err)
	}

	if err := m.docker.StartContainer(ctx, containerID); err != nil {
		_ = m.docker.RemoveContainer(context.Background(), containerID)
		rollbackAll()
		return App{}, fmt.Errorf("%w: start container: %v", errOrchestration, err)
	}

	route := m.appRoute(in.Subdomain, hostPort, in.AuthMode, in.InjectLauncher)
	if err := m.caddy.UpsertAppRoute(ctx, route); err != nil {
		_ = m.docker.StopContainer(context.Background(), containerID)
		_ = m.docker.RemoveContainer(context.Background(), containerID)
		rollbackAll()
		return App{}, fmt.Errorf("%w: sync caddy route: %v", errOrchestration, err)
	}

	app, err := m.markRunning(ctx, appID, containerID, prov.DatabaseName, prov.RoleName)
	if err != nil {
		_ = m.caddy.RemoveAppRoute(context.Background(), route.ID)
		_ = m.docker.StopContainer(context.Background(), containerID)
		_ = m.docker.RemoveContainer(context.Background(), containerID)
		rollbackAll()
		return App{}, err
	}

	meta := map[string]any{
		"image":          app.Image,
		"host_port":      app.HostPort,
		"container_port": app.ContainerPort,
	}
	if app.DatabaseName != "" {
		meta["database_name"] = app.DatabaseName
	}

	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       actorIDPtr(actor),
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        "admin.app.attach",
		TargetType:    "app",
		TargetID:      app.ID,
		TargetLabel:   app.Subdomain,
		Metadata:      meta,
	})

	return app, nil
}

// ListAdmin returns all installed Apps ordered by creation time.
func (m *Manager) ListAdmin(ctx context.Context) ([]App, error) {
	return m.listApps(ctx, false)
}

// ListRunning returns all running Apps for the Member App Launcher.
func (m *Manager) ListRunning(ctx context.Context) ([]App, error) {
	return m.listApps(ctx, true)
}

// ProxyTargetForHost returns the local upstream URL for a running App with inject_launcher
// enabled whose configured subdomain host matches host.
func (m *Manager) ProxyTargetForHost(ctx context.Context, host string) (*url.URL, bool) {
	if m == nil || m.pool == nil {
		return nil, false
	}
	hostname := stripHostPort(host)
	if hostname == "" {
		return nil, false
	}

	rows, err := m.pool.Query(ctx, `
		SELECT subdomain, host_port
		FROM installed_apps
		WHERE status = $1 AND inject_launcher = true
	`, string(StatusRunning))
	if err != nil {
		return nil, false
	}
	defer rows.Close()

	for rows.Next() {
		var subdomain string
		var hostPort int
		if err := rows.Scan(&subdomain, &hostPort); err != nil {
			return nil, false
		}
		if strings.EqualFold(stripHostPort(m.cfg.AppHost(subdomain)), hostname) {
			return &url.URL{
				Scheme: "http",
				Host:   fmt.Sprintf("127.0.0.1:%d", hostPort),
			}, true
		}
	}
	return nil, false
}

func stripHostPort(host string) string {
	h := strings.TrimSpace(host)
	if parsed, _, err := net.SplitHostPort(h); err == nil {
		h = parsed
	}
	return strings.TrimSuffix(strings.ToLower(h), ".")
}

// Detach stops and removes an App's container and Caddy route.
// By default (deleteData == false), its PostgreSQL database and volumes are preserved.
// When deleteData is true, its database, role, and declared named volumes are dropped.
func (m *Manager) Detach(ctx context.Context, actor Actor, appID string, deleteData bool) error {
	app, err := m.getAppByID(ctx, appID)
	if err != nil {
		return err
	}

	if m.caddy != nil {
		if err := m.caddy.RemoveAppRoute(ctx, caddyRouteID(app.Subdomain)); err != nil {
			return fmt.Errorf("%w: remove caddy route: %v", errOrchestration, err)
		}
	}

	if m.docker != nil && app.ContainerID != "" {
		if err := m.docker.StopContainer(ctx, app.ContainerID); err != nil {
			return fmt.Errorf("%w: stop container: %v", errOrchestration, err)
		}
		if err := m.docker.RemoveContainer(ctx, app.ContainerID); err != nil {
			return fmt.Errorf("%w: remove container: %v", errOrchestration, err)
		}
	}

	if deleteData {
		if app.DatabaseName != "" || app.DatabaseUser != "" {
			if err := dropAppDatabase(ctx, m.pool, app.DatabaseName, app.DatabaseUser); err != nil {
				return fmt.Errorf("%w: drop database: %v", errOrchestration, err)
			}
		}
		if m.docker != nil {
			for _, vol := range app.Volumes {
				if volName := namedVolumeFromBind(vol); volName != "" {
					if err := m.docker.RemoveVolume(ctx, volName); err != nil {
						return fmt.Errorf("%w: remove volume %s: %v", errOrchestration, volName, err)
					}
				}
			}
		}
	}

	if _, err := m.pool.Exec(ctx, `DELETE FROM installed_apps WHERE id = $1`, app.ID); err != nil {
		return err
	}

	meta := map[string]any{
		"delete_data": deleteData,
		"image":       app.Image,
	}
	if app.DatabaseName != "" {
		meta["database_name"] = app.DatabaseName
	}

	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       actorIDPtr(actor),
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        "admin.app.detach",
		TargetType:    "app",
		TargetID:      app.ID,
		TargetLabel:   app.Subdomain,
		Metadata:      meta,
	})

	return nil
}

func (m *Manager) getAppByID(ctx context.Context, appID string) (App, error) {
	row := m.pool.QueryRow(ctx, `SELECT `+appColumns+` FROM installed_apps WHERE id::text = $1`, strings.TrimSpace(appID))
	app, err := m.scanApp(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return App{}, errNotFound
		}
		return App{}, err
	}
	return app, nil
}

func namedVolumeFromBind(bind string) string {
	src, _, ok := strings.Cut(strings.TrimSpace(bind), ":")
	if !ok || src == "" {
		return ""
	}
	if strings.HasPrefix(src, "/") || strings.HasPrefix(src, ".") {
		return ""
	}
	return src
}

// ReconcileRoutes idempotently upserts Caddy routes for all running Apps.
func (m *Manager) ReconcileRoutes(ctx context.Context) error {
	if m.caddy == nil {
		return nil
	}
	appsList, err := m.ListRunning(ctx)
	if err != nil {
		return err
	}

	var errs []error
	for _, app := range appsList {
		route := m.appRouteFromApp(app)
		if err := m.caddy.UpsertAppRoute(ctx, route); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", app.Subdomain, err))
		}
	}
	return errors.Join(errs...)
}

// ReconcileRoutesAdmin reconciles Caddy routes for all running Apps and records an Audit Entry.
func (m *Manager) ReconcileRoutesAdmin(ctx context.Context, actor Actor) error {
	if err := m.ReconcileRoutes(ctx); err != nil {
		return fmt.Errorf("%w: %v", errOrchestration, err)
	}

	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       actorIDPtr(actor),
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        "admin.app.reconcile",
		TargetType:    "app",
		TargetLabel:   "routes",
	})
	return nil
}

// InspectStatus returns the live container status and persisted App record.
func (m *Manager) InspectStatus(ctx context.Context, appID string) (App, ContainerStatus, error) {
	app, err := m.getAppByID(ctx, appID)
	if err != nil {
		return App{}, ContainerStatus{}, err
	}
	if m.docker == nil || app.ContainerID == "" {
		return app, ContainerStatus{State: string(app.Status), Running: app.Status == StatusRunning}, nil
	}
	status, err := m.docker.InspectContainer(ctx, app.ContainerID)
	if err != nil {
		return App{}, ContainerStatus{}, fmt.Errorf("%w: %v", errOrchestration, err)
	}
	return app, status, nil
}

// Logs fetches trailing container logs for an attached App.
func (m *Manager) Logs(ctx context.Context, appID string, tail int) (string, error) {
	app, err := m.getAppByID(ctx, appID)
	if err != nil {
		return "", err
	}
	if m.docker == nil || app.ContainerID == "" {
		return "", nil
	}
	logs, err := m.docker.ContainerLogs(ctx, app.ContainerID, tail)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errOrchestration, err)
	}
	return logs, nil
}

// Start starts an attached App's container, syncs its Caddy route, and records an Audit Entry.
func (m *Manager) Start(ctx context.Context, actor Actor, appID string) (App, error) {
	return m.transitionLifecycle(ctx, actor, appID, "admin.app.start", StatusRunning, func(containerID string) error {
		return m.docker.StartContainer(ctx, containerID)
	})
}

// Stop stops an attached App's container, removes its Caddy route, and records an Audit Entry.
func (m *Manager) Stop(ctx context.Context, actor Actor, appID string) (App, error) {
	return m.transitionLifecycle(ctx, actor, appID, "admin.app.stop", StatusStopped, func(containerID string) error {
		return m.docker.StopContainer(ctx, containerID)
	})
}

// Restart restarts an attached App's container, syncs its Caddy route, and records an Audit Entry.
func (m *Manager) Restart(ctx context.Context, actor Actor, appID string) (App, error) {
	return m.transitionLifecycle(ctx, actor, appID, "admin.app.restart", StatusRunning, func(containerID string) error {
		return m.docker.RestartContainer(ctx, containerID)
	})
}

// UpdateEnv updates an App's environment variable configuration, recreates its container, and records an Audit Entry.
func (m *Manager) UpdateEnv(ctx context.Context, actor Actor, appID string, env map[string]string) (App, error) {
	app, err := m.getAppByID(ctx, appID)
	if err != nil {
		return App{}, err
	}

	normEnv := normalizeEnv(env)
	activeImage := m.captureImmutableImage(ctx, app)
	updated, err := m.recreateContainer(ctx, app, activeImage, normEnv, app.Status == StatusRunning)
	if err != nil {
		return App{}, err
	}

	keys := make([]string, 0, len(normEnv))
	for k := range normEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       actorIDPtr(actor),
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        "admin.app.env_update",
		TargetType:    "app",
		TargetID:      updated.ID,
		TargetLabel:   updated.Subdomain,
		Metadata: map[string]any{
			"keys": keys,
		},
	})

	return updated, nil
}

// Update re-pulls an App's OCI image and recreates its container while preserving its database and volumes.
func (m *Manager) Update(ctx context.Context, actor Actor, appID string) (App, error) {
	app, err := m.getAppByID(ctx, appID)
	if err != nil {
		return App{}, err
	}

	previousImage := m.captureImmutableImage(ctx, app)
	if previousImage != "" {
		row := m.pool.QueryRow(ctx, `
			UPDATE installed_apps
			SET previous_image = $2, updated_at = now()
			WHERE id = $1
			RETURNING `+appColumns, app.ID, previousImage)
		app, err = m.scanApp(row)
		if err != nil {
			return App{}, err
		}
	}

	if m.docker != nil {
		if err := m.docker.PullImage(ctx, app.Image); err != nil {
			return App{}, fmt.Errorf("%w: pull image: %v", errOrchestration, err)
		}
	}

	wasRunning := app.Status == StatusRunning
	updated, err := m.recreateContainer(ctx, app, app.Image, app.EnvConfig, wasRunning)
	if err == nil && wasRunning && m.docker != nil {
		err = m.waitForAppHealthy(ctx, updated)
	}
	if err != nil {
		restoreTarget := app
		if updated.ContainerID != "" {
			restoreTarget.ContainerID = updated.ContainerID
		} else if current, getErr := m.getAppByID(context.Background(), app.ID); getErr == nil {
			restoreTarget.ContainerID = current.ContainerID
		}
		if _, restoreErr := m.recreateContainer(context.Background(), restoreTarget, previousImage, app.EnvConfig, wasRunning); restoreErr != nil {
			return App{}, fmt.Errorf("%w: update failed (%v) and restore failed (%v)", errOrchestration, err, restoreErr)
		}
		_, _ = m.pool.Exec(context.Background(), `UPDATE installed_apps SET previous_image = '', updated_at = now() WHERE id = $1`, app.ID)
		return App{}, fmt.Errorf("%w: update failed (restored previous container): %v", errOrchestration, err)
	}

	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       actorIDPtr(actor),
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        "admin.app.update",
		TargetType:    "app",
		TargetID:      updated.ID,
		TargetLabel:   updated.Subdomain,
		Metadata: map[string]any{
			"image":          updated.Image,
			"previous_image": updated.PreviousImage,
		},
	})

	return updated, nil
}

// UpdateOutcome represents the per-App result status of UpdateAll.
type UpdateOutcome string

const (
	UpdateOutcomeSucceeded UpdateOutcome = "succeeded"
	UpdateOutcomeFailed    UpdateOutcome = "failed"
)

// UpdateAppResult captures the outcome of updating a single App during UpdateAll.
type UpdateAppResult struct {
	AppID     string        `json:"app_id"`
	Slug      string        `json:"slug"`
	Name      string        `json:"name"`
	Subdomain string        `json:"subdomain"`
	Image     string        `json:"image"`
	Status    UpdateOutcome `json:"status"`
	Error     string        `json:"error,omitempty"`
}

// UpdateAllSummary summarizes per-App outcomes for UpdateAll.
type UpdateAllSummary struct {
	Succeeded []UpdateAppResult `json:"succeeded"`
	Failed    []UpdateAppResult `json:"failed"`
}

// UpdateAll updates all attached Apps, or only the App matching slug when non-empty.
// Any failing App's previous container is preserved by Update and recorded in Failed.
func (m *Manager) UpdateAll(ctx context.Context, actor Actor, slug string) (UpdateAllSummary, error) {
	allApps, err := m.ListAdmin(ctx)
	if err != nil {
		return UpdateAllSummary{}, err
	}

	targetSlug := strings.TrimSpace(slug)
	targets := allApps
	if targetSlug != "" {
		targets = nil
		for _, app := range allApps {
			if app.Slug == targetSlug {
				targets = append(targets, app)
				break
			}
		}
		if len(targets) == 0 {
			return UpdateAllSummary{}, fmt.Errorf("%w: app %q", errNotFound, targetSlug)
		}
	}

	summary := UpdateAllSummary{
		Succeeded: []UpdateAppResult{},
		Failed:    []UpdateAppResult{},
	}
	for _, app := range targets {
		res := UpdateAppResult{
			AppID:     app.ID,
			Slug:      app.Slug,
			Name:      app.Name,
			Subdomain: app.Subdomain,
			Image:     app.Image,
		}
		if _, err := m.Update(ctx, actor, app.ID); err != nil {
			res.Status = UpdateOutcomeFailed
			res.Error = err.Error()
			summary.Failed = append(summary.Failed, res)
			continue
		}
		res.Status = UpdateOutcomeSucceeded
		summary.Succeeded = append(summary.Succeeded, res)
	}
	return summary, nil
}

// Rollback reverts an App's container to its captured previous_image, reconciles its Caddy route, and records an Audit Entry.
func (m *Manager) Rollback(ctx context.Context, actor Actor, appID string) (App, error) {
	app, err := m.getAppByID(ctx, appID)
	if err != nil {
		return App{}, err
	}
	if strings.TrimSpace(app.PreviousImage) == "" {
		return App{}, fmt.Errorf("%w: no previous image available for rollback", errConflict)
	}

	startAfterCreate := app.Status != StatusStopped
	updated, err := m.recreateContainer(ctx, app, app.PreviousImage, app.EnvConfig, startAfterCreate)
	if err != nil {
		return App{}, err
	}

	row := m.pool.QueryRow(ctx, `
		UPDATE installed_apps
		SET previous_image = '', updated_at = now()
		WHERE id = $1
		RETURNING `+appColumns, updated.ID)
	updated, err = m.scanApp(row)
	if err != nil {
		return App{}, err
	}

	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       actorIDPtr(actor),
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        "admin.app.rollback",
		TargetType:    "app",
		TargetID:      updated.ID,
		TargetLabel:   updated.Subdomain,
		Metadata: map[string]any{
			"image":          updated.Image,
			"previous_image": app.PreviousImage,
		},
	})

	return updated, nil
}

func (m *Manager) ensureContainerRunning(ctx context.Context, containerID string) error {
	if m.docker == nil || containerID == "" {
		return nil
	}
	status, err := m.docker.InspectContainer(ctx, containerID)
	if err != nil {
		return fmt.Errorf("inspect container: %w", err)
	}
	if !status.Running && status.State != "" {
		return fmt.Errorf("container is not running (state=%s, exit_code=%d)", status.State, status.ExitCode)
	}
	return nil
}

func (m *Manager) waitForAppHealthy(ctx context.Context, app App) error {
	if err := m.ensureContainerRunning(ctx, app.ContainerID); err != nil {
		return err
	}
	if app.Healthcheck == "" {
		return nil
	}

	timeout := m.HealthcheckTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	interval := m.HealthcheckInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}

	healthPath := app.Healthcheck
	if !strings.HasPrefix(healthPath, "/") {
		healthPath = "/" + healthPath
	}
	healthURL := fmt.Sprintf("http://127.0.0.1:%d%s", app.HostPort, healthPath)
	deadline := time.Now().Add(timeout)
	var lastErr error

	for {
		if err := m.ensureContainerRunning(ctx, app.ContainerID); err != nil {
			return err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err != nil {
			return err
		}
		resp, err := m.httpClient().Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				return nil
			}
			lastErr = fmt.Errorf("healthcheck %s returned status %d", app.Healthcheck, resp.StatusCode)
		} else {
			lastErr = fmt.Errorf("healthcheck %s: %w", app.Healthcheck, err)
		}

		if time.Now().After(deadline) {
			return lastErr
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

func (m *Manager) captureImmutableImage(ctx context.Context, app App) string {
	if m.docker == nil {
		return app.Image
	}
	var candidate string
	if app.ContainerID != "" {
		if status, err := m.docker.InspectContainer(ctx, app.ContainerID); err == nil && status.Image != "" {
			candidate = status.Image
		}
	}
	lookupRef := candidate
	if lookupRef == "" {
		lookupRef = app.Image
	}
	if info, err := m.docker.InspectImage(ctx, lookupRef); err == nil {
		for _, digest := range info.RepoDigests {
			if digest != "" {
				return digest
			}
		}
		if info.ID != "" {
			return info.ID
		}
	}
	if candidate != "" {
		return candidate
	}
	return app.Image
}

func (m *Manager) recreateContainer(ctx context.Context, app App, image string, env map[string]string, startAfterCreate bool) (App, error) {
	if image == "" {
		image = app.Image
	}
	rawToken, tokenHash, err := generateAppToken()
	if err != nil {
		return App{}, fmt.Errorf("%w: generate app token: %v", errOrchestration, err)
	}

	envJSON, err := json.Marshal(env)
	if err != nil {
		return App{}, err
	}

	var dbURL string
	if app.DatabaseName != "" {
		prov, err := provisionAppDatabase(ctx, m.pool, m.cfg.DatabaseURL, app.Subdomain)
		if err != nil {
			return App{}, fmt.Errorf("%w: provision database: %v", errOrchestration, err)
		}
		dbURL = prov.DatabaseURL
	}

	clearStaleContainer := func() {
		_, _ = m.pool.Exec(context.Background(), `UPDATE installed_apps SET container_id = '', status = $2, updated_at = now() WHERE id = $1`, app.ID, string(StatusStopped))
		if m.caddy != nil {
			_ = m.caddy.RemoveAppRoute(context.Background(), caddyRouteID(app.Subdomain))
		}
	}

	newContainerID := app.ContainerID
	if m.docker != nil {
		if app.ContainerID != "" {
			if err := m.docker.StopContainer(ctx, app.ContainerID); err != nil {
				return App{}, fmt.Errorf("%w: stop container: %v", errOrchestration, err)
			}
			if err := m.docker.RemoveContainer(ctx, app.ContainerID); err != nil {
				return App{}, fmt.Errorf("%w: remove container: %v", errOrchestration, err)
			}
		}

		containerEnv := buildContainerEnv(env, dbURL, m.cfg.CoreURL(), rawToken)
		spec := ContainerSpec{
			Name:          "ollin-app-" + app.Subdomain,
			Image:         image,
			HostPort:      app.HostPort,
			ContainerPort: app.ContainerPort,
			Env:           formatEnvSlice(containerEnv),
			Binds:         app.Volumes,
			Network:       m.cfg.AppNetwork,
		}
		newContainerID, err = m.docker.CreateContainer(ctx, spec)
		if err != nil {
			clearStaleContainer()
			return App{}, fmt.Errorf("%w: create container: %v", errOrchestration, err)
		}
		if startAfterCreate {
			if err := m.docker.StartContainer(ctx, newContainerID); err != nil {
				_ = m.docker.RemoveContainer(context.Background(), newContainerID)
				clearStaleContainer()
				return App{}, fmt.Errorf("%w: start container: %v", errOrchestration, err)
			}
		}
	}

	targetStatus := StatusStopped
	if startAfterCreate {
		targetStatus = StatusRunning
		if m.caddy != nil {
			if err := m.caddy.UpsertAppRoute(ctx, m.appRouteFromApp(app)); err != nil {
				if m.docker != nil && newContainerID != "" {
					_ = m.docker.StopContainer(context.Background(), newContainerID)
					_ = m.docker.RemoveContainer(context.Background(), newContainerID)
				}
				clearStaleContainer()
				return App{}, fmt.Errorf("%w: sync caddy route: %v", errOrchestration, err)
			}
		}
	}

	row := m.pool.QueryRow(ctx, `
		UPDATE installed_apps
		SET container_id = $2, app_token_hash = $3, status = $4, env_config = $5, updated_at = now()
		WHERE id = $1
		RETURNING `+appColumns, app.ID, newContainerID, tokenHash, string(targetStatus), envJSON)
	return m.scanApp(row)
}

func buildContainerEnv(env map[string]string, dbURL, coreURL, rawToken string) map[string]string {
	containerEnv := maps.Clone(env)
	if containerEnv == nil {
		containerEnv = make(map[string]string)
	}
	if dbURL != "" {
		containerEnv["DATABASE_URL"] = dbURL
	}
	containerEnv["OLLIN_CORE_URL"] = coreURL
	containerEnv["OLLIN_APP_TOKEN"] = rawToken
	return containerEnv
}

func (m *Manager) transitionLifecycle(
	ctx context.Context,
	actor Actor,
	appID, auditAction string,
	targetStatus Status,
	dockerOp func(containerID string) error,
) (App, error) {
	app, err := m.getAppByID(ctx, appID)
	if err != nil {
		return App{}, err
	}
	if m.docker != nil && app.ContainerID == "" && targetStatus == StatusRunning {
		updated, err := m.recreateContainer(ctx, app, app.Image, app.EnvConfig, true)
		if err != nil {
			return App{}, err
		}
		_ = m.audit.Record(ctx, audit.Input{
			ActorID:       actorIDPtr(actor),
			ActorUsername: actor.Username,
			Category:      audit.CategorySecurity,
			Action:        auditAction,
			TargetType:    "app",
			TargetID:      updated.ID,
			TargetLabel:   updated.Subdomain,
			Metadata: map[string]any{
				"status": string(targetStatus),
			},
		})
		return updated, nil
	}
	if m.docker != nil && app.ContainerID != "" {
		if err := dockerOp(app.ContainerID); err != nil {
			return App{}, fmt.Errorf("%w: %v", errOrchestration, err)
		}
	}
	if m.caddy != nil {
		if targetStatus == StatusRunning {
			if err := m.caddy.UpsertAppRoute(ctx, m.appRouteFromApp(app)); err != nil {
				return App{}, fmt.Errorf("%w: sync caddy route: %v", errOrchestration, err)
			}
		} else {
			if err := m.caddy.RemoveAppRoute(ctx, caddyRouteID(app.Subdomain)); err != nil {
				return App{}, fmt.Errorf("%w: remove caddy route: %v", errOrchestration, err)
			}
		}
	}

	updated, err := m.updateAppStatus(ctx, app.ID, targetStatus)
	if err != nil {
		return App{}, err
	}

	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       actorIDPtr(actor),
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        auditAction,
		TargetType:    "app",
		TargetID:      updated.ID,
		TargetLabel:   updated.Subdomain,
		Metadata: map[string]any{
			"status": string(targetStatus),
		},
	})

	return updated, nil
}

func (m *Manager) updateAppStatus(ctx context.Context, appID string, status Status) (App, error) {
	row := m.pool.QueryRow(ctx, `
		UPDATE installed_apps
		SET status = $2, updated_at = now()
		WHERE id = $1
		RETURNING `+appColumns, appID, string(status))
	return m.scanApp(row)
}

func (m *Manager) appRouteFromApp(app App) CaddyRoute {
	return m.appRoute(app.Subdomain, app.HostPort, app.AuthMode, app.InjectLauncher)
}

func (m *Manager) appRoute(subdomain string, hostPort int, authMode AuthMode, injectLauncher bool) CaddyRoute {
	if authMode == "" {
		authMode = AuthModeProxyOnly
	}
	return CaddyRoute{
		ID:             caddyRouteID(subdomain),
		Host:           m.cfg.AppHost(subdomain),
		Upstream:       fmt.Sprintf("127.0.0.1:%d", hostPort),
		AuthMode:       authMode,
		InjectLauncher: injectLauncher,
	}
}

// SetInjectLauncher updates an App's inject_launcher flag and reconciles its Caddy route when running.
func (m *Manager) SetInjectLauncher(ctx context.Context, actor Actor, appID string, inject bool) (App, error) {
	row := m.pool.QueryRow(ctx, `
		UPDATE installed_apps
		SET inject_launcher = $2, updated_at = now()
		WHERE id = $1
		RETURNING `+appColumns, appID, inject)
	updated, err := m.scanApp(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return App{}, errNotFound
		}
		return App{}, err
	}

	if m.caddy != nil && updated.Status == StatusRunning {
		if err := m.caddy.UpsertAppRoute(ctx, m.appRouteFromApp(updated)); err != nil {
			return App{}, fmt.Errorf("%w: sync caddy route: %v", errOrchestration, err)
		}
	}

	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       actorIDPtr(actor),
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        "admin.app.launcher",
		TargetType:    "app",
		TargetID:      updated.ID,
		TargetLabel:   updated.Subdomain,
		Metadata: map[string]any{
			"inject_launcher": updated.InjectLauncher,
		},
	})

	return updated, nil
}

func (m *Manager) insertPullingApp(ctx context.Context, in attachSpec, tokenHash string) (string, int, error) {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Serialize host_port allocation across concurrent attach transactions.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('installed_apps_port_alloc'))`); err != nil {
		return "", 0, err
	}

	hostPort, err := allocateHostPort(ctx, tx)
	if err != nil {
		return "", 0, err
	}

	envJSON, err := json.Marshal(in.Env)
	if err != nil {
		return "", 0, err
	}
	volJSON, err := json.Marshal(in.Volumes)
	if err != nil {
		return "", 0, err
	}

	var id string
	err = tx.QueryRow(ctx, `
		INSERT INTO installed_apps (
			slug, subdomain, name, description, version, image, source_type, manifest_url, icon,
			host_port, container_port, healthcheck, auth_mode, inject_launcher, env_config, volumes, app_token_hash, status
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
		RETURNING id::text
	`, in.Slug, in.Subdomain, in.Name, in.Description, in.Version, in.Image, string(in.SourceType), in.ManifestURL, in.Icon,
		hostPort, in.ContainerPort, in.Healthcheck, string(in.AuthMode), in.InjectLauncher, envJSON, volJSON, tokenHash, string(StatusPulling)).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return "", 0, fmt.Errorf("%w: app %q or subdomain %q is already attached", errConflict, in.Slug, in.Subdomain)
		}
		return "", 0, err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", 0, err
	}
	return id, hostPort, nil
}

func (m *Manager) markRunning(ctx context.Context, appID, containerID, dbName, dbUser string) (App, error) {
	row := m.pool.QueryRow(ctx, `
		UPDATE installed_apps
		SET container_id = $2, database_name = $3, database_user = $4, status = $5, updated_at = now()
		WHERE id = $1
		RETURNING `+appColumns, appID, containerID, dbName, dbUser, string(StatusRunning))
	return m.scanApp(row)
}

func (m *Manager) listApps(ctx context.Context, runningOnly bool) ([]App, error) {
	query := `SELECT ` + appColumns + ` FROM installed_apps`
	if runningOnly {
		query += ` WHERE status = '` + string(StatusRunning) + `'`
	}
	query += ` ORDER BY created_at ASC`

	rows, err := m.pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	appsList := make([]App, 0)
	for rows.Next() {
		app, err := m.scanApp(rows)
		if err != nil {
			return nil, err
		}
		appsList = append(appsList, app)
	}
	return appsList, rows.Err()
}

func actorIDPtr(actor Actor) *string {
	if strings.TrimSpace(actor.ID) == "" {
		return nil
	}
	id := actor.ID
	return &id
}

func (m *Manager) scanApp(row pgx.Row) (App, error) {
	var app App
	var iconContentType string
	var envRaw, volRaw []byte
	if err := row.Scan(
		&app.ID, &app.Slug, &app.Subdomain, &app.Name, &app.Description, &app.Version,
		&app.Image, &app.PreviousImage, &app.SourceType, &app.ManifestURL, &app.Icon, &iconContentType, &app.ContainerID, &app.HostPort,
		&app.ContainerPort, &app.Healthcheck, &app.DatabaseName, &app.DatabaseUser,
		&app.AuthMode, &app.InjectLauncher, &envRaw, &volRaw,
		&app.Status, &app.CreatedAt, &app.UpdatedAt,
	); err != nil {
		return App{}, err
	}
	_ = json.Unmarshal(envRaw, &app.EnvConfig)
	_ = json.Unmarshal(volRaw, &app.Volumes)
	app.URL = m.cfg.AppOrigin(app.Subdomain, app.HostPort)
	if iconContentType != "" {
		app.IconURL = strings.TrimRight(m.cfg.OllinOrigin(), "/") + "/api/apps/" + app.ID + "/icon?v=" + strconv.FormatInt(app.UpdatedAt.UnixMilli(), 10)
	} else {
		app.IconURL = resolveAppIconURL(app.URL, app.Icon)
	}
	return app, nil
}

func resolveAppIconURL(appOrigin, icon string) string {
	trimmed := strings.TrimSpace(icon)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return trimmed
	}
	if !strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "//") {
		return ""
	}
	return strings.TrimRight(appOrigin, "/") + trimmed
}

func allocateHostPort(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `SELECT host_port FROM installed_apps ORDER BY host_port ASC`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	used := make(map[int]bool)
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return 0, err
		}
		used[p] = true
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	for port := minHostPort; port <= maxHostPort; port++ {
		if !used[port] {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no available host ports in range %d-%d", minHostPort, maxHostPort)
}

func normalizeRawOCIInput(in AttachRawOCIInput) (AttachRawOCIInput, error) {
	sub, err := validateSubdomainSlug(in.Subdomain, "subdomain")
	if err != nil {
		return AttachRawOCIInput{}, err
	}

	image := strings.TrimSpace(in.Image)
	if image == "" {
		return AttachRawOCIInput{}, errors.New("image is required")
	}
	if in.ContainerPort < 1 || in.ContainerPort > 65535 {
		return AttachRawOCIInput{}, errors.New("container_port must be between 1 and 65535")
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = sub
	}

	authMode, err := normalizeAuthMode(in.AuthMode, AuthModeProxyOnly)
	if err != nil {
		return AttachRawOCIInput{}, err
	}

	dbType, err := normalizeDatabaseType(in.Database)
	if err != nil {
		return AttachRawOCIInput{}, err
	}

	env := normalizeEnv(in.Env)

	volumes, err := normalizeVolumes(in.Volumes)
	if err != nil {
		return AttachRawOCIInput{}, err
	}

	icon, err := validateOptionalRawOCIIcon(in.Icon)
	if err != nil {
		return AttachRawOCIInput{}, err
	}

	return AttachRawOCIInput{
		Name:          name,
		Subdomain:     sub,
		Image:         image,
		ContainerPort: in.ContainerPort,
		Database:      dbType,
		AuthMode:      authMode,
		Icon:          icon,
		Env:           env,
		Volumes:       volumes,
	}, nil
}

func validateOptionalRawOCIIcon(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "/") {
		return validateAppRelativeIconPath(trimmed)
	}
	if strings.ContainsAny(trimmed, "\\ \t\r\n") {
		return "", errors.New("icon must be a valid App-relative path or http(s) URL")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", errors.New("icon must be an App-relative path starting with '/' or an http(s) URL")
	}
	return trimmed, nil
}

func validateSubdomainSlug(raw, field string) (string, error) {
	val := strings.ToLower(strings.TrimSpace(raw))
	if !subdomainPattern.MatchString(val) {
		return "", fmt.Errorf("%s must be lowercase alphanumeric or hyphens", field)
	}
	if reservedSlugs[val] {
		return "", fmt.Errorf("%s %q is reserved", field, val)
	}
	return val, nil
}

func normalizeAuthMode(raw, defaultMode AuthMode) (AuthMode, error) {
	mode := AuthMode(strings.TrimSpace(string(raw)))
	if mode == "" {
		return defaultMode, nil
	}
	if mode != AuthModeProxyOnly && mode != AuthModeHeaders {
		return "", errors.New("auth_mode must be proxy_only or headers")
	}
	return mode, nil
}

func normalizeDatabaseType(raw string) (string, error) {
	dbType := strings.ToLower(strings.TrimSpace(raw))
	if dbType == "none" {
		dbType = ""
	}
	if dbType != "" && dbType != "postgres" {
		return "", errors.New("database must be postgres or empty")
	}
	return dbType, nil
}

func normalizeVolumes(in []string) ([]string, error) {
	volumes := make([]string, 0, len(in))
	for _, v := range in {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if !strings.Contains(trimmed, ":") {
			return nil, fmt.Errorf("volume %q must be in source:target format", trimmed)
		}
		volumes = append(volumes, trimmed)
	}
	return volumes, nil
}

func normalizeEnv(in map[string]string) map[string]string {
	env := make(map[string]string, len(in))
	for k, v := range in {
		key := strings.TrimSpace(k)
		if key != "" {
			env[key] = v
		}
	}
	return env
}

func formatEnvSlice(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

func caddyRouteID(subdomain string) string {
	return "ollin_app_" + subdomain
}

func generateAppToken() (raw string, hash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	return raw, hashAppToken(raw), nil
}

func hashAppToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// MaxIconBytes is the maximum permitted size for an uploaded custom App icon (1 MiB).
const MaxIconBytes = 1 << 20

var svgEventAttrPattern = regexp.MustCompile(`(?i)\bon[a-z]+\s*=`)

// ValidateUploadedIcon verifies that data is a non-empty PNG, WebP, or safe SVG within MaxIconBytes
// and returns its canonical MIME content type.
func ValidateUploadedIcon(data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("icon file is empty")
	}
	if len(data) > MaxIconBytes {
		return "", errors.New("icon file must be 1 MiB or smaller")
	}
	if len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")) {
		return "image/png", nil
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp", nil
	}
	if utf8.Valid(data) {
		lower := strings.ToLower(strings.TrimSpace(string(data)))
		if (strings.HasPrefix(lower, "<svg") || strings.HasPrefix(lower, "<?xml")) &&
			strings.Contains(lower, "<svg") && strings.Contains(lower, "</svg>") {
			if strings.Contains(lower, "<script") || strings.Contains(lower, "javascript:") || svgEventAttrPattern.MatchString(lower) {
				return "", errors.New("svg icon must not contain scripts or event handlers")
			}
			return "image/svg+xml", nil
		}
	}
	return "", errors.New("icon must be a valid PNG, SVG, or WebP image")
}

// SetCustomIcon stores an uploaded custom icon image for a raw OCI App.
func (m *Manager) SetCustomIcon(ctx context.Context, actor Actor, appID string, data []byte) (App, error) {
	contentType, err := ValidateUploadedIcon(data)
	if err != nil {
		return App{}, fmt.Errorf("%w: %v", errValidation, err)
	}
	return m.updateRawOCIIcon(ctx, actor, appID, "", data, contentType, map[string]any{
		"content_type": contentType,
	})
}

// SetIconPathOrURL updates or clears the icon path/URL for a raw OCI App, clearing any stored icon bytes.
func (m *Manager) SetIconPathOrURL(ctx context.Context, actor Actor, appID, rawIcon string) (App, error) {
	validated, err := validateOptionalRawOCIIcon(rawIcon)
	if err != nil {
		return App{}, fmt.Errorf("%w: %v", errValidation, err)
	}
	return m.updateRawOCIIcon(ctx, actor, appID, validated, nil, "", map[string]any{
		"icon": validated,
	})
}

func (m *Manager) updateRawOCIIcon(
	ctx context.Context,
	actor Actor,
	appID string,
	iconPath string,
	iconData []byte,
	contentType string,
	auditMeta map[string]any,
) (App, error) {
	app, err := m.getAppByID(ctx, appID)
	if err != nil {
		return App{}, err
	}
	if app.SourceType != string(SourceTypeOCI) {
		return App{}, fmt.Errorf("%w: custom icons are only supported for raw OCI Apps", errValidation)
	}

	row := m.pool.QueryRow(ctx, `
		UPDATE installed_apps
		SET icon = $2, icon_data = $3, icon_content_type = $4, updated_at = now()
		WHERE id = $1
		RETURNING `+appColumns, appID, iconPath, iconData, contentType)
	updated, err := m.scanApp(row)
	if err != nil {
		return App{}, err
	}

	meta := map[string]any{"slug": updated.Slug}
	maps.Copy(meta, auditMeta)
	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       actorIDPtr(actor),
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        "admin.app.icon_update",
		TargetType:    "app",
		TargetID:      updated.ID,
		Metadata:      meta,
	})
	return updated, nil
}

// GetIconData returns the stored custom icon bytes and MIME content type for an App.
func (m *Manager) GetIconData(ctx context.Context, appID string) ([]byte, string, error) {
	var data []byte
	var contentType string
	err := m.pool.QueryRow(ctx, `
		SELECT icon_data, icon_content_type
		FROM installed_apps
		WHERE id = $1
	`, appID).Scan(&data, &contentType)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", fmt.Errorf("%w: %s", errNotFound, appID)
		}
		return nil, "", err
	}
	if len(data) == 0 || contentType == "" {
		return nil, "", fmt.Errorf("%w: icon not found for app %s", errNotFound, appID)
	}
	return data, contentType, nil
}
