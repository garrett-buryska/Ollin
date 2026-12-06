package server

import (
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/garrett-buryska/ollin/internal/apps"
	"github.com/garrett-buryska/ollin/internal/audit"
	"github.com/garrett-buryska/ollin/internal/auth"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/web"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Deps holds optional pre-constructed dependencies for server.NewWithDeps.
type Deps struct {
	Apps *apps.Manager
}

// New builds the root HTTP handler for Ollin, wiring API routes and the embedded SPA.
func New(pool *pgxpool.Pool, cfg config.Config) http.Handler {
	return NewWithDeps(pool, cfg, Deps{})
}

// NewWithDeps builds the root HTTP handler with injected dependencies (such as an apps.Manager).
func NewWithDeps(pool *pgxpool.Pool, cfg config.Config, deps Deps) http.Handler {
	mux := http.NewServeMux()
	authHandler := auth.NewHandler(pool, cfg)
	auditStore := audit.NewStore(pool)
	appsMgr := deps.Apps
	if appsMgr == nil {
		appsMgr = apps.NewDefaultManager(pool, cfg)
	}

	mux.HandleFunc("POST /api/auth/login", authHandler.Login)
	mux.HandleFunc("POST /api/auth/logout", authHandler.Logout)
	mux.HandleFunc("POST /api/auth/sessions/revoke-others", authHandler.RevokeOtherSessions)
	mux.HandleFunc("GET /api/auth/me", authHandler.Me)
	mux.HandleFunc("GET /api/auth/verify", authHandler.Verify)
	mux.HandleFunc("POST /api/auth/totp/enroll/setup", authHandler.TOTPEnrollSetup)
	mux.HandleFunc("POST /api/auth/totp/enroll/verify", authHandler.TOTPEnrollVerify)
	mux.HandleFunc("POST /api/auth/totp/verify", authHandler.TOTPVerify)
	mux.HandleFunc("POST /api/auth/totp/rotate/setup", authHandler.TOTPRotateSetup)
	mux.HandleFunc("POST /api/auth/totp/rotate/confirm", authHandler.TOTPRotateConfirm)
	mux.HandleFunc("GET /api/auth/passkeys", authHandler.PasskeyList)
	mux.HandleFunc("DELETE /api/auth/passkeys/{id}", authHandler.PasskeyDelete)
	mux.HandleFunc("POST /api/auth/passkeys/register/begin", authHandler.PasskeyRegisterBegin)
	mux.HandleFunc("POST /api/auth/passkeys/register/finish", authHandler.PasskeyRegisterFinish)
	mux.HandleFunc("POST /api/auth/passkeys/login/begin", authHandler.PasskeyLoginBegin)
	mux.HandleFunc("POST /api/auth/passkeys/login/finish", authHandler.PasskeyLoginFinish)
	mux.HandleFunc("POST /api/admin/invites", authHandler.CreateInvite)
	mux.HandleFunc("GET /api/admin/invites", authHandler.ListInvites)
	mux.HandleFunc("DELETE /api/admin/invites/{id}", authHandler.RevokeInvite)
	mux.HandleFunc("GET /api/invites/{token}", authHandler.GetInvite)
	mux.HandleFunc("POST /api/invites/{token}/accept", authHandler.AcceptInvite)
	mux.HandleFunc("GET /api/admin/members", authHandler.ListMembers)
	mux.HandleFunc("POST /api/admin/members/{id}/disable", authHandler.DisableMember)
	mux.HandleFunc("POST /api/admin/members/{id}/enable", authHandler.EnableMember)
	mux.HandleFunc("DELETE /api/admin/members/{id}", authHandler.DeleteMember)
	mux.HandleFunc("POST /api/admin/members/{id}/reset-auth", authHandler.ResetMemberAuth)
	mux.HandleFunc("GET /api/audit", auditStore.ListHandler(func(w http.ResponseWriter, r *http.Request) (audit.Actor, bool) {
		m, ok := authHandler.RequireAuthenticated(w, r)
		if !ok {
			return audit.Actor{}, false
		}
		return audit.Actor{ID: m.ID, IsAdmin: m.Role == auth.RoleAdmin}, true
	}))

	requireAuth := func(w http.ResponseWriter, r *http.Request) (apps.Actor, bool) {
		m, ok := authHandler.RequireAuthenticated(w, r)
		if !ok {
			return apps.Actor{}, false
		}
		return apps.Actor{ID: m.ID, Username: m.Username, IsAdmin: m.Role == auth.RoleAdmin}, true
	}
	requireAdmin := func(w http.ResponseWriter, r *http.Request) (apps.Actor, bool) {
		actor, ok := requireAuth(w, r)
		if !ok {
			return apps.Actor{}, false
		}
		if !actor.IsAdmin {
			http.Error(w, `{"error":"admin role required"}`, http.StatusForbidden)
			return apps.Actor{}, false
		}
		return actor, true
	}
	mux.HandleFunc("GET /api/apps", withSubdomainCORS(cfg, appsMgr.LauncherListHandler(requireAuth)))
	mux.HandleFunc("GET /api/apps/{id}/icon", appsMgr.AppIconHandler(requireAuth))
	mux.HandleFunc("OPTIONS /api/apps", withSubdomainCORS(cfg, func(w http.ResponseWriter, r *http.Request) {
		if w.Header().Get("Access-Control-Allow-Origin") != "" {
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /launcher.js", launcherScriptHandler())
	mux.HandleFunc("GET /api/admin/catalog", appsMgr.AdminCatalogHandler(requireAdmin))
	mux.HandleFunc("POST /api/admin/apps/manifest/preview", appsMgr.AdminManifestPreviewHandler(requireAdmin))
	mux.HandleFunc("GET /api/admin/apps", appsMgr.AdminListHandler(requireAdmin))
	mux.HandleFunc("POST /api/admin/apps", appsMgr.AdminAttachHandler(requireAdmin))
	mux.HandleFunc("DELETE /api/admin/apps/{id}", appsMgr.AdminDetachHandler(requireAdmin))
	mux.HandleFunc("POST /api/admin/apps/{id}/start", appsMgr.AdminStartHandler(requireAdmin))
	mux.HandleFunc("POST /api/admin/apps/{id}/stop", appsMgr.AdminStopHandler(requireAdmin))
	mux.HandleFunc("POST /api/admin/apps/{id}/restart", appsMgr.AdminRestartHandler(requireAdmin))
	mux.HandleFunc("POST /api/admin/apps/{id}/update", appsMgr.AdminUpdateHandler(requireAdmin))
	mux.HandleFunc("POST /api/admin/apps/update-all", appsMgr.AdminUpdateAllHandler(requireAdmin))
	mux.HandleFunc("POST /api/admin/apps/{id}/rollback", appsMgr.AdminRollbackHandler(requireAdmin))
	mux.HandleFunc("PUT /api/admin/apps/{id}/env", appsMgr.AdminUpdateEnvHandler(requireAdmin))
	mux.HandleFunc("PUT /api/admin/apps/{id}/launcher", appsMgr.AdminUpdateLauncherHandler(requireAdmin))
	mux.HandleFunc("PUT /api/admin/apps/{id}/icon", appsMgr.AdminUpdateIconHandler(requireAdmin))
	mux.HandleFunc("DELETE /api/admin/apps/{id}/icon", appsMgr.AdminDeleteIconHandler(requireAdmin))
	mux.HandleFunc("GET /api/admin/apps/{id}/status", appsMgr.AdminStatusHandler(requireAdmin))
	mux.HandleFunc("GET /api/admin/apps/{id}/logs", appsMgr.AdminLogsHandler(requireAdmin))
	mux.HandleFunc("POST /api/admin/apps/reconcile", appsMgr.AdminReconcileHandler(requireAdmin))
	mux.HandleFunc("GET /api/internal/members", appsMgr.InternalMembersHandler())
	mux.HandleFunc("POST /api/internal/audit", appsMgr.InternalAuditHandler())

	mux.Handle("/", spaHandler())

	return launcherInjectionProxy(cfg, appsMgr, requireSameOrigin(cfg.EffectiveOrigins(), mux))
}

func withSubdomainCORS(cfg config.Config, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && isAllowedCORSOrigin(cfg, origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Add("Vary", "Origin")
		}
		next(w, r)
	}
}

func isAllowedCORSOrigin(cfg config.Config, origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" {
		return false
	}
	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return cfg.IsAllowedRedirectHost(u.Hostname())
}

func launcherScriptHandler() http.HandlerFunc {
	distFS, err := fs.Sub(web.DistFS, "dist")
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := fs.ReadFile(distFS, "launcher.js")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(data)
	}
}

func requireSameOrigin(allowedOrigins []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}

		if origin := r.Header.Get("Origin"); origin != "" && len(allowedOrigins) > 0 {
			if !slices.ContainsFunc(allowedOrigins, func(candidate string) bool {
				return strings.EqualFold(origin, candidate)
			}) {
				http.Error(w, `{"error":"origin not allowed"}`, http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func spaHandler() http.Handler {
	distFS, err := fs.Sub(web.DistFS, "dist")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(distFS))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}

		cleanPath := strings.TrimPrefix(r.URL.Path, "/")
		if cleanPath == "" {
			cleanPath = "index.html"
		}

		if f, err := distFS.Open(cleanPath); err == nil {
			_ = f.Close()
			fileServer.ServeHTTP(w, r)
			return
		}

		// SPA fallback to index.html for client-side routes.
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/"
		fileServer.ServeHTTP(w, r2)
	})
}
