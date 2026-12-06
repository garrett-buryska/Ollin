package apps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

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
	SourceType    string            `json:"source_type"`
	ManifestURL   string            `json:"manifest_url,omitempty"`
	ContainerID   string            `json:"container_id,omitempty"`
	HostPort      int               `json:"host_port"`
	ContainerPort int               `json:"container_port"`
	Healthcheck   string            `json:"healthcheck,omitempty"`
	AuthMode      string            `json:"auth_mode"`
	EnvConfig     map[string]string `json:"env_config,omitempty"`
	Volumes       []string          `json:"volumes,omitempty"`
	Status        string            `json:"status"`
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
	AuthMode      string            `json:"auth_mode,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Volumes       []string          `json:"volumes,omitempty"`
}

// Actor identifies the authenticated Member performing an App action.
type Actor struct {
	ID       string
	Username string
	IsAdmin  bool
}

// AuthFunc extracts and authorizes the caller for an App endpoint.
type AuthFunc func(w http.ResponseWriter, r *http.Request) (Actor, bool)

// Manager orchestrates App persistence, Docker containers, and Caddy routes.
type Manager struct {
	pool   *pgxpool.Pool
	cfg    config.Config
	docker DockerClient
	caddy  CaddyClient
	audit  *audit.Store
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

// AttachRawOCI persists an App, pulls and starts its container, and syncs its Caddy route.
// If pull, start, or Caddy sync fails, created resources and the DB row are rolled back.
func (m *Manager) AttachRawOCI(ctx context.Context, actor Actor, in AttachRawOCIInput) (App, error) {
	norm, err := normalizeRawOCIInput(in)
	if err != nil {
		return App{}, fmt.Errorf("%w: %v", errValidation, err)
	}

	appID, hostPort, err := m.insertPullingApp(ctx, norm)
	if err != nil {
		return App{}, err
	}

	rollbackRow := func() {
		_, _ = m.pool.Exec(context.Background(), `DELETE FROM installed_apps WHERE id = $1`, appID)
	}

	if err := m.docker.PullImage(ctx, norm.Image); err != nil {
		rollbackRow()
		return App{}, fmt.Errorf("%w: pull image: %v", errOrchestration, err)
	}

	spec := ContainerSpec{
		Name:          "ollin-app-" + norm.Subdomain,
		Image:         norm.Image,
		HostPort:      hostPort,
		ContainerPort: norm.ContainerPort,
		Env:           formatEnvSlice(norm.Env),
		Binds:         norm.Volumes,
	}
	containerID, err := m.docker.CreateContainer(ctx, spec)
	if err != nil {
		rollbackRow()
		return App{}, fmt.Errorf("%w: create container: %v", errOrchestration, err)
	}

	if err := m.docker.StartContainer(ctx, containerID); err != nil {
		_ = m.docker.RemoveContainer(context.Background(), containerID)
		rollbackRow()
		return App{}, fmt.Errorf("%w: start container: %v", errOrchestration, err)
	}

	route := CaddyRoute{
		ID:       caddyRouteID(norm.Subdomain),
		Host:     m.cfg.AppHost(norm.Subdomain),
		Upstream: fmt.Sprintf("127.0.0.1:%d", hostPort),
	}
	if err := m.caddy.UpsertAppRoute(ctx, route); err != nil {
		_ = m.docker.StopContainer(context.Background(), containerID)
		_ = m.docker.RemoveContainer(context.Background(), containerID)
		rollbackRow()
		return App{}, fmt.Errorf("%w: sync caddy route: %v", errOrchestration, err)
	}

	app, err := m.markRunning(ctx, appID, containerID)
	if err != nil {
		_ = m.caddy.RemoveAppRoute(context.Background(), route.ID)
		_ = m.docker.StopContainer(context.Background(), containerID)
		_ = m.docker.RemoveContainer(context.Background(), containerID)
		rollbackRow()
		return App{}, err
	}

	_ = m.audit.Record(ctx, audit.Input{
		ActorID:       &actor.ID,
		ActorUsername: actor.Username,
		Category:      audit.CategorySecurity,
		Action:        "admin.app.attach",
		TargetType:    "app",
		TargetID:      app.ID,
		TargetLabel:   app.Subdomain,
		Metadata: map[string]any{
			"image":          app.Image,
			"host_port":      app.HostPort,
			"container_port": app.ContainerPort,
		},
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
		route := CaddyRoute{
			ID:       caddyRouteID(app.Slug),
			Host:     m.cfg.AppHost(app.Subdomain),
			Upstream: fmt.Sprintf("127.0.0.1:%d", app.HostPort),
		}
		if err := m.caddy.UpsertAppRoute(ctx, route); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", app.Subdomain, err))
		}
	}
	return errors.Join(errs...)
}

// AdminAttachHandler handles POST /api/admin/apps.
func (m *Manager) AdminAttachHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := requireAdmin(w, r)
		if !ok {
			return
		}
		var in AttachRawOCIInput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}

		app, err := m.AttachRawOCI(r.Context(), actor, in)
		if err != nil {
			switch {
			case errors.Is(err, errValidation):
				writeJSONError(w, http.StatusBadRequest, err.Error())
			case errors.Is(err, errConflict):
				writeJSONError(w, http.StatusConflict, err.Error())
			case errors.Is(err, errOrchestration):
				writeJSONError(w, http.StatusBadGateway, err.Error())
			default:
				writeJSONError(w, http.StatusInternalServerError, "failed to attach app")
			}
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"app": app})
	}
}

// AdminListHandler handles GET /api/admin/apps.
func (m *Manager) AdminListHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireAdmin(w, r); !ok {
			return
		}
		items, err := m.ListAdmin(r.Context())
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to list apps")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"apps": items})
	}
}

// LauncherListHandler handles GET /api/apps for authenticated Members.
func (m *Manager) LauncherListHandler(requireAuth AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireAuth(w, r); !ok {
			return
		}
		items, err := m.ListRunning(r.Context())
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to list apps")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"apps": items})
	}
}

func (m *Manager) insertPullingApp(ctx context.Context, in AttachRawOCIInput) (string, int, error) {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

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
			slug, subdomain, name, image, source_type, host_port, container_port,
			auth_mode, env_config, volumes, status
		)
		VALUES ($1, $2, $3, $4, 'oci', $5, $6, $7, $8, $9, 'pulling')
		RETURNING id::text
	`, in.Subdomain, in.Subdomain, in.Name, in.Image, hostPort, in.ContainerPort, in.AuthMode, envJSON, volJSON).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return "", 0, fmt.Errorf("%w: subdomain %q is already attached", errConflict, in.Subdomain)
		}
		return "", 0, err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", 0, err
	}
	return id, hostPort, nil
}

func (m *Manager) markRunning(ctx context.Context, appID, containerID string) (App, error) {
	var app App
	var envRaw, volRaw []byte
	err := m.pool.QueryRow(ctx, `
		UPDATE installed_apps
		SET container_id = $2, status = 'running', updated_at = now()
		WHERE id = $1
		RETURNING id::text, slug, subdomain, name, description, version, image, source_type,
		          manifest_url, container_id, host_port, container_port, healthcheck,
		          auth_mode, env_config, volumes, status, created_at, updated_at
	`, appID, containerID).Scan(
		&app.ID, &app.Slug, &app.Subdomain, &app.Name, &app.Description, &app.Version,
		&app.Image, &app.SourceType, &app.ManifestURL, &app.ContainerID, &app.HostPort,
		&app.ContainerPort, &app.Healthcheck, &app.AuthMode, &envRaw, &volRaw,
		&app.Status, &app.CreatedAt, &app.UpdatedAt,
	)
	if err != nil {
		return App{}, err
	}
	_ = json.Unmarshal(envRaw, &app.EnvConfig)
	_ = json.Unmarshal(volRaw, &app.Volumes)
	app.URL = m.cfg.AppOrigin(app.Subdomain, app.HostPort)
	return app, nil
}

func (m *Manager) listApps(ctx context.Context, runningOnly bool) ([]App, error) {
	query := `
		SELECT id::text, slug, subdomain, name, description, version, image, source_type,
		       manifest_url, container_id, host_port, container_port, healthcheck,
		       auth_mode, env_config, volumes, status, created_at, updated_at
		FROM installed_apps
	`
	if runningOnly {
		query += ` WHERE status = 'running'`
	}
	query += ` ORDER BY created_at ASC`

	rows, err := m.pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	appsList := make([]App, 0)
	for rows.Next() {
		var app App
		var envRaw, volRaw []byte
		if err := rows.Scan(
			&app.ID, &app.Slug, &app.Subdomain, &app.Name, &app.Description, &app.Version,
			&app.Image, &app.SourceType, &app.ManifestURL, &app.ContainerID, &app.HostPort,
			&app.ContainerPort, &app.Healthcheck, &app.AuthMode, &envRaw, &volRaw,
			&app.Status, &app.CreatedAt, &app.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(envRaw, &app.EnvConfig)
		_ = json.Unmarshal(volRaw, &app.Volumes)
		app.URL = m.cfg.AppOrigin(app.Subdomain, app.HostPort)
		appsList = append(appsList, app)
	}
	return appsList, rows.Err()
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
	sub := strings.ToLower(strings.TrimSpace(in.Subdomain))
	if !subdomainPattern.MatchString(sub) {
		return AttachRawOCIInput{}, errors.New("subdomain must be lowercase alphanumeric or hyphens")
	}
	if reservedSlugs[sub] {
		return AttachRawOCIInput{}, fmt.Errorf("subdomain %q is reserved", sub)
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

	authMode := strings.TrimSpace(in.AuthMode)
	if authMode == "" {
		authMode = "proxy_only"
	}
	if authMode != "proxy_only" && authMode != "headers" {
		return AttachRawOCIInput{}, errors.New("auth_mode must be proxy_only or headers")
	}

	env := make(map[string]string, len(in.Env))
	for k, v := range in.Env {
		key := strings.TrimSpace(k)
		if key != "" {
			env[key] = v
		}
	}

	volumes := make([]string, 0, len(in.Volumes))
	for _, v := range in.Volumes {
		trimmed := strings.TrimSpace(v)
		if trimmed != "" {
			volumes = append(volumes, trimmed)
		}
	}

	return AttachRawOCIInput{
		Name:          name,
		Subdomain:     sub,
		Image:         image,
		ContainerPort: in.ContainerPort,
		AuthMode:      authMode,
		Env:           env,
		Volumes:       volumes,
	}, nil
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

func caddyRouteID(slug string) string {
	return "ollin_app_" + slug
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
