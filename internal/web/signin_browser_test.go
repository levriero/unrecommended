package web_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/levriero/unrecommended/internal/web"
)

const (
	currentPassword = `#current-password`
	newPassword     = `#new-password`
	submitButton    = `.sign-in .primary`
	signOutButton   = `nav form button`
)

func TestBrowserSetupSignOutAndSignIn(t *testing.T) {
	for _, scripts := range []bool{true, false} {
		t.Run(fmt.Sprintf("scripts=%t", scripts), func(t *testing.T) {
			srv := &web.Server{Store: openStore(t)}

			code, err := srv.Store.NewSetupCode(t.Context())
			if err != nil {
				t.Fatal(err)
			}

			b := browserForHandler(t, srv.Handler())
			b.setScriptsDisabled(!scripts)
			b.open("/history")

			if got := b.path(); got != "/setup?next=%2Fhistory" {
				t.Fatalf("before setup, /history leads to %q, want the setup page", got)
			}

			b.screenshot("setup")
			b.typeInto(`#setup-code`, code[:4]+"-"+code[4:])
			b.typeInto(newPassword, ownerPassword)

			if got := visible(b, ".show-password"); got != scripts {
				t.Errorf("Show password is visible: %t, want %t", got, scripts)
			}

			if scripts {
				b.click(".show-password")
				b.screenshot("shown")

				if got := eval[string](b, `document.querySelector("#new-password").type`); got != "text" {
					t.Errorf("after clicking Show password, the field's type is %q, want text", got)
				}
			}

			b.followTo(submitButton, "/history")
			b.followTo(signOutButton, "/sign-in")
			b.screenshot("sign-in")

			b.typeInto(currentPassword, "wrong password")

			if status := b.follow(submitButton); status != http.StatusForbidden || !b.has(".error") {
				t.Fatalf("after a wrong password, status %d, want 403 with an error", status)
			}

			b.screenshot("wrong")
			b.typeInto(currentPassword, ownerPassword)
			b.followTo(submitButton, "/")
		})
	}
}

func TestBrowserSetupErrors(t *testing.T) {
	srv := &web.Server{Store: openStore(t)}

	b := browserForHandler(t, srv.Handler())
	b.open("/setup")
	b.typeInto(`#setup-code`, "WRONGONE")
	b.typeInto(newPassword, "too short")
	b.click(submitButton)

	if !eval[bool](b, `document.querySelector("#new-password").validity.tooShort`) {
		t.Error("the browser doesn't reject a short password")
	}

	b.typeInto(newPassword, " no longer")

	if status := b.follow(submitButton); status != http.StatusForbidden {
		t.Fatalf("with a wrong code, status %d, want 403", status)
	}

	b.screenshot("wrong-code")

	if got := eval[string](b, `document.activeElement.id`); got != "setup-code" {
		t.Errorf("after a wrong code, the focus is on %q, want the code", got)
	}
}

func TestBrowserBackAfterSignOut(t *testing.T) {
	for name, opts := range backCases {
		for _, scripts := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, scripts=%t", name, scripts), func(t *testing.T) {
				if opts == nil && !scripts {
					t.Skip("only a script can replace a page that Chrome kept in memory")
				}

				b := newBrowser(t, newServer(t), opts...)
				b.setScriptsDisabled(!scripts)
				b.open("/channels")
				b.followTo(signOutButton, "/sign-in")
				b.back()

				if eval[bool](b, `!!document.querySelector("nav")`) {
					t.Errorf("after signing out, going back shows %s", eval[string](b, `location.href`))
				}

				if got := eval[string](b, `location.pathname`); got != "/sign-in" {
					t.Errorf("after signing out, going back leads to %s, want /sign-in", got)
				}
			})
		}
	}
}

func (b *browser) back() {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	entries, err := chromedp.Call(ctx, page.GetNavigationHistory, cdp.Empty{})
	if err != nil {
		b.t.Fatal(err)
	}

	previous := page.NavigateToHistoryEntryParams{EntryID: entries.Entries[entries.CurrentIndex-1].ID}
	if _, err := chromedp.Call(ctx, page.NavigateToHistoryEntry, previous); err != nil {
		b.t.Fatal(err)
	}

	time.Sleep(500 * time.Millisecond)
}

func TestBrowserBackToFailedSignIn(t *testing.T) {
	for name, opts := range backCases {
		t.Run(name, func(t *testing.T) {
			srv := newServer(t)

			var posts atomic.Int32

			b := browserForHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					posts.Add(1)
				}

				srv.Handler().ServeHTTP(w, r)
			}), opts...)
			b.open("/sign-in")
			b.typeInto(currentPassword, "wrong password")
			b.follow(submitButton)
			b.typeInto(currentPassword, ownerPassword)
			b.followTo(submitButton, "/")
			b.back()

			if got := eval[string](b, `location.pathname`); got != "/" || posts.Load() != 2 {
				t.Errorf("going back to a failed sign-in leads to %s after %d posts, want / after the original 2", got, posts.Load())
			}
		})
	}
}

func TestBrowserSignInByHostName(t *testing.T) {
	srv := newServer(t)
	srv.AllowedHosts = []string{"unrecommended.lan"}

	app := httptest.NewServer(srv.Handler())
	t.Cleanup(app.Close)

	appURL, err := url.Parse(app.URL)
	if err != nil {
		t.Fatal(err)
	}

	for name, rewrite := range map[string]func(*httputil.ProxyRequest){
		"proxy keeps Host":    func(r *httputil.ProxyRequest) { r.Out.Host = r.In.Host },
		"proxy replaces Host": func(*httputil.ProxyRequest) {},
	} {
		t.Run(name, func(t *testing.T) {
			proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
				r.SetURL(appURL)
				rewrite(r)
			}}

			https := httptest.NewTLSServer(proxy)
			t.Cleanup(https.Close)

			b := browserForHandler(t, proxy,
				chromedp.Flag("ignore-certificate-errors", true),
				chromedp.Flag("host-resolver-rules", "MAP unrecommended.lan 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"),
			)
			byName := func(address string) string {
				return strings.Replace(address, "127.0.0.1", "unrecommended.lan", 1)
			}

			b.url = byName(b.url)
			b.run(chromedp.Navigate(b.url + "/history"))
			b.screenshot("http")

			if b.has("form") || !strings.Contains(b.text("main"), "https://") {
				t.Errorf("over HTTP, the sign-in page says %q, want no form and a hint to use HTTPS", b.text("main"))
			}

			b.url = byName(https.URL)
			b.open("/history")
			b.typeInto(currentPassword, ownerPassword)
			b.followTo(submitButton, "/history")
			b.open("/channels")

			if got := b.path(); got != "/channels" {
				t.Errorf("after signing in over HTTPS, /channels leads to %q", got)
			}
		})
	}
}

func TestBrowserSignInPhoneWidths(t *testing.T) {
	srv := &web.Server{Store: openStore(t)}
	b := browserForHandler(t, srv.Handler())

	check := func(path string) {
		t.Helper()

		for _, width := range []int64{320, 390} {
			b.resize(width, 700, chromedp.EmulateTouch)
			b.open(path)
			b.screenshot(fmt.Sprintf("%d%s", width, strings.ReplaceAll(path, "/", "-")))

			if eval[bool](b, `document.documentElement.scrollWidth > innerWidth`) {
				t.Errorf("%s scrolls sideways at %d pixels wide", path, width)
			}
		}
	}

	check("/setup")
	withOwner(t, srv)
	check("/sign-in")
}
