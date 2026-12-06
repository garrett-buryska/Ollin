package apps

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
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
			switch {
			case errors.Is(err, errNotFound):
				writeJSONError(w, http.StatusNotFound, err.Error())
			case errors.Is(err, errOrchestration):
				writeJSONError(w, http.StatusBadGateway, err.Error())
			default:
				writeJSONError(w, http.StatusInternalServerError, "failed to detach app")
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"detached": true})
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
