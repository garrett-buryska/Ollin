package apps

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Actor identifies the authenticated Member performing an App action.
type Actor struct {
	ID       string
	Username string
	IsAdmin  bool
}

// AuthFunc extracts and authorizes the caller for an App endpoint.
type AuthFunc func(w http.ResponseWriter, r *http.Request) (Actor, bool)

// AdminAttachHandler handles POST /api/admin/apps for both raw OCI images and Manifest/Catalog installs.
func (m *Manager) AdminAttachHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := requireAdmin(w, r)
		if !ok {
			return
		}
		var in struct {
			AttachRawOCIInput
			ManifestURL string          `json:"manifest_url"`
			SourceType  SourceType      `json:"source_type"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}

		var (
			app App
			err error
		)
		if strings.TrimSpace(in.ManifestURL) != "" {
			app, err = m.AttachFromManifest(r.Context(), actor, AttachManifestInput{
				ManifestURL:    in.ManifestURL,
				SourceType:     in.SourceType,
				Subdomain:      in.Subdomain,
				InjectLauncher: in.InjectLauncher,
				Env:            in.Env,
			})
		} else {
			app, err = m.AttachRawOCI(r.Context(), actor, in.AttachRawOCIInput)
		}
		if err != nil {
			writeAppError(w, err, "failed to attach app")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"app": app})
	}
}

// AdminListHandler handles GET /api/admin/apps.
func (m *Manager) AdminListHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return m.listHandler(requireAdmin, false)
}

// AdminDetachHandler handles DELETE /api/admin/apps/{id}.
func (m *Manager) AdminDetachHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, appID, ok := requireAdminWithAppID(w, r, requireAdmin)
		if !ok {
			return
		}

		deleteData := r.URL.Query().Get("delete_data") == "true"
		if !deleteData && r.Body != nil {
			var body struct {
				DeleteData bool `json:"delete_data"`
			}
			err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
			if err != nil && !errors.Is(err, io.EOF) {
				writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
				return
			}
			deleteData = body.DeleteData
		}

		err := m.Detach(r.Context(), actor, appID, deleteData)
		if err != nil {
			writeAppError(w, err, "failed to detach app")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"detached": true})
	}
}

// AdminStartHandler handles POST /api/admin/apps/{id}/start.
func (m *Manager) AdminStartHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return m.appActionHandler(requireAdmin, "failed to start app", m.Start)
}

// AdminStopHandler handles POST /api/admin/apps/{id}/stop.
func (m *Manager) AdminStopHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return m.appActionHandler(requireAdmin, "failed to stop app", m.Stop)
}

// AdminRestartHandler handles POST /api/admin/apps/{id}/restart.
func (m *Manager) AdminRestartHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return m.appActionHandler(requireAdmin, "failed to restart app", m.Restart)
}

// AdminUpdateHandler handles POST /api/admin/apps/{id}/update.
func (m *Manager) AdminUpdateHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return m.appActionHandler(requireAdmin, "failed to update app", m.Update)
}

// AdminUpdateAllHandler handles POST /api/admin/apps/update-all.
func (m *Manager) AdminUpdateAllHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := requireAdmin(w, r)
		if !ok {
			return
		}
		summary, err := m.UpdateAll(r.Context(), actor, "")
		if err != nil {
			writeAppError(w, err, "failed to update apps")
			return
		}
		writeJSON(w, http.StatusOK, summary)
	}
}

// AdminRollbackHandler handles POST /api/admin/apps/{id}/rollback.
func (m *Manager) AdminRollbackHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return m.appActionHandler(requireAdmin, "failed to rollback app", m.Rollback)
}

// AdminUpdateEnvHandler handles PUT /api/admin/apps/{id}/env.
func (m *Manager) AdminUpdateEnvHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, appID, ok := requireAdminWithAppID(w, r, requireAdmin)
		if !ok {
			return
		}
		var body struct {
			Env map[string]string `json:"env"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		app, err := m.UpdateEnv(r.Context(), actor, appID, body.Env)
		if err != nil {
			writeAppError(w, err, "failed to update app environment")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"app": app})
	}
}

// AdminStatusHandler handles GET /api/admin/apps/{id}/status.
func (m *Manager) AdminStatusHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, appID, ok := requireAdminWithAppID(w, r, requireAdmin)
		if !ok {
			return
		}
		app, status, err := m.InspectStatus(r.Context(), appID)
		if err != nil {
			writeAppError(w, err, "failed to inspect app status")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"app": app, "status": status})
	}
}

// AdminLogsHandler handles GET /api/admin/apps/{id}/logs.
func (m *Manager) AdminLogsHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, appID, ok := requireAdminWithAppID(w, r, requireAdmin)
		if !ok {
			return
		}
		tail := 200
		if rawTail := r.URL.Query().Get("tail"); rawTail != "" {
			if parsed, err := strconv.Atoi(rawTail); err == nil && parsed > 0 {
				tail = min(parsed, 5000)
			}
		}
		logs, err := m.Logs(r.Context(), appID, tail)
		if err != nil {
			writeAppError(w, err, "failed to fetch app logs")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
	}
}

// AdminReconcileHandler handles POST /api/admin/apps/reconcile.
func (m *Manager) AdminReconcileHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := requireAdmin(w, r)
		if !ok {
			return
		}
		if err := m.ReconcileRoutesAdmin(r.Context(), actor); err != nil {
			writeAppError(w, err, "failed to reconcile caddy routes")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"reconciled": true})
	}
}

func (m *Manager) appActionHandler(
	requireAdmin AuthFunc,
	fallbackMsg string,
	action func(ctx context.Context, actor Actor, appID string) (App, error),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, appID, ok := requireAdminWithAppID(w, r, requireAdmin)
		if !ok {
			return
		}
		app, err := action(r.Context(), actor, appID)
		if err != nil {
			writeAppError(w, err, fallbackMsg)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"app": app})
	}
}

func requireAdminWithAppID(w http.ResponseWriter, r *http.Request, requireAdmin AuthFunc) (Actor, string, bool) {
	actor, ok := requireAdmin(w, r)
	if !ok {
		return Actor{}, "", false
	}
	appID := r.PathValue("id")
	if appID == "" {
		writeJSONError(w, http.StatusBadRequest, "app id is required")
		return Actor{}, "", false
	}
	return actor, appID, true
}

func writeAppError(w http.ResponseWriter, err error, fallbackMsg string) {
	switch {
	case errors.Is(err, errValidation):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, errConflict):
		writeJSONError(w, http.StatusConflict, err.Error())
	case errors.Is(err, errNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errOrchestration):
		writeJSONError(w, http.StatusBadGateway, err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, fallbackMsg)
	}
}

// AdminCatalogHandler handles GET /api/admin/catalog.
func (m *Manager) AdminCatalogHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireAdmin(w, r); !ok {
			return
		}
		entries, err := m.LoadCatalog(r.Context())
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
	}
}

// AdminManifestPreviewHandler handles POST /api/admin/apps/manifest/preview.
func (m *Manager) AdminManifestPreviewHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireAdmin(w, r); !ok {
			return
		}
		var body struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		manifest, resolvedURL, err := m.ResolveAndFetchManifest(r.Context(), body.URL)
		if err != nil {
			writeAppError(w, err, "failed to preview manifest")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"manifest":     manifest,
			"resolved_url": resolvedURL,
		})
	}
}

// LauncherListHandler handles GET /api/apps for authenticated Members.
func (m *Manager) LauncherListHandler(requireAuth AuthFunc) http.HandlerFunc {
	return m.listHandler(requireAuth, true)
}

func (m *Manager) listHandler(requireAuth AuthFunc, runningOnly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireAuth(w, r); !ok {
			return
		}
		items, err := m.listApps(r.Context(), runningOnly)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to list apps")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"apps": items})
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// AdminUpdateLauncherHandler handles PUT /api/admin/apps/{id}/launcher.
func (m *Manager) AdminUpdateLauncherHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, appID, ok := requireAdminWithAppID(w, r, requireAdmin)
		if !ok {
			return
		}
		var body struct {
			InjectLauncher *bool `json:"inject_launcher"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil || body.InjectLauncher == nil {
			writeJSONError(w, http.StatusBadRequest, "inject_launcher boolean is required")
			return
		}
		app, err := m.SetInjectLauncher(r.Context(), actor, appID, *body.InjectLauncher)
		if err != nil {
			writeAppError(w, err, "failed to update launcher injection")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"app": app})
	}
}

// AdminUpdateIconHandler handles PUT /api/admin/apps/{id}/icon for uploading an icon file or setting an icon path/URL.
func (m *Manager) AdminUpdateIconHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, appID, ok := requireAdminWithAppID(w, r, requireAdmin)
		if !ok {
			return
		}

		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if strings.HasPrefix(ct, "multipart/form-data") {
			r.Body = http.MaxBytesReader(w, r.Body, MaxIconBytes+64*1024)
			if err := r.ParseMultipartForm(MaxIconBytes); err != nil {
				writeJSONError(w, http.StatusBadRequest, "icon upload must be 1 MiB or smaller")
				return
			}
			file, _, err := r.FormFile("icon")
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "icon file field is required")
				return
			}
			defer func() { _ = file.Close() }()

			data, err := io.ReadAll(io.LimitReader(file, MaxIconBytes+1))
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "failed to read icon file")
				return
			}
			app, err := m.SetCustomIcon(r.Context(), actor, appID, data)
			if err != nil {
				writeAppError(w, err, "failed to update App icon")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"app": app})
			return
		}

		var body struct {
			Icon string `json:"icon"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		app, err := m.SetIconPathOrURL(r.Context(), actor, appID, body.Icon)
		if err != nil {
			writeAppError(w, err, "failed to update App icon")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"app": app})
	}
}

// AdminDeleteIconHandler handles DELETE /api/admin/apps/{id}/icon.
func (m *Manager) AdminDeleteIconHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, appID, ok := requireAdminWithAppID(w, r, requireAdmin)
		if !ok {
			return
		}
		app, err := m.SetIconPathOrURL(r.Context(), actor, appID, "")
		if err != nil {
			writeAppError(w, err, "failed to clear App icon")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"app": app})
	}
}

// AppIconHandler handles GET /api/apps/{id}/icon for authenticated Members.
func (m *Manager) AppIconHandler(requireAuth AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := requireAuth(w, r); !ok {
			return
		}
		appID := r.PathValue("id")
		if appID == "" {
			writeJSONError(w, http.StatusBadRequest, "app id is required")
			return
		}
		data, contentType, err := m.GetIconData(r.Context(), appID)
		if err != nil {
			writeAppError(w, err, "failed to load app icon")
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		if contentType == "image/svg+xml" {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
}
