package server

import (
	"io/fs"
	"net/http"
	"strings"

	"github.com/garrett-buryska/ollin/internal/auth"
	"github.com/garrett-buryska/ollin/internal/config"
	"github.com/garrett-buryska/ollin/web"
	"github.com/jackc/pgx/v5/pgxpool"
)

// New builds the root HTTP handler for Ollin, wiring API routes and the embedded SPA.
func New(pool *pgxpool.Pool, cfg config.Config) http.Handler {
	mux := http.NewServeMux()
	authHandler := auth.NewHandler(pool, cfg)

	mux.HandleFunc("POST /api/auth/login", authHandler.Login)
	mux.HandleFunc("POST /api/auth/logout", authHandler.Logout)
	mux.HandleFunc("GET /api/auth/me", authHandler.Me)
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
	mux.Handle("/", spaHandler())

	return requireSameOrigin(cfg.Origin, mux)
}

func requireSameOrigin(allowedOrigin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}

		if origin := r.Header.Get("Origin"); origin != "" && allowedOrigin != "" {
			if !strings.EqualFold(origin, allowedOrigin) {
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
