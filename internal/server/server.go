package server

import (
	"io/fs"
	"net/http"
	"slices"
	"strings"

	"github.com/garrett-buryska/ollin/internal/audit"
	"github.com/garrett-buryska/ollin/internal/auth"
	"github.com/garrett-buryska/ollin/internal/calendar"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/internal/notes"
	"github.com/garrett-buryska/ollin/web"
	"github.com/jackc/pgx/v5/pgxpool"
)

// New builds the root HTTP handler for Ollin, wiring API routes and the embedded SPA.
func New(pool *pgxpool.Pool, cfg config.Config) http.Handler {
	mux := http.NewServeMux()
	authHandler := auth.NewHandler(pool, cfg)
	notesHandler := notes.NewHandler(pool, authHandler)
	calendarHandler := calendar.NewHandler(pool, authHandler)
	auditStore := audit.NewStore(pool)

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
	mux.HandleFunc("GET /api/notes", notesHandler.List)
	mux.HandleFunc("POST /api/notes", notesHandler.Create)
	mux.HandleFunc("GET /api/notes/{id}", notesHandler.Get)
	mux.HandleFunc("PUT /api/notes/{id}", notesHandler.Update)
	mux.HandleFunc("PATCH /api/notes/{id}/visibility", notesHandler.ChangeVisibility)
	mux.HandleFunc("DELETE /api/notes/{id}", notesHandler.Delete)
	mux.HandleFunc("GET /api/events", calendarHandler.List)
	mux.HandleFunc("POST /api/events", calendarHandler.Create)
	mux.HandleFunc("GET /api/events/{id}", calendarHandler.Get)
	mux.HandleFunc("PUT /api/events/{id}", calendarHandler.Update)
	mux.HandleFunc("DELETE /api/events/{id}", calendarHandler.Delete)
	mux.HandleFunc("GET /api/audit", auditStore.ListHandler(func(w http.ResponseWriter, r *http.Request) (audit.Actor, bool) {
		m, ok := authHandler.RequireAuthenticated(w, r)
		if !ok {
			return audit.Actor{}, false
		}
		return audit.Actor{ID: m.ID, IsAdmin: m.Role == auth.RoleAdmin}, true
	}))
	mux.Handle("/", spaHandler())

	return requireSameOrigin(cfg.EffectiveOrigins(), mux)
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
