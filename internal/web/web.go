// Package web serves the video lists, player and channel settings to the owner,
// who signs in with a password. Pages work without JavaScript. Only browsers
// running JavaScript mark videos seen automatically when the watch page opens.
package web

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/levriero/unrecommended/internal/channels"
	"github.com/levriero/unrecommended/internal/store"
)

// A Server handles the app's HTTP requests. Store and Channels must be set
// before Handler is called.
type Server struct {
	Store    *store.Store
	Channels *channels.Manager

	// Logger defaults to [slog.Default]. Cancelled requests are not logged.
	Logger *slog.Logger

	// AllowedHosts lists additional host names without ports. IP
	// addresses, localhost and names ending in .localhost are always
	// allowed.
	AllowedHosts []string

	attempts limiter
}

// Handler rejects unknown hosts with HTTP 400 and blocks state changes that
// browsers flag as cross-origin. Only the owner's pages need a session. GET
// /healthz returns HTTP 200 if the store can be read.
//
// The owner can sign in only if the browser sends Sec-Fetch-Site, which it does
// over HTTPS and to its own computer. A reverse proxy must pass that header on.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /static/", serveStatic)
	mux.Handle("/", s.pageRoutes())

	return s.checkHost(http.NewCrossOriginProtection().Handler(mux))
}

func (s *Server) pageRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /setup", s.secureOnly(s.setupForm))
	mux.HandleFunc("POST /setup", s.secureOnly(s.setup))
	mux.HandleFunc("GET /sign-in", s.secureOnly(s.signInForm))
	mux.HandleFunc("POST /sign-in", s.secureOnly(s.signIn))
	mux.HandleFunc("POST /sign-out", s.signOut)
	mux.Handle("/", s.requireSession(s.ownerRoutes()))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) ownerRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.unseen(store.Subscribed, "Subscribed"))
	mux.HandleFunc("GET /followed", s.unseen(store.Followed, "Followed"))
	mux.HandleFunc("GET /history", s.history)
	mux.HandleFunc("GET /watch/{id}", s.watch)
	mux.HandleFunc("POST /videos/{id}/seen", s.markSeen)
	mux.HandleFunc("POST /videos/{id}/unseen", s.markUnseen)
	mux.HandleFunc("GET /channels", s.channels)
	mux.HandleFunc("POST /channels", s.addChannel)
	mux.HandleFunc("GET /channels/{id}", s.channel)
	mux.HandleFunc("POST /channels/{id}/tier", s.setTier)
	mux.HandleFunc("POST /channels/{id}/remove", s.removeChannel)
	mux.HandleFunc("POST /channels/{id}/restore", s.restoreChannel)

	return mux
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if _, err := s.Store.UnseenCounts(r.Context()); err != nil {
		s.serverError(w, r, err)
	}
}

func (s *Server) checkHost(next http.Handler) http.Handler {
	allowed := make(map[string]bool, len(s.AllowedHosts))
	for _, h := range s.AllowedHosts {
		allowed[strings.ToLower(h)] = true
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(r.Host); err == nil {
			host = h
		}

		host = strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
		if !allowed[host] && !safeHost(host) {
			http.Error(w, "Unknown host. Add it to UNRECOMMENDED_ALLOWED_HOSTS to use the app through it.", http.StatusBadRequest)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func safeHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}

	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

func (s *Server) update(w http.ResponseWriter, r *http.Request, fn func(context.Context, string) error, location string) {
	if err := fn(r.Context(), r.PathValue("id")); err != nil {
		s.storeError(w, r, err)
		return
	}

	http.Redirect(w, r, location, http.StatusSeeOther)
}

func (s *Server) logger() *slog.Logger {
	return cmp.Or(s.Logger, slog.Default())
}

func (s *Server) storeError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}

	s.serverError(w, r, err)
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() == nil {
		s.logger().Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}

	http.Error(w, "Internal server error", http.StatusInternalServerError)
}
