package web

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/levriero/unrecommended/internal/password"
	"github.com/levriero/unrecommended/internal/store"
)

const (
	minPassword = 15

	attemptBurst    = 10
	attemptInterval = 10 * time.Second

	maxFormBytes = 64 << 10

	maxSessionCookies = 5

	sessionCookie = "unrecommended"
	hostPrefix    = "__Host-"
)

type signInPage struct {
	Next, Code, Error string
	MinPassword       int
}

func (s *Server) renderSignIn(w http.ResponseWriter, r *http.Request, status int, msg string) {
	s.execute(w, r, status, "sign-in.html", view{Title: "Sign in", Content: signInPage{
		Next: localPath(r.FormValue("next")), Error: msg,
	}})
}

func (s *Server) renderSetup(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	s.execute(w, r, status, "setup.html", view{Title: "Choose a password", Content: signInPage{
		Next: localPath(r.FormValue("next")), Code: code, Error: msg, MinPassword: minPassword,
	}})
}

func (s *Server) signInForm(w http.ResponseWriter, r *http.Request) {
	c, err := s.session(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	if c != nil {
		http.Redirect(w, r, localPath(r.FormValue("next")), http.StatusSeeOther)
		return
	}

	if _, ok := s.hashOrGoToSetup(w, r); ok {
		s.renderSignIn(w, r, http.StatusOK, "")
	}
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	hash, ok := s.hashOrGoToSetup(w, r)
	if !ok {
		return
	}

	if !s.attempts.allow() {
		w.Header().Set("Retry-After", "10")
		s.renderSignIn(w, r, http.StatusTooManyRequests, "Too many attempts. Wait 10 seconds, then try again.")

		return
	}

	ok, err := password.Matches(hash, r.PostFormValue("password"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}

	if !ok {
		s.renderSignIn(w, r, http.StatusForbidden, "That password is wrong. Try again.")
		return
	}

	s.startSession(w, r, hash)
}

func (s *Server) hashOrGoToSetup(w http.ResponseWriter, r *http.Request) (string, bool) {
	hash, err := s.Store.PasswordHash(r.Context())
	if errors.Is(err, store.ErrNotFound) {
		redirectWithNext(w, r, "/setup", r.FormValue("next"))
		return "", false
	}

	if err != nil {
		s.serverError(w, r, err)
		return "", false
	}

	return hash, true
}

func (s *Server) needsSetupOrGoToSignIn(w http.ResponseWriter, r *http.Request) bool {
	_, err := s.Store.PasswordHash(r.Context())
	if errors.Is(err, store.ErrNotFound) {
		return true
	}

	if err != nil {
		s.serverError(w, r, err)
		return false
	}

	redirectWithNext(w, r, "/sign-in", r.FormValue("next"))

	return false
}

func (s *Server) setupForm(w http.ResponseWriter, r *http.Request) {
	if s.needsSetupOrGoToSignIn(w, r) {
		s.renderSetup(w, r, http.StatusOK, "", "")
	}
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	if !s.needsSetupOrGoToSignIn(w, r) {
		return
	}

	code, newPassword := r.PostFormValue("code"), r.PostFormValue("password")
	if utf8.RuneCountInString(newPassword) < minPassword {
		s.renderSetup(w, r, http.StatusBadRequest, code, "That password is too short.")
		return
	}

	if !s.attempts.allow() {
		w.Header().Set("Retry-After", "10")
		s.renderSetup(w, r, http.StatusTooManyRequests, code, "Too many attempts. Wait 10 seconds, then try again.")

		return
	}

	err := s.Store.CheckSetupCode(r.Context(), code)

	var hash string
	if err == nil {
		hash = password.Hash(newPassword)
		err = s.Store.SetPassword(r.Context(), code, hash)
	}

	if errors.Is(err, store.ErrSetupCode) {
		if !s.needsSetupOrGoToSignIn(w, r) {
			return
		}

		s.renderSetup(w, r, http.StatusForbidden, "", "That setup code is wrong. Restarting the app or resetting the password replaces the code, so use the latest one.")
		return
	}

	if err != nil {
		s.serverError(w, r, err)
		return
	}

	s.startSession(w, r, hash)
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, passwordHash string) {
	token, err := s.Store.CreateSession(r.Context(), passwordHash)
	if errors.Is(err, store.ErrNotFound) {
		redirectWithNext(w, r, "/sign-in", r.FormValue("next"))
		return
	}

	if err != nil {
		s.serverError(w, r, err)
		return
	}

	s.attempts.reset()

	name := hostPrefix + sessionCookieName(r)
	if strings.HasPrefix(r.Header.Get("Origin"), "http://") {
		name = sessionCookieName(r)
	}

	setSessionCookie(w, name, token, int(store.SessionLifetime/time.Second))
	http.Redirect(w, r, localPath(r.FormValue("next")), http.StatusSeeOther)
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) {
	for _, c := range sessionCookies(r) {
		if err := s.Store.DeleteSession(r.Context(), c.Value); err != nil {
			s.serverError(w, r, err)
			return
		}

		setSessionCookie(w, c.Name, "", -1)
	}

	w.Header().Set("Clear-Site-Data", `"cache"`)
	http.Redirect(w, r, "/sign-in", http.StatusSeeOther)
}

func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := s.session(r)
		if err != nil {
			s.serverError(w, r, err)
			return
		}

		if c == nil {
			page := r.URL.RequestURI()
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				page = r.Referer()
			}

			redirectWithNext(w, r, "/sign-in", page)

			return
		}

		setSessionCookie(w, c.Name, c.Value, int(store.SessionLifetime/time.Second))
		next.ServeHTTP(w, r)
	})
}

// secureOnly keeps forms that take a password off connections that others on the
// network can read. Browsers send Sec-Fetch-Site only over HTTPS and to their
// own computer: https://www.w3.org/TR/fetch-metadata/#fetch-integration
func (s *Server) secureOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-Fetch-Site") == "" {
			s.execute(w, r, http.StatusForbidden, "insecure.html", view{Title: "Sign in over HTTPS"})
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Bad request", http.StatusBadRequest)
			return
		}

		next(w, r)
	}
}

func (s *Server) session(r *http.Request) (*http.Cookie, error) {
	for _, c := range sessionCookies(r) {
		ok, err := s.Store.UseSession(r.Context(), c.Value)
		if err != nil {
			return nil, err
		}

		if ok {
			return c, nil
		}
	}

	return nil, nil
}

func sessionCookies(r *http.Request) []*http.Cookie {
	name := sessionCookieName(r)

	cookies := append(r.CookiesNamed(hostPrefix+name), r.CookiesNamed(name)...)

	return cookies[:min(len(cookies), maxSessionCookies)]
}

// sessionCookieName includes the port because browsers send cookies to every
// port of a host: https://www.rfc-editor.org/rfc/rfc6265#section-8.5
func sessionCookieName(r *http.Request) string {
	if _, port, err := net.SplitHostPort(r.Host); err == nil {
		return sessionCookie + "-" + port
	}

	return sessionCookie
}

func setSessionCookie(w http.ResponseWriter, name, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // Secure is off only for http://localhost, where some browsers would drop the cookie
		Name:     name,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   strings.HasPrefix(name, hostPrefix),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func redirectWithNext(w http.ResponseWriter, r *http.Request, page, next string) {
	if next = localPath(next); next != "/" {
		page += "?" + url.Values{"next": {next}}.Encode()
	}

	http.Redirect(w, r, page, http.StatusSeeOther)
}

func localPath(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return "/"
	}

	return (&url.URL{Path: path.Clean("/" + u.Path), RawQuery: u.RawQuery}).String()
}

type limiter struct {
	mu       sync.Mutex
	refilled time.Time
}

func (l *limiter) allow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()

	refilled := l.refilled
	if refilled.Before(now) {
		refilled = now
	}

	refilled = refilled.Add(attemptInterval)
	if refilled.Sub(now) > attemptBurst*attemptInterval {
		return false
	}

	l.refilled = refilled

	return true
}

func (l *limiter) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.refilled = time.Time{}
}
