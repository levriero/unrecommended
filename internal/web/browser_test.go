package web_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

type browser struct {
	t   *testing.T
	ctx context.Context
	url string
}

func newBrowser(t *testing.T, srv *testServer, extra ...chromedp.ExecAllocatorOption) *browser {
	t.Helper()

	b := browserForHandler(t, srv.Handler(), extra...)
	b.signIn(srv)

	return b
}

func (b *browser) signIn(srv *testServer) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, b.url, nil)
	srv.signIn(req)

	for _, c := range req.Cookies() {
		if _, err := chromedp.Call(ctx, network.SetCookie, network.SetCookieParams{Name: c.Name, Value: c.Value, URL: b.url}); err != nil {
			b.t.Fatal(err)
		}
	}
}

func browserForHandler(t *testing.T, handler http.Handler, extra ...chromedp.ExecAllocatorOption) *browser {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping browser test in short mode")
	}

	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		// Chrome's host-resolver-rules apply to IP addresses as well as names.
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"),
		chromedp.Flag("no-proxy-server", true),
	)
	opts = append(opts, extra...)

	if path := os.Getenv("CHROME_BIN"); path != "" {
		opts = append(opts, chromedp.ExecPath(path))
	}

	allocCtx, cancel := chromedp.NewExecAllocator(t.Context(), opts...)
	t.Cleanup(cancel)
	ctx, cancel := chromedp.NewContext(allocCtx)
	t.Cleanup(cancel)
	// chromedp ties Chrome's process to the context of the first Run, so start
	// Chrome here with ctx rather than in a step that has a timeout.
	if err := chromedp.Do(ctx); err != nil {
		if errors.Is(err, exec.ErrNotFound) && os.Getenv("REQUIRE_CHROME") == "" {
			t.Skip("skipping browser test: Chrome isn't installed")
		}

		t.Fatalf("starting Chrome: %v", err)
	}

	b := &browser{t, ctx, ts.URL}
	b.resize(1280, 720)

	return b
}

func (b *browser) resize(width, height int64, opts ...chromedp.EmulateViewportOption) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if err := chromedp.Do(ctx, chromedp.EmulateViewport(width, height, opts...)); err != nil {
		b.t.Fatalf("resizing the viewport to %dx%d: %v", width, height, err)
	}
}

func eval[T any](b *browser, js string) T {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	v, err := chromedp.Run(ctx, chromedp.Evaluate[T](js))
	if err != nil {
		b.t.Fatalf("evaluating %s: %v", js, err)
	}

	return v
}

func (b *browser) timeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(b.ctx, 10*time.Second)
}

func (b *browser) open(path string) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	resp, err := chromedp.Run(ctx, chromedp.NavigateResponse(b.url+path))
	if err != nil {
		b.t.Fatalf("opening %s: %v", path, err)
	}

	if resp.Status != http.StatusOK {
		b.t.Fatalf("opening %s: status %d, want 200", path, resp.Status)
	}
}

func (b *browser) click(sel string) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if err := chromedp.Do(ctx, chromedp.Click(chromedp.CSS(sel))); err != nil {
		b.t.Fatalf("clicking %s: %v", sel, err)
	}
}

func (b *browser) follow(sel string) int64 {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	resp, err := chromedp.RunResponse(ctx, chromedp.Click(chromedp.CSS(sel)))
	if err != nil {
		b.t.Fatalf("clicking %s: %v", sel, err)
	}

	return resp.Status
}

func (b *browser) followTo(sel, path string) {
	b.t.Helper()

	if status := b.follow(sel); status != http.StatusOK || b.path() != path {
		b.t.Fatalf("after clicking %s, page is %q with status %d, want %s with 200", sel, b.path(), status, path)
	}
}

func (b *browser) typeInto(sel, text string) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if err := chromedp.Do(ctx, chromedp.SendKeys(chromedp.CSS(sel), text)); err != nil {
		b.t.Fatalf("typing into %s: %v", sel, err)
	}
}

func (b *browser) path() string {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	loc, err := chromedp.Run(ctx, chromedp.Location())
	if err != nil {
		b.t.Fatal(err)
	}

	return strings.TrimPrefix(loc, b.url)
}

func (b *browser) has(sel string) bool {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	nodes, err := chromedp.Run(ctx, chromedp.Nodes(chromedp.CSS(sel), chromedp.AtLeast(0)))
	if err != nil {
		b.t.Fatalf("looking for %s: %v", sel, err)
	}

	return len(nodes) > 0
}

func (b *browser) text(sel string) string {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	s, err := chromedp.Run(ctx, chromedp.Text(chromedp.CSS(sel)))
	if err != nil {
		b.t.Fatalf("reading the text of %s: %v", sel, err)
	}

	return s
}

func (b *browser) value(sel string) string {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	v, err := chromedp.Run(ctx, chromedp.Value(chromedp.CSS(sel)))
	if err != nil {
		b.t.Fatalf("reading the value of %s: %v", sel, err)
	}

	return v
}

// go test keeps t.ArtifactDir() only when run with -artifacts.
func (b *browser) screenshot(name string) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	png, err := chromedp.Run(ctx, chromedp.FullScreenshot(100))
	if err != nil {
		b.t.Fatalf("screenshot %s: %v", name, err)
	}

	if err := os.WriteFile(filepath.Join(b.t.ArtifactDir(), name+".png"), png, 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func videoLink(id string) string {
	return `a.open[href="/watch/` + id + `"]`
}

func seenButton(id string) string {
	return `button[formaction="/videos/` + id + `/seen"]`
}

func unseenButton(id string) string {
	return `button[formaction="/videos/` + id + `/unseen"]`
}

func checkCardAction(t *testing.T, b *browser, id, sel, want string) {
	t.Helper()

	if !visible(b, sel+" svg") {
		t.Errorf("action on %s shows no icon", id)
	}

	if got := eval[string](b, fmt.Sprintf(`document.querySelector(%q).title`, sel)); got != want {
		t.Errorf("action on %s is described as %q, want %q", id, got, want)
	}
}

func visible(b *browser, sel string) bool {
	b.t.Helper()
	return eval[bool](b, fmt.Sprintf(`document.querySelector(%q).checkVisibility()`, sel))
}

func (b *browser) run(actions ...chromedp.Action[chromedp.Void]) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if err := chromedp.Do(ctx, actions...); err != nil {
		b.t.Fatal(err)
	}
}

func (b *browser) setScriptsDisabled(disabled bool) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if _, err := chromedp.Call(ctx, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: disabled}); err != nil {
		b.t.Fatal(err)
	}
}

func checkSeen(t *testing.T, srv *testServer, id string, want bool) {
	t.Helper()

	v, err := srv.Store.Video(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}

	if v.Seen() != want {
		t.Errorf("Video(%s).Seen() = %t, want %t", id, v.Seen(), want)
	}
}

func TestBrowserMarkSeenWithoutJavaScript(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	b.setScriptsDisabled(true)

	for _, path := range []string{"/channels/" + channelID, "/watch/" + newestVideo} {
		b.open(path)
		b.followTo(seenButton(newestVideo), path)
		checkSeen(t, srv, newestVideo, true)
		b.followTo(unseenButton(newestVideo), path)
		checkSeen(t, srv, newestVideo, false)
	}

	b.open("/watch/" + newVideos[1])
	b.followTo(seenButton(newestVideo), "/watch/"+newVideos[1])
	checkSeen(t, srv, newestVideo, true)
	checkSeen(t, srv, newVideos[1], false)
	b.followTo(unseenButton(newestVideo), "/watch/"+newVideos[1])

	b.open("/")
	b.followTo(seenButton(newestVideo), "/")

	if b.has(videoLink(newestVideo)) {
		t.Errorf("home page still shows %s after Mark seen", newestVideo)
	}

	b.followTo(`nav a[href="/history"]`, "/history")
	b.screenshot("history")
	checkCardAction(t, b, newestVideo, unseenButton(newestVideo), "Mark unseen")
	b.followTo(unseenButton(newestVideo), "/history")

	if text := b.text("body"); !strings.Contains(text, "Nothing seen yet.") {
		t.Errorf("empty History page doesn't say it is empty:\n%s", text)
	}
}

func TestBrowserMarkSeenInPlace(t *testing.T) {
	srv := newServer(t)
	addUnseenChannel(t, srv)
	b := newBrowser(t, srv)
	b.resize(390, 700)
	b.open("/")

	before := eval[float64](b, fmt.Sprintf(`(() => {
		document.body.dataset.testPage = "original";
		document.querySelector(%q).scrollIntoView({block: "center"});
		return scrollY;
	})()`, seenButton(backlogVideo)))
	if before < 700 {
		t.Fatalf("test did not scroll far down the page: %v", before)
	}

	for _, tt := range []struct {
		click, next string
		seen        bool
		unseen      string
	}{
		{seenButton(backlogVideo), unseenButton(backlogVideo), true, "14"},
		{unseenButton(backlogVideo), seenButton(backlogVideo), false, "15"},
	} {
		b.typeInto(tt.click, "\r")
		b.run(chromedp.WaitVisible(chromedp.CSS(tt.next)))
		b.screenshot(fmt.Sprintf("seen-%t", tt.seen))
		checkSeen(t, srv, backlogVideo, tt.seen)

		if !eval[bool](b, fmt.Sprintf(`document.activeElement.matches(%q) && document.body.dataset.testPage === "original"`, tt.next)) {
			t.Errorf("after clicking %s, the page was reloaded or the focus isn't on %s", tt.click, tt.next)
		}

		if got := b.text(`nav a[href="/"] small`); got != tt.unseen {
			t.Errorf("after clicking %s, the menu shows %s unseen videos, want %s", tt.click, got, tt.unseen)
		}

		if pos := eval[float64](b, "scrollY"); pos != before {
			t.Errorf("clicking %s moved the page from %v to %v", tt.click, before, pos)
		}
	}
}

func TestBrowserPages(t *testing.T) {
	srv := newServer(t)
	ids := addVideos(t, srv, store.Followed, 30)
	b := newBrowser(t, srv)

	b.open("/followed")
	b.click(seenButton(ids[23]))
	b.run(chromedp.WaitVisible(chromedp.CSS(unseenButton(ids[23]))))

	if status := b.follow(`.pages a[href^="?after="]`); status != http.StatusOK {
		t.Fatalf("Next page: status %d, want 200", status)
	}

	b.screenshot("last")

	if !b.has(videoLink(ids[24])) || b.has(videoLink(ids[22])) {
		t.Error("after marking the last video on page 1 seen, page 2 doesn't start with the video after it")
	}

	b.click(`.pages a[href="?"]`)
	b.run(chromedp.WaitVisible(chromedp.CSS(videoLink(ids[0]))))
	b.screenshot("first")
}

// Chrome loads a page again when going back if it hasn't kept it in memory.
var backCases = map[string][]chromedp.ExecAllocatorOption{
	"kept in memory": nil,
	"loaded again":   {chromedp.Flag("disable-features", "BackForwardCache")},
}

func TestBrowserBackToAddChannel(t *testing.T) {
	for name, opts := range backCases {
		t.Run(name, func(t *testing.T) {
			srv := newServer(t)
			ids := addVideos(t, srv, store.Followed, 3)
			b := newBrowser(t, srv, opts...)

			const address = "https://www.youtube.com/@nobody"

			b.open("/channels")
			b.click(addButton)
			b.typeInto(`input[name="url"]`, address)
			b.run(chromedp.KeyEvent(kb.Escape))
			b.followTo(`nav a[href="/followed"]`, "/followed")
			b.click(seenButton(ids[0]))
			b.run(chromedp.WaitVisible(chromedp.CSS(unseenButton(ids[0]))))
			// chromedp waits for a load event and new nodes, and Chrome sends neither for
			// a page it kept in memory.
			eval[bool](b, `setTimeout(() => history.back()); true`)
			time.Sleep(500 * time.Millisecond)

			got := eval[[]string](b, fmt.Sprintf(`[
				document.querySelector("nav a[href='/followed'] small").textContent,
				document.querySelector(%q).textContent.match(/\d+ unseen/)?.[0],
				document.querySelector("[name=url]").value,
			]`, tile(channelID)))
			if want := []string{"2", "2 unseen", address}; !slices.Equal(got, want) {
				t.Errorf("after going back, the unseen followed count, the channel's tile and the form hold %q, want %q", got, want)
			}
		})
	}
}

func TestBrowserBackToChannelsKeepsFocus(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.typeInto(tile(channelID), "\r")
	b.run(chromedp.WaitVisible(chromedp.CSS(tierButton(channelID))))
	eval[bool](b, `setTimeout(() => history.back()); true`)
	time.Sleep(500 * time.Millisecond)

	if !eval[bool](b, fmt.Sprintf(`document.activeElement.matches(%q)`, tile(channelID))) {
		t.Error("after going back to Channels, the focus isn't on the channel that was opened")
	}
}

func TestBrowserMarkSeenFailure(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	b.open("/")

	if err := srv.Store.Close(); err != nil {
		t.Fatal(err)
	}

	alert := `[role="alert"]`
	b.click(seenButton(newestVideo))
	b.run(chromedp.WaitVisible(chromedp.CSS(alert)))
	b.screenshot("error")

	if got := b.text(alert); !strings.Contains(got, "Try again") {
		t.Errorf("failure message = %q, want a way to recover", got)
	}

	if !inView(b, fmt.Sprintf(`document.querySelector(%q)`, alert)) {
		t.Error("failure message isn't in view")
	}

	if !visible(b, seenButton(newestVideo)) {
		t.Error("after a failure, the Mark seen button isn't visible")
	}
}

func TestBrowserMarkSeenAfterSessionEnds(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	b.open("/")

	if err := srv.Store.DeleteSession(t.Context(), srv.token); err != nil {
		t.Fatal(err)
	}

	b.click(seenButton(newestVideo))
	b.run(chromedp.WaitVisible(chromedp.CSS(`[role="alert"]`)))

	if got := b.text(`[role="alert"]`); !strings.Contains(got, "sign in") {
		t.Errorf("after the session ended, the message is %q, want a hint to sign in", got)
	}

	if !visible(b, seenButton(newestVideo)) {
		t.Error("after a change that wasn't saved, the Mark seen button isn't visible")
	}
}

func TestBrowserOpenVideo(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	b.open("/")
	b.followTo(videoLink(newestVideo), "/watch/"+newestVideo)
	b.run(chromedp.WaitVisible(chromedp.CSS(unseenButton(newestVideo))))
	b.screenshot("watch")
	checkSeen(t, srv, newestVideo, true)

	embed := `iframe[src="https://www.youtube-nocookie.com/embed/` + newestVideo + `"]`
	if !b.has(embed) {
		t.Errorf("Watch page has no %s", embed)
	}

	youtube := `.meta a[href="https://www.youtube.com/watch?v=` + newestVideo + `"]`
	if !b.has(youtube) {
		t.Errorf("Watch page has no %s", youtube)
	} else if got, want := b.text(youtube), "Open on YouTube ↗"; got != want {
		t.Errorf("Watch page's YouTube link says %q, want %q", got, want)
	}

	if !eval[bool](b, `document.querySelector("iframe").getBoundingClientRect().bottom <= innerHeight`) {
		t.Errorf("Watch page player doesn't fit in a 1280x720 viewport")
	}

	b.run(chromedp.NavigateBack())
	b.run(chromedp.WaitVisible(chromedp.CSS(videoLink(newVideos[1]))))
	b.run(chromedp.WaitNotPresent(chromedp.CSS(videoLink(newestVideo))))
}

func TestBrowserWatchLatestVideos(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	b.open("/watch/" + newestVideo)
	b.run(chromedp.WaitVisible(chromedp.CSS(unseenButton(newestVideo))))
	b.click(seenButton(newVideos[1]))
	b.run(chromedp.WaitVisible(chromedp.CSS(unseenButton(newVideos[1]))))
	checkSeen(t, srv, newVideos[1], true)
	checkSeen(t, srv, newestVideo, true)

	for _, tt := range []struct {
		width          int64
		where, inPlace string
	}{
		{1280, "beside", "list.left >= player.right && list.top < player.bottom"},
		{390, "below", "list.top >= player.bottom"},
	} {
		b.resize(tt.width, 844)
		b.screenshot(fmt.Sprint(tt.width))

		if !eval[bool](b, fmt.Sprintf(`(() => {
			const [player, list] = ["iframe", "aside"].map(sel => document.querySelector(sel).getBoundingClientRect());
			return %s;
		})()`, tt.inPlace)) {
			t.Errorf("at %d pixels wide, the latest videos aren't %s the player", tt.width, tt.where)
		}
	}

	b.followTo(`.meta a[href="/channels/`+channelID+`"]`, "/channels/"+channelID)
}

func TestBrowserReloadKeepsVideoUnseen(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	b.open("/watch/" + newestVideo)
	b.click(unseenButton(newestVideo))
	b.run(chromedp.WaitVisible(chromedp.CSS(seenButton(newestVideo))))
	b.run(chromedp.Reload())
	time.Sleep(200 * time.Millisecond)
	checkSeen(t, srv, newestVideo, false)
}

func TestBrowserMarkUnseenWhileLoading(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	clickOnceParsed := fmt.Sprintf(`new MutationObserver((_, observer) => {
		const button = document.querySelector(%q);
		if (!button) return;
		observer.disconnect();
		button.click();
	}).observe(document, {childList: true, subtree: true})`, unseenButton(newestVideo))

	ctx, cancel := b.timeout()
	defer cancel()

	if _, err := chromedp.Call(ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: clickOnceParsed}); err != nil {
		t.Fatal(err)
	}

	b.open("/watch/" + newestVideo)
	time.Sleep(200 * time.Millisecond)
	checkSeen(t, srv, newestVideo, false)
}

const addButton = `button[popovertarget="add"]`

func tile(id string) string {
	return `.tiles a[href="/channels/` + id + `"]`
}

func optionsButton(id string) string {
	return `button[popovertarget="options-` + id + `"]`
}

func tierButton(id string) string {
	return `button[formaction="/channels/` + id + `/tier"]`
}

func removeButton(id string) string {
	return `button[formaction="/channels/` + id + `/remove"]`
}

func TestBrowserAddChannel(t *testing.T) {
	for _, scripts := range []bool{true, false} {
		t.Run(fmt.Sprintf("scripts=%t", scripts), func(t *testing.T) {
			srv := newServer(t)
			b := newBrowser(t, srv)
			b.setScriptsDisabled(!scripts)

			b.open("/channels")
			b.click(addButton)
			b.screenshot("form")

			if !eval[bool](b, `document.activeElement.name === "url"`) {
				t.Error("Add channel doesn't move the focus to the URL field")
			}

			b.typeInto(`input[name="url"]`, "https://www.youtube.com/@nobody")

			if status := b.follow(`.add button`); status != http.StatusBadRequest {
				t.Errorf("adding an unknown handle: status %d, want 400", status)
			}

			b.screenshot("error")

			if got := b.text(`.add [role="alert"]`); !strings.Contains(got, "isn't a YouTube channel") {
				t.Errorf("after adding an unknown handle, the form says %q, want an explanation", got)
			}

			if got := b.value(`input[name="url"]`); got != "https://www.youtube.com/@nobody" {
				t.Errorf("after the error, URL field holds %q, want the rejected URL", got)
			}

			b.open("/channels")
			b.click(addButton)
			b.typeInto(`input[name="url"]`, channelURL)
			b.click(`input[name="tier"][value="followed"]`)
			b.followTo(`.add button`, changed("/channels", "added"))
			b.screenshot("added")
			checkTier(t, srv, channelID, store.Followed)

			if got, want := b.text(`[role="status"]`), "Added "+channelName+" to Followed."; got != want {
				t.Errorf("status message = %q, want %q", got, want)
			}

			b.followTo(`[role="status"] a`, "/channels/"+channelID)

			b.open("/channels?change=added&channel=UCnotadded")

			if b.has(`[role="status"]`) {
				t.Errorf("Channels page with an unknown added channel shows a status message: %q", b.text(`[role="status"]`))
			}
		})
	}
}

func TestBrowserAddChannelShowsNewestVideos(t *testing.T) {
	srv := newServer(t)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.click(addButton)
	b.typeInto(`input[name="url"]`, channelURL)
	b.followTo(`.add button`, changed("/channels", "added"))
	b.open("/")
	b.screenshot("home")

	got := eval[[]string](b, `[...document.querySelectorAll("a.open")].map(a => a.pathname.split("/").at(-1))`)
	if !slices.Equal(got, newVideos) {
		t.Errorf("after adding a subscribed channel, home page shows videos %q, want the feed's 3 newest %q", got, newVideos)
	}
}

func checkTier(t *testing.T, srv *testServer, id string, want store.Tier) {
	t.Helper()

	if got := channelTier(t, srv, id); got != want {
		t.Errorf("channel %s is %s, want %s", id, got, want)
	}
}

func inView(b *browser, el string) bool {
	b.t.Helper()
	return eval[bool](b, fmt.Sprintf(`(r => r.top >= 0 && r.left >= 0 && r.bottom <= innerHeight && r.right <= innerWidth)(%s.getBoundingClientRect())`, el))
}

const undoButton = `[role="status"] button`

func TestBrowserMoveAndRemoveChannelInPlace(t *testing.T) {
	srv := newServer(t)
	addVideos(t, srv, store.Subscribed, 2)

	for i := range 60 {
		name := fmt.Sprintf("Channel %02d", i)
		if i >= 30 {
			name = "Other " + name
		}

		f := &youtube.Feed{ChannelID: fmt.Sprintf("UCfiller%014d", i), ChannelName: name}
		if _, err := srv.Store.AddChannel(t.Context(), f, store.Subscribed, 0); err != nil {
			t.Fatal(err)
		}
	}

	b := newBrowser(t, srv)
	b.open("/channels")

	before := eval[float64](b, fmt.Sprintf(`(() => {
		document.body.dataset.testPage = "original";
		document.querySelector(%q).scrollIntoView({block: "center"});
		return scrollY;
	})()`, tile(channelID)))
	if before < 200 {
		t.Fatalf("test did not scroll far down the page: %v", before)
	}

	for _, tt := range []struct {
		name, menu, button, message string
		subscribed, followed        string
	}{
		{"move", optionsButton(channelID), tierButton(channelID), "Moved " + channelName + " to Followed. Undo", "0", "2"},
		{"undo-move", "", undoButton, "Moved " + channelName + " to Subscribed. Undo", "2", "0"},
		{"remove", optionsButton(channelID), removeButton(channelID), "Removed " + channelName + ". Undo", "0", "0"},
		{"undo-remove", "", undoButton, "Restored " + channelName + ".", "2", "0"},
	} {
		if tt.menu != "" {
			b.click(tt.menu)
		}

		b.click(tt.button)
		b.run(chromedp.Poll[chromedp.Void](fmt.Sprintf(`document.querySelector('[role="status"]')?.innerText.trim().replace(/\s+/g, " ") === %q`, tt.message)))
		b.screenshot(tt.name)

		if b.has(tile(channelID)) != (tt.name != "remove") {
			t.Errorf("after %s, Channels lists the channel: %t", tt.name, b.has(tile(channelID)))
		}

		got := eval[[]string](b, `[...document.querySelectorAll("nav small")].map(e => e.textContent)`)
		if want := []string{tt.subscribed, tt.followed}; !slices.Equal(got, want) {
			t.Errorf("after %s, the menu shows %q unseen videos, want %q", tt.name, got, want)
		}

		if !eval[bool](b, `document.activeElement.matches('[role="status"]') && document.body.dataset.testPage === "original"`) {
			t.Errorf("after %s, the page was reloaded or the focus isn't on the message", tt.name)
		}

		if pos := eval[float64](b, "scrollY"); pos != before {
			t.Errorf("%s moved the page from %v to %v", tt.name, before, pos)
		}
	}
}

func TestBrowserBackAfterRemovingChannel(t *testing.T) {
	for name, opts := range backCases {
		t.Run(name, func(t *testing.T) {
			const otherID = "UCother"

			srv := newServer(t)
			addChannel(t, srv, channelURL, store.Subscribed)

			if _, err := srv.Store.AddChannel(t.Context(), &youtube.Feed{ChannelID: otherID, ChannelName: "Other"}, store.Subscribed, 0); err != nil {
				t.Fatal(err)
			}

			b := newBrowser(t, srv, opts...)

			b.open("/channels")
			b.click(optionsButton(channelID))
			b.click(removeButton(channelID))
			b.run(chromedp.WaitVisible(chromedp.CSS(undoButton)))

			// chromedp can't find or click nodes in a page Chrome kept in memory.
			do := func(js string) {
				eval[bool](b, "setTimeout(() => "+js+"); true")
				time.Sleep(500 * time.Millisecond)
			}

			for _, removed := range []bool{true, false} {
				do(fmt.Sprintf(`document.querySelector(%q).click()`, tile(otherID)))

				if got := eval[string](b, "location.pathname"); got != "/channels/"+otherID {
					t.Fatalf("after opening the other channel, page is %q", got)
				}

				do("history.back()")

				got := eval[[]bool](b, fmt.Sprintf(`[%q, %q].map(sel => !!document.querySelector(sel))`, tile(channelID), undoButton))
				if want := []bool{!removed, removed}; !slices.Equal(got, want) {
					t.Errorf("after going back with the channel removed: %t, Channels lists it and offers Undo: %t, want %t", removed, got, want)
				}

				if removed {
					do(fmt.Sprintf(`document.querySelector(%q).click()`, undoButton))
				}
			}
		})
	}
}

func TestBrowserUndoFailure(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.click(optionsButton(channelID))
	b.click(removeButton(channelID))
	b.run(chromedp.WaitVisible(chromedp.CSS(undoButton)))

	if err := srv.Store.Close(); err != nil {
		t.Fatal(err)
	}

	b.click(undoButton)
	b.run(chromedp.WaitVisible(chromedp.CSS(`[role="alert"]`)))
	b.screenshot("error")

	if !visible(b, undoButton) {
		t.Error("after Undo failed, its button isn't visible")
	}
}

func TestBrowserMoveAndRemoveChannelWithoutJavaScript(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	b.setScriptsDisabled(true)

	b.open("/channels")
	b.click(optionsButton(channelID))
	b.followTo(tierButton(channelID), changed("/channels", "moved"))
	checkTier(t, srv, channelID, store.Followed)
	b.followTo(undoButton, changed("/channels", "moved"))
	checkTier(t, srv, channelID, store.Subscribed)

	b.click(optionsButton(channelID))
	b.followTo(removeButton(channelID), changed("/channels", "removed"))

	if b.has(tile(channelID)) {
		t.Errorf("Channels page still lists %q after Remove", channelName)
	}

	b.followTo(undoButton, changed("/channels", "restored"))

	if !b.has(tile(channelID)) {
		t.Errorf("Channels page doesn't list %q after undoing Remove", channelName)
	}
}

func TestBrowserMoveAndRemoveFromChannelPage(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	page := "/channels/" + channelID

	b.open(page)
	b.followTo(tierButton(channelID), changed(page, "moved"))
	b.screenshot("moved")

	if !eval[bool](b, `document.activeElement.matches('[role="status"]')`) {
		t.Error("after moving a channel from its own page, the focus isn't on the message")
	}

	checkTier(t, srv, channelID, store.Followed)
	b.followTo(undoButton, changed(page, "moved"))
	checkTier(t, srv, channelID, store.Subscribed)

	b.followTo(removeButton(channelID), changed("/channels", "removed"))
	b.screenshot("removed")
	b.click(undoButton)
	b.run(chromedp.WaitVisible(chromedp.CSS(tile(channelID))))
}

func channelLink(id string) string {
	return `.card a.channel[href="/channels/` + id + `"]`
}

func TestBrowserChannelPage(t *testing.T) {
	srv := newServer(t)
	addUnseenChannel(t, srv)
	b := newBrowser(t, srv)
	page := "/channels/" + channelID

	b.open("/")

	if got := b.text(channelLink(channelID)); got != channelName {
		t.Errorf("card's channel link says %q, want %q", got, channelName)
	}

	b.followTo(channelLink(channelID), page)
	b.screenshot("unseen")

	if got := b.text("h2"); got != channelName {
		t.Errorf("channel page heading says %q, want %q", got, channelName)
	}

	if !b.has(`.meta a[href="` + channelURL + `"]`) {
		t.Errorf("channel page doesn't link to the channel on YouTube")
	} else if got, want := b.text(`.meta a[href="`+channelURL+`"]`), "Open on YouTube ↗"; got != want {
		t.Errorf("channel page's YouTube link says %q, want %q", got, want)
	}

	checkCardAction(t, b, newestVideo, seenButton(newestVideo), "Mark seen")

	b.open("/channels")
	b.screenshot("channels")
	b.followTo(tile(channelID), page)
}

func TestBrowserChannelPageWithoutVideos(t *testing.T) {
	srv := newServer(t)
	if _, err := srv.Store.AddChannel(t.Context(), &youtube.Feed{ChannelID: channelID, ChannelName: channelName}, store.Subscribed, 0); err != nil {
		t.Fatal(err)
	}

	b := newBrowser(t, srv)

	b.open("/channels/" + channelID)
	b.screenshot("empty")

	if text := b.text("main"); !strings.Contains(text, "No videos yet.") {
		t.Errorf("channel page with no videos doesn't say so:\n%s", text)
	}
}

func TestBrowserNavMarksCurrentPage(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	b := newBrowser(t, srv)
	for _, tt := range []struct{ path, link string }{
		{"/", "Subscribed 3"},
		{"/followed", "Followed 0"},
		{"/history", "History"},
		{"/channels", "Channels"},
		{"/channels/" + channelID, "Channels"},
	} {
		b.open(tt.path)

		current := `nav a[aria-current="page"]`
		if !b.has(current) {
			t.Errorf("nav on %s marks no link as the current page", tt.path)
			continue
		}

		if got := b.text(current); got != tt.link {
			t.Errorf("nav on %s marks %q as the current page, want %q", tt.path, got, tt.link)
		}
	}
}

func TestBrowserBrandLinksHome(t *testing.T) {
	srv := newServer(t)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.followTo("nav .brand", "/")
	b.screenshot("home")

	if b.has(`nav .brand[aria-current]`) {
		t.Errorf("nav marks the brand as the current page, as well as Subscribed")
	}
}

func TestBrowserPhoneWidths(t *testing.T) {
	srv := newServer(t)
	addUnseenChannel(t, srv)

	const longID = "UClong"

	longName := strings.Repeat("Longname", 8)

	f := &youtube.Feed{ChannelID: longID, ChannelName: longName, Videos: []youtube.Video{{ID: longID, Title: longName}}}
	if _, err := srv.Store.AddChannel(t.Context(), f, store.Subscribed, 1); err != nil {
		t.Fatal(err)
	}

	b := newBrowser(t, srv)

	for _, size := range []struct{ width, height int64 }{{320, 700}, {360, 800}, {390, 844}, {844, 390}} {
		b.resize(size.width, size.height, chromedp.EmulateTouch)

		for _, tt := range []struct{ path, name string }{
			{"/", "home"},
			{"/followed", "followed"},
			{"/history", "history"},
			{"/channels", "channels"},
			{"/watch/" + newestVideo, "watch"},
			{"/watch/" + longID, "watch-long-name"},
			{"/channels/" + channelID, "channel"},
			{"/channels/" + longID, "channel-long-name"},
			{"/channels/" + channelID + "?change=moved&channel=" + longID, "message"},
		} {
			b.open(tt.path)
			b.screenshot(fmt.Sprintf("%d-%s", size.width, tt.name))

			if eval[bool](b, `document.documentElement.scrollWidth > innerWidth`) {
				t.Errorf("%s scrolls sideways at %d pixels wide", tt.path, size.width)
			}

			if eval[bool](b, `document.querySelector("nav").offsetHeight > 60`) {
				t.Errorf("the menu of %s takes more than one row at %d pixels wide", tt.path, size.width)
			}

			if eval[bool](b, `scrollTo(0, document.documentElement.scrollHeight), document.querySelector(".toasts").getBoundingClientRect().top < document.querySelector("main").getBoundingClientRect().bottom - 1`) {
				t.Errorf("at the end of %s at %d pixels wide, the message covers the page", tt.path, size.width)
			}

			small := eval[[]string](b, `[...document.querySelectorAll("nav a, button")]
				.filter(e => e.checkVisibility())
				.filter(e => e.getBoundingClientRect().width < 44 || e.getBoundingClientRect().height < 44)
				.map(e => e.outerHTML)`)
			if len(small) > 0 {
				t.Errorf("%s at %d pixels wide has controls smaller than 44 pixels: %q", tt.path, size.width, small)
			}
		}

		b.open("/channels")

		for _, id := range []string{"add", "options-" + channelID, "options-" + longID} {
			b.click(`[popovertarget="` + id + `"]`)
			b.screenshot(fmt.Sprintf("%d-%s", size.width, id))

			if !inView(b, `document.querySelector(":popover-open")`) {
				t.Errorf("at %d pixels wide, #%s opens partly out of view", size.width, id)
			}

			b.run(chromedp.KeyEvent(kb.Escape))
		}
	}
}

func TestBrowserColumns(t *testing.T) {
	srv := newServer(t)
	addUnseenChannel(t, srv)
	b := newBrowser(t, srv)

	for _, tt := range []struct {
		width int64
		want  int
	}{{390, 1}, {768, 2}, {1024, 3}, {1440, 4}, {2560, 4}} {
		b.resize(tt.width, 900)
		b.open("/")
		b.screenshot(fmt.Sprint(tt.width))

		if got := eval[int](b, `new Set([...document.querySelectorAll(".card")].map(c => c.getBoundingClientRect().left)).size`); got != tt.want {
			t.Errorf("at %d pixels wide, the list has %d columns, want %d", tt.width, got, tt.want)
		}
	}
}

func TestBrowserMenuStaysInView(t *testing.T) {
	srv := newServer(t)
	addUnseenChannel(t, srv)
	b := newBrowser(t, srv)

	b.open("/")
	eval[bool](b, `scrollTo(0, 150); true`)
	b.screenshot("scrolled")

	onTop := `[...document.querySelectorAll("nav a")].every(a => {
		const r = a.getBoundingClientRect();
		return a.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2));
	})`
	if !eval[bool](b, onTop) {
		t.Error("after scrolling down, the menu is out of view or covered by the videos")
	}
}

func TestBrowserFont(t *testing.T) {
	b := newBrowser(t, newServer(t))
	b.open("/")
	b.run(chromedp.Poll[chromedp.Void](`[...document.fonts].some(f => f.family === "Roboto" && f.status === "loaded")`))
}
