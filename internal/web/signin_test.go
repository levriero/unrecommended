package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/web"
)

const (
	localOrigin  = "http://localhost:8080"
	secureOrigin = "https://192.168.1.10"
)

func visit(t *testing.T, srv *web.Server, method, origin, target string, form url.Values, cookies ...*http.Cookie) response {
	t.Helper()

	req := httptest.NewRequestWithContext(t.Context(), method, origin+target, strings.NewReader(form.Encode()))
	req.Header.Set("Sec-Fetch-Site", "same-origin")

	if method == http.MethodPost {
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	for _, c := range cookies {
		req.AddCookie(c)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	return response{rec.Code, rec.Header().Get("Location"), rec.Body.String(), rec.Result().Cookies()}
}

func trySignIn(t *testing.T, srv *web.Server, password string) int {
	t.Helper()

	return visit(t, srv, http.MethodPost, localOrigin, "/sign-in", url.Values{"password": {password}}).status
}

func checkRedirect(t *testing.T, resp response, want string) {
	t.Helper()

	if resp.status != http.StatusSeeOther || resp.location != want {
		t.Errorf("response = %d to %q, want 303 to %q", resp.status, resp.location, want)
	}
}

func TestOwnerPagesNeedASession(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	for _, tt := range []struct{ target, want string }{
		{"/", "/sign-in"},
		{"/history?after=1.a", "/sign-in?next=%2Fhistory%3Fafter%3D1.a"},
		{"/nope", "/sign-in?next=%2Fnope"},
	} {
		checkRedirect(t, visit(t, srv.Server, http.MethodGet, localOrigin, tt.target, nil), tt.want)
	}

	stale := &http.Cookie{Name: "unrecommended-8080", Value: "nope"}
	checkRedirect(t, visit(t, srv.Server, http.MethodPost, localOrigin, "/videos/"+newestVideo+"/seen", nil, stale), "/sign-in")
	checkSeen(t, srv, newestVideo, false)
}

func TestSetup(t *testing.T) {
	srv := &web.Server{Store: openStore(t)}

	code, err := srv.Store.NewSetupCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	checkRedirect(t, visit(t, srv, http.MethodGet, localOrigin, "/sign-in?next=/history", nil), "/setup?next=%2Fhistory")
	checkRedirect(t, visit(t, srv, http.MethodPost, localOrigin, "/sign-in", url.Values{"password": {ownerPassword}}), "/setup")

	setup := func(code, password string) response {
		t.Helper()

		return visit(t, srv, http.MethodPost, localOrigin, "/setup", url.Values{"code": {code}, "password": {password}, "next": {"/history"}})
	}

	for _, tt := range []struct {
		name, code, password string
		want                 int
	}{
		{"wrong code", "WRONGONE", ownerPassword, http.StatusForbidden},
		{"no code", "", ownerPassword, http.StatusForbidden},
		{"14 characters in 56 bytes", code, strings.Repeat("🔋", 14), http.StatusBadRequest},
	} {
		resp := setup(tt.code, tt.password)
		if resp.status != tt.want || len(resp.cookies) != 0 {
			t.Errorf("setup with %s = %d with cookies %v, want %d without cookies", tt.name, resp.status, resp.cookies, tt.want)
		}
	}

	password := strings.Repeat("🔋", 15)
	resp := setup(strings.ToLower(code), password)
	checkRedirect(t, resp, "/history")

	page := visit(t, srv, http.MethodGet, localOrigin, "/history", nil, resp.cookies...)
	if page.status != http.StatusOK {
		t.Errorf("GET /history after setup = %d, want 200", page.status)
	}

	checkRedirect(t, setup(code, "another long password"), "/sign-in?next=%2Fhistory")

	if got := trySignIn(t, srv, password); got != http.StatusSeeOther {
		t.Errorf("signing in with the password from setup = %d, want 303", got)
	}
}

func TestSignInReturnsToPage(t *testing.T) {
	srv := newServer(t)

	for _, tt := range []struct{ next, want string }{
		{"", "/"},
		{"/history?after=1.a", "/history?after=1.a"},
		{"https://evil.example/history", "/history"},
		{"//evil.example", "/"},
		{"///evil.example", "/evil.example"},
		{`/\evil.example`, "/%5Cevil.example"},
		{"/%2Fevil.example", "/evil.example"},
		{"javascript:alert(1)", "/"},
		{"/\n/evil.example", "/"},
	} {
		form := url.Values{"password": {ownerPassword}, "next": {tt.next}}
		checkRedirect(t, visit(t, srv.Server, http.MethodPost, localOrigin, "/sign-in", form), tt.want)
	}
}

func TestSessionCookie(t *testing.T) {
	srv := newServer(t)

	for _, tt := range []struct {
		origin, name string
		secure       bool
	}{
		{localOrigin, "unrecommended-8080", false},
		{secureOrigin, "__Host-unrecommended", true},
	} {
		resp := visit(t, srv.Server, http.MethodPost, tt.origin, "/sign-in", url.Values{"password": {ownerPassword}})
		checkRedirect(t, resp, "/")

		signedIn := resp.cookies
		page := visit(t, srv.Server, http.MethodGet, tt.origin, "/history", nil, signedIn...)

		for when, cookies := range map[string][]*http.Cookie{"signing in": signedIn, "opening a page": page.cookies} {
			if len(cookies) != 1 {
				t.Fatalf("%s at %s sets cookies %v, want one", when, tt.origin, cookies)
			}

			c := cookies[0]
			if c.Name != tt.name || c.Secure != tt.secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" || c.MaxAge != 90*24*60*60 {
				t.Errorf("%s at %s sets cookie %v, want %s for 90 days, secure %t", when, tt.origin, c, tt.name, tt.secure)
			}
		}
	}
}

func TestSignInNeedsSecureConnection(t *testing.T) {
	srv := newServer(t)

	for _, path := range []string{"/sign-in", "/setup"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			req := httptest.NewRequestWithContext(t.Context(), method, "http://localhost:8080"+path, strings.NewReader("password="+url.QueryEscape(ownerPassword)))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "<form") || len(rec.Result().Cookies()) != 0 {
				t.Errorf("%s %s without Sec-Fetch-Site = %d, want 403 without a form or cookie\n%s", method, path, rec.Code, rec.Body)
			}
		}
	}
}

func TestSignOut(t *testing.T) {
	srv := newServer(t)
	cookie := &http.Cookie{Name: "unrecommended-8080", Value: srv.token}

	resp := visit(t, srv.Server, http.MethodPost, localOrigin, "/sign-out", nil, cookie)
	checkRedirect(t, resp, "/sign-in")

	if c := resp.cookies; len(c) != 1 || c[0].Name != cookie.Name || c[0].MaxAge >= 0 {
		t.Errorf("signing out sets cookies %v, want %s removed", c, cookie.Name)
	}

	checkRedirect(t, visit(t, srv.Server, http.MethodGet, localOrigin, "/", nil, cookie), "/sign-in")
}

func TestSignInLimitsGuesses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := withOwner(t, &web.Server{Store: openStore(t)})

		check := func(when, password string, want int) {
			t.Helper()

			if got := trySignIn(t, srv.Server, password); got != want {
				t.Errorf("%s, signing in = %d, want %d", when, got, want)
			}
		}

		for i := range 10 {
			check(fmt.Sprintf("on guess %d", i+1), "wrong", http.StatusForbidden)
		}

		check("after 10 guesses", ownerPassword, http.StatusTooManyRequests)

		page := visit(t, srv.Server, http.MethodGet, localOrigin, "/", nil, &http.Cookie{Name: "unrecommended-8080", Value: srv.token})

		if page.status != http.StatusOK {
			t.Errorf("after 10 guesses, a signed-in device gets %d, want 200", page.status)
		}

		time.Sleep(10 * time.Second)
		check("10 seconds later", "wrong", http.StatusForbidden)
		check("straight after", "wrong", http.StatusTooManyRequests)
		time.Sleep(10 * time.Second)
		check("20 seconds later", ownerPassword, http.StatusSeeOther)
		check("after the right password", "wrong", http.StatusForbidden)
	})
}

func TestSetupLimitsGuesses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &web.Server{Store: openStore(t)}

		code, err := srv.Store.NewSetupCode(t.Context())
		if err != nil {
			t.Fatal(err)
		}

		for range 10 {
			visit(t, srv, http.MethodPost, localOrigin, "/setup", url.Values{"code": {"WRONGONE"}, "password": {ownerPassword}})
		}

		resp := visit(t, srv, http.MethodPost, localOrigin, "/setup", url.Values{"code": {code}, "password": {ownerPassword}})

		if resp.status != http.StatusTooManyRequests {
			t.Errorf("after 10 wrong codes, setup = %d, want 429", resp.status)
		}
	})
}

func TestPasswordResetWhileRunning(t *testing.T) {
	srv := newServer(t)

	code, err := srv.Store.ResetPassword(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	checkRedirect(t, visit(t, srv.Server, http.MethodGet, localOrigin, "/", nil, &http.Cookie{Name: "unrecommended-8080", Value: srv.token}), "/sign-in")
	checkRedirect(t, visit(t, srv.Server, http.MethodGet, localOrigin, "/sign-in", nil), "/setup")
	checkRedirect(t, visit(t, srv.Server, http.MethodPost, localOrigin, "/setup", url.Values{"code": {code}, "password": {"a brand new password"}}), "/")

	if got := trySignIn(t, srv.Server, ownerPassword); got != http.StatusForbidden {
		t.Errorf("signing in with the old password = %d, want 403", got)
	}
}

func TestSetupSubmittedTwice(t *testing.T) {
	srv := &web.Server{Store: openStore(t)}

	code, err := srv.Store.NewSetupCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	responses := make([]response, 2)

	var wg sync.WaitGroup
	for i := range responses {
		wg.Go(func() {
			responses[i] = visit(t, srv, http.MethodPost, localOrigin, "/setup", url.Values{"code": {code}, "password": {ownerPassword}})
		})
	}

	wg.Wait()

	for _, resp := range responses {
		if resp.status != http.StatusSeeOther {
			t.Errorf("setup submitted twice = %d, want 303 for both", resp.status)
		}
	}
}

func TestSignInRejectsLargeForms(t *testing.T) {
	srv := newServer(t)

	form := url.Values{"password": {ownerPassword}, "next": {"/" + strings.Repeat("a", 1<<20)}}
	if resp := visit(t, srv.Server, http.MethodPost, localOrigin, "/sign-in", form); resp.status != http.StatusBadRequest || len(resp.body) > 1000 {
		t.Errorf("signing in with a 1 MiB form = %d with a %d-byte body, want a short 400", resp.status, len(resp.body))
	}
}

func TestSignOutLimitsCookies(t *testing.T) {
	srv := newServer(t)

	cookies := slices.Repeat([]*http.Cookie{{Name: "unrecommended-8080", Value: "nope"}}, 1000)
	if resp := visit(t, srv.Server, http.MethodPost, localOrigin, "/sign-out", nil, cookies...); len(resp.cookies) > 10 {
		t.Errorf("signing out with 1000 cookies sets %d, want at most 10", len(resp.cookies))
	}
}
