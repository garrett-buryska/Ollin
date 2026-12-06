package apps

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
)

// Actor identifies the authenticated Member performing an App action.
type Actor struct {
	ID       string
	Username string
	IsAdmin  bool
}

// AuthFunc extracts and authorizes the caller for an App endpoint.
type AuthFunc func(w http.ResponseWriter, r *http.Request) (Actor, bool)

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
	return m.listHandler(requireAdmin, false)
}

// AdminDetachHandler handles DELETE /api/admin/apps/{id}.
func (m *Manager) AdminDetachHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := requireAdmin(w, r)
		if !ok {
			return
		}
		appID := r.PathValue("id")
		if appID == "" {
			writeJSONError(w, http.StatusBadRequest, "app id is required")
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

// AdminUpdateEnvHandler handles PUT /api/admin/apps/{id}/env.
func (m *Manager) AdminUpdateEnvHandler(requireAdmin AuthFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := requireAdmin(w, r)
		if !ok {
			return
		}
		appID := r.PathValue("id")
		if appID == "" {
			writeJSONError(w, http.StatusBadRequest, "app id is required")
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
		if _, ok := requireAdmin(w, r); !ok {
			return
		}
		appID := r.PathValue("id")
		if appID == "" {
			writeJSONError(w, http.StatusBadRequest, "app id is required")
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
		if _, ok := requireAdmin(w, r); !ok {
			return
		}
		appID := r.PathValue("id")
		if appID == "" {
			writeJSONError(w, http.StatusBadRequest, "app id is required")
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
		actor, ok := requireAdmin(w, r)
		if !ok {
			return
		}
		appID := r.PathValue("id")
		if appID == "" {
			writeJSONError(w, http.StatusBadRequest, "app id is required")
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
