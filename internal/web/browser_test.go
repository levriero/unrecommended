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
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/web"
)

// A browser is a tab in headless Chrome that shows pages from a test server.
type browser struct {
	t   *testing.T
	ctx context.Context
	url string
}

// newBrowser starts srv on a test server and opens a tab in headless Chrome
// for it. It skips the test with -short, or if Chrome isn't installed and
// REQUIRE_CHROME is unset.
func newBrowser(t *testing.T, srv *web.Server) *browser {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping browser test in short mode")
	}

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		// Chrome fails to resolve every host except 127.0.0.1, where the test
		// server listens, so pages never reach YouTube. The rule applies to IP
		// addresses as well as names.
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"),
		chromedp.Flag("no-proxy-server", true),
	)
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

// resize sets the size of the browser's viewport in CSS pixels. Options such
// as chromedp.EmulateTouch change how the browser presents itself to pages.
func (b *browser) resize(width, height int64, opts ...chromedp.EmulateViewportOption) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if err := chromedp.Do(ctx, chromedp.EmulateViewport(width, height, opts...)); err != nil {
		b.t.Fatalf("resizing the viewport to %dx%d: %v", width, height, err)
	}
}

// eval returns the value of the JavaScript expression js on the current page.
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

// timeout limits each step, so that a click that doesn't navigate fails the
// test instead of blocking until go test times out.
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

// click clicks the element that matches the CSS selector sel, for an element
// that doesn't load a page, such as a radio button.
func (b *browser) click(sel string) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if err := chromedp.Do(ctx, chromedp.Click(chromedp.CSS(sel))); err != nil {
		b.t.Fatalf("clicking %s: %v", sel, err)
	}
}

// follow clicks the link or button that matches the CSS selector sel, waits
// for the page it leads to and returns that page's status.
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

// followTo is like follow, and fails the test unless the page it leads to is
// path with status 200.
func (b *browser) followTo(sel, path string) {
	b.t.Helper()

	if status := b.follow(sel); status != http.StatusOK || b.path() != path {
		b.t.Fatalf("after clicking %s, page is %q with status %d, want %s with 200", sel, b.path(), status, path)
	}
}

// confirm clicks the button that matches the CSS selector sel, answers the
// dialog that the click opens with OK if accept is true or Cancel if not, and
// returns the dialog's message. If accept is true, confirm waits for the page
// the click leads to and fails the test unless its status is 200.
func (b *browser) confirm(sel string, accept bool) string {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	dialogs := chromedp.Events(ctx, page.JavascriptDialogOpening)
	// The click doesn't return until the dialog is answered, so it runs in
	// its own goroutine.
	clicked := make(chan error, 1)

	go func() {
		if !accept {
			clicked <- chromedp.Do(ctx, chromedp.Click(chromedp.CSS(sel)))
			return
		}

		resp, err := chromedp.RunResponse(ctx, chromedp.Click(chromedp.CSS(sel)))
		if err == nil && resp.Status != http.StatusOK {
			err = fmt.Errorf("status %d, want 200", resp.Status)
		}

		clicked <- err
	}()

	var msg string

	for ev, err := range dialogs {
		if err != nil {
			b.t.Fatalf("waiting for a dialog after clicking %s: %v", sel, err)
		}

		msg = ev.Message

		if _, err := chromedp.Call(ctx, page.HandleJavaScriptDialog, page.HandleJavaScriptDialogParams{Accept: accept}); err != nil {
			b.t.Fatalf("answering the dialog after clicking %s: %v", sel, err)
		}

		break
	}

	if err := <-clicked; err != nil {
		b.t.Fatalf("clicking %s: %v", sel, err)
	}

	return msg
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

// text returns the visible text of the element that matches the CSS selector
// sel.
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

// screenshot saves the whole page as name.png in the test's artifact
// directory, which go test keeps when run with -artifacts.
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

func openButton(id string) string {
	return `form[action="/videos/` + id + `/open"] button`
}

func dismissButton(id string) string {
	return `form[action="/videos/` + id + `/dismiss"] button`
}

func unseenButton(id string) string {
	return `form[action="/videos/` + id + `/unseen"] button`
}

// checkCardAction checks that the action button sel on the card for video id
// reads want, sits below the card's thumbnail so that a tap on the thumbnail
// can't hit it, and is at least 24 pixels square, the minimum target size in
// WCAG 2.2. It also checks that the card shows its channel, publish time and
// action on one line, with the time in full, and that everything under the
// thumbnail is less than 60% as tall as the thumbnail.
func checkCardAction(t *testing.T, b *browser, id, sel, want string) {
	t.Helper()

	if got := b.text(sel); got != want {
		t.Errorf("action on %s says %q, want %q", id, got, want)
	}

	open := `form[action="/videos/` + id + `/open"]`

	js := fmt.Sprintf(`(() => {
		const button = document.querySelector(%[1]q).getBoundingClientRect();
		const thumb = document.querySelector(%[2]q).getBoundingClientRect();
		return button.top >= thumb.bottom && button.width >= 24 && button.height >= 24;
	})()`, sel, open+" img")
	if !eval[bool](b, js) {
		t.Errorf("action on %s overlaps the thumbnail or is smaller than 24x24", id)
	}

	js = fmt.Sprintf(`(() => {
		const card = document.querySelector(%[1]q).parentElement;
		const oneLine = el => el.getBoundingClientRect().height < 1.5 * parseFloat(getComputedStyle(el).lineHeight);
		const channel = card.querySelector(".channel");
		const time = card.querySelector(".published");
		const c = channel.getBoundingClientRect(), t = time.getBoundingClientRect();
		const button = document.querySelector(%[2]q).getBoundingClientRect();
		return oneLine(channel) && oneLine(time) && Math.abs(c.top - t.top) < 1 &&
			button.top <= t.top && button.bottom >= t.bottom &&
			time.scrollWidth <= time.clientWidth;
	})()`, open, sel)
	if !eval[bool](b, js) {
		t.Errorf("on the card for %s, the channel, publish time and action aren't on one line, or the time is cut off", id)
	}

	js = fmt.Sprintf(`(() => {
		const card = document.querySelector(%q).parentElement.getBoundingClientRect();
		const thumb = document.querySelector(%q).getBoundingClientRect();
		return card.bottom - thumb.bottom < thumb.height * 0.6;
	})()`, open, open+" img")
	if !eval[bool](b, js) {
		t.Errorf("on the card for %s, the text under the thumbnail is at least 60%% of the thumbnail's height", id)
	}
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

func TestBrowserDismissWithoutJavaScript(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	b.setScriptsDisabled(true)
	b.open("/")

	if status := b.follow(dismissButton(newestVideo)); status != http.StatusOK {
		t.Fatalf("Mark seen without JavaScript returned %d, want 200 after redirect", status)
	}

	b.setScriptsDisabled(false)

	if path := b.path(); path != "/" {
		t.Errorf("Mark seen without JavaScript redirected to %s, want /", path)
	}

	b.screenshot("home")

	if b.has(openButton(newestVideo)) {
		t.Errorf("home page still shows %s after Dismiss", newestVideo)
	}

	b.followTo(`nav a[href="/seen"]`, "/seen")
	b.screenshot("seen")

	if !b.has(openButton(newestVideo)) {
		t.Fatalf("Recently seen doesn't show dismissed video %s", newestVideo)
	}

	checkCardAction(t, b, newestVideo, unseenButton(newestVideo), "Mark unseen")
	b.followTo(unseenButton(newestVideo), "/seen")

	if b.has(openButton(newestVideo)) {
		t.Errorf("Recently seen still shows %s after Mark unseen", newestVideo)
	}

	if text := b.text("body"); !strings.Contains(text, "Nothing seen recently.") {
		t.Errorf("empty Recently seen page doesn't say it is empty:\n%s", text)
	}

	b.followTo(`nav a[href="/"]:not(.brand)`, "/")

	if !b.has(openButton(newestVideo)) {
		t.Errorf("home page doesn't show %s after Mark unseen", newestVideo)
	}
}

func TestBrowserDismissInPlace(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	b.resize(390, 700)
	b.open("/")

	// Use a card far enough down the feed that a jump to the top is noticeable.
	videos, err := srv.Store.Subscriptions(t.Context())
	if err != nil || len(videos) < 7 {
		t.Fatalf("Subscriptions: %d videos, %v; need at least 7", len(videos), err)
	}

	button := dismissButton(videos[5].ID)
	next := dismissButton(videos[6].ID)

	before := eval[float64](b, fmt.Sprintf(`(() => {
		document.body.dataset.testPage = "original";
		document.querySelector(%q).scrollIntoView({block: "center"});
		return scrollY;
	})()`, button))
	if before < 700 {
		t.Fatalf("test did not scroll far down the page: %v", before)
	}

	b.typeInto(button, "\r")
	b.run(chromedp.WaitNotPresent(chromedp.CSS(button)))

	if pos := eval[float64](b, `scrollY`); pos < before-400 {
		t.Errorf("Mark seen jumped from scroll position %.0f to %.0f", before, pos)
	}

	if !eval[bool](b, fmt.Sprintf(`document.activeElement.matches(%q) && document.body.dataset.testPage === "original"`, next)) {
		t.Error("Mark seen should keep the same document and focus the next card's button")
	}

	if b.has(openButton(videos[5].ID)) {
		t.Error("dismissed video is still on Home")
	}

	b.open("/seen")

	if !b.has(openButton(videos[5].ID)) {
		t.Error("dismissed video is missing from Recently seen")
	}
}

func TestBrowserDismissBottomCardKeepsFocusVisible(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	following := &feed.Feed{
		ChannelID: "UCfiller00000000000001", ChannelName: "Following",
		Videos: []feed.Video{
			{ID: "followed-1", Title: "First followed video", Published: time.Now()},
			{ID: "followed-2", Title: "Second followed video", Published: time.Now()},
		},
	}
	if _, err := srv.Store.AddChannel(t.Context(), following, store.Followed, len(following.Videos)); err != nil {
		t.Fatal(err)
	}

	b := newBrowser(t, srv)
	b.resize(390, 220)
	b.open("/")

	button, previous := dismissButton(newVideos[2]), dismissButton(newVideos[1])
	if !eval[bool](b, fmt.Sprintf(`(() => {
		document.body.dataset.testPage = "original";
		const button = document.querySelector(%q);
		window.scrollBy(0, button.getBoundingClientRect().top - 35);
		return document.querySelector(%q).getBoundingClientRect().bottom < 0;
	})()`, button, previous)) {
		t.Fatal("test did not scroll the previous Mark seen button out of view")
	}

	b.typeInto(button, "\r")
	b.run(chromedp.WaitNotPresent(chromedp.CSS(button)))

	state := eval[struct {
		Focused, SamePage            bool
		Top, Bottom, Height, ScrollY float64
	}](b, fmt.Sprintf(`(() => {
		const focus = document.activeElement;
		const rect = focus.getBoundingClientRect();
		return {focused: focus.matches(%q), samePage: document.body.dataset.testPage === "original",
			top: rect.top, bottom: rect.bottom, height: innerHeight, scrollY};
	})()`, previous))
	if !state.Focused || !state.SamePage || state.Top < -1 || state.Bottom > state.Height+1 || state.ScrollY <= 0 {
		t.Errorf("Mark seen should keep the same document and reveal focus on the previous card without jumping to the top: %+v", state)
	}
}

func TestBrowserDismissLastCard(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	for _, id := range newVideos[1:] {
		if err := srv.Store.Dismiss(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}

	b := newBrowser(t, srv)
	b.open("/")
	b.click(dismissButton(newestVideo))
	b.run(chromedp.WaitVisible(chromedp.CSS(`[data-dismiss-empty]`)))

	if got := b.text(`[data-dismiss-empty]`); got != "Nothing new." {
		t.Errorf("empty Subscriptions message = %q, want Nothing new.", got)
	}

	if !eval[bool](b, `document.activeElement.matches("[data-dismiss-empty]")`) {
		t.Error("dismissing the last card should focus the empty message")
	}
}

func TestBrowserDismissFailure(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	b.resize(390, 220)
	b.open("/")
	// A stale page can still offer Mark seen after the channel stops being a subscription.
	if err := srv.Store.SetTier(t.Context(), channelID, store.Followed); err != nil {
		t.Fatal(err)
	}

	button := dismissButton(newestVideo)
	eval[float64](b, fmt.Sprintf(`(() => {
		const button = document.querySelector(%q);
		window.scrollBy(0, button.getBoundingClientRect().bottom - innerHeight);
		return scrollY;
	})()`, button))
	b.click(button)

	alert := `[role="alert"]:not(:empty)`
	b.run(chromedp.WaitVisible(chromedp.CSS(alert)))

	if got := b.text(alert); !strings.Contains(got, "Try again or refresh") {
		t.Errorf("failure message = %q, want a way to recover", got)
	}

	if !eval[bool](b, fmt.Sprintf(`document.querySelector(%q).getBoundingClientRect().bottom <= innerHeight`, alert)) {
		t.Error("failure message should be visible in the viewport")
	}

	if !eval[bool](b, fmt.Sprintf(`document.activeElement.matches(%q) && !document.activeElement.hasAttribute("aria-disabled")`, button)) {
		t.Error("failed Mark seen should leave its button focused and available")
	}

	if !b.has(openButton(newestVideo)) {
		t.Error("failed Mark seen removed the video")
	}
}

func TestBrowserOpenVideo(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	b.open("/")
	b.followTo(openButton(newestVideo), "/watch/"+newestVideo)
	b.screenshot("watch")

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

	b.followTo(`nav a[href="/"]:not(.brand)`, "/")

	if b.has(openButton(newestVideo)) {
		t.Errorf("home page still shows %s after it was opened", newestVideo)
	}
}

func TestBrowserAddChannel(t *testing.T) {
	srv := newServer(t, false)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.typeInto(`input[name="url"]`, "https://www.youtube.com/@nobody")

	if status := b.follow(`form[action="/channels"] button`); status != http.StatusBadRequest {
		t.Errorf("adding an unknown handle: status %d, want 400", status)
	}

	b.screenshot("error")

	if text := b.text("body"); !strings.Contains(text, "isn't a YouTube channel") {
		t.Errorf("Channels page doesn't explain the error:\n%s", text)
	}

	if got := b.value(`input[name="url"]`); got != "https://www.youtube.com/@nobody" {
		t.Errorf("after the error, URL field holds %q, want the rejected URL", got)
	}

	b.open("/channels")
	b.typeInto(`input[name="url"]`, channelURL)
	b.click(`input[name="tier"][value="followed"]`)
	b.followTo(`form[action="/channels"] button`, "/channels?added="+channelID)
	b.screenshot("added")
	checkChannelRow(t, b, channelID, store.Followed)
}

func TestBrowserAddChannelShowsNewestVideos(t *testing.T) {
	srv := newServer(t, false)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.typeInto(`input[name="url"]`, channelURL)
	b.followTo(`form[action="/channels"] button`, "/channels?added="+channelID)
	b.open("/")
	b.screenshot("home")

	got := eval[[]string](b, `[...document.querySelectorAll('form[action$="/open"]')].map(f => f.action.split("/").at(-2))`)
	if !slices.Equal(got, newVideos) {
		t.Errorf("after adding a subscribed channel, home page shows videos %q, want the feed's 3 newest %q", got, newVideos)
	}
}

func TestBrowserAddChannelShowsWhereItWent(t *testing.T) {
	srv := newServer(t, false)
	// These sort before the added channel, which puts its row below the fold.
	for i := range 20 {
		f := &feed.Feed{ChannelID: fmt.Sprintf("UCfiller%014d", i), ChannelName: fmt.Sprintf("Channel %02d", i)}
		if _, err := srv.Store.AddChannel(t.Context(), f, store.Followed, 0); err != nil {
			t.Fatal(err)
		}
	}

	b := newBrowser(t, srv)

	b.open("/channels")
	b.typeInto(`input[name="url"]`, channelURL)
	b.followTo(`form[action="/channels"] button`, "/channels?added="+channelID)
	b.screenshot("added")

	if !b.has(`[role="status"]`) {
		t.Fatal("after adding a channel, Channels page shows no status message")
	}

	if got, want := b.text(`[role="status"]`), "Added "+channelName+" to Subscribed."; !strings.Contains(got, want) {
		t.Errorf("status message = %q, want it to contain %q", got, want)
	}

	if !inView(b, `document.querySelector('[role="status"]')`) {
		t.Errorf("status message isn't in view after adding a channel")
	}

	if !eval[bool](b, `getComputedStyle(document.querySelector('[role="status"] a')).textDecorationLine.includes("underline")`) {
		t.Errorf("channel name in the status message isn't underlined, so it doesn't look like a link")
	}

	if got, want := eval[string](b, `getComputedStyle(document.querySelector(".channels .name a")).color`), eval[string](b, `getComputedStyle(document.body).color`); got != want {
		t.Errorf("channel names in the Channels table are %s, want the text colour %s", got, want)
	}

	row := fmt.Sprintf(`[...document.querySelectorAll("tbody tr")].find(r => r.querySelector('a[href="/channels/%s"]'))`, channelID)
	if inView(b, row) {
		t.Fatalf("added channel's row is already in view, so the test can't check that the message leads to it")
	}

	bg := fmt.Sprintf(`getComputedStyle(%s).backgroundColor`, row)
	if eval[string](b, bg) == eval[string](b, `getComputedStyle(document.querySelector("tbody tr")).backgroundColor`) {
		t.Errorf("added channel's row looks the same as the others")
	}

	b.click(`[role="status"] a`)
	b.screenshot("shown")

	if !inView(b, row) {
		t.Errorf("after clicking the channel's name in the status message, its row isn't in view")
	}

	b.resize(390, 844)
	b.open("/channels?added=" + channelID)
	b.screenshot("added-narrow")

	b.open("/channels?added=UCnotadded")

	if b.has(`[role="status"]`) {
		t.Errorf("Channels page with an unknown added channel shows a status message: %q", b.text(`[role="status"]`))
	}
}

// inView reports whether the element that the JavaScript expression el
// returns is wholly inside the viewport.
func inView(b *browser, el string) bool {
	b.t.Helper()
	return eval[bool](b, fmt.Sprintf(`(r => r.top >= 0 && r.bottom <= innerHeight)(%s.getBoundingClientRect())`, el))
}

// checkChannelRow checks that the Channels table has a row for the channel
// with the given ID that names it and shows tier.
func checkChannelRow(t *testing.T, b *browser, id string, tier store.Tier) {
	t.Helper()

	row := fmt.Sprintf(`[...document.querySelectorAll("tr")].find(r => r.querySelector('a[href="/channels/%s"]'))`, id)

	got := eval[[]string](b, fmt.Sprintf(`(r => r ? [r.querySelector(".name a").innerText, r.querySelector(".tier").innerText] : [])(%s)`, row))
	if want := []string{channelName, string(tier)}; !slices.Equal(got, want) {
		t.Errorf("Channels table row for %s shows name and tier %q, want %q", id, got, want)
	}
}

func tierButton(id string) string {
	return `form[action="/channels/` + id + `/tier"] button`
}

func removeButton(id string) string {
	return `form[action="/channels/` + id + `/remove"] button`
}

func TestBrowserChangeTierAndRemoveChannel(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.screenshot("subscribed")

	if got := b.text(tierButton(channelID)); got != "Move to Followed" {
		t.Errorf("tier button of a subscribed channel says %q, want %q", got, "Move to Followed")
	}

	b.followTo(tierButton(channelID), "/channels")
	b.screenshot("followed")
	checkChannelRow(t, b, channelID, store.Followed)

	if got := b.text(tierButton(channelID)); got != "Move to Subscribed" {
		t.Errorf("tier button of a followed channel says %q, want %q", got, "Move to Subscribed")
	}

	if msg := b.confirm(removeButton(channelID), false); !strings.Contains(msg, channelName) {
		t.Errorf("Remove asks %q, want a question that names %q", msg, channelName)
	}

	if !b.has(removeButton(channelID)) {
		t.Fatalf("Channels page doesn't list %q after Remove was cancelled", channelName)
	}

	b.confirm(removeButton(channelID), true)

	if b.path() != "/channels" {
		t.Errorf("after Remove, page is %q, want /channels", b.path())
	}

	b.screenshot("removed")

	if b.has(removeButton(channelID)) {
		t.Errorf("Channels page still lists %q after Remove", channelName)
	}

	if text := b.text("body"); !strings.Contains(text, "No channels yet.") {
		t.Errorf("Channels page with no channels doesn't say so:\n%s", text)
	}
}

func channelLink(id string) string {
	return `.card a.channel[href="/channels/` + id + `"]`
}

func seenBadge(id string) string {
	return openButton(id) + " .seen"
}

func TestBrowserChannelPage(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)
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

	if b.has(seenBadge(newestVideo)) {
		t.Errorf("channel page marks unseen video %s as seen", newestVideo)
	}

	checkCardAction(t, b, newestVideo, dismissButton(newestVideo), "Mark seen")

	eval[string](b, `document.body.dataset.testPage = "original"`)
	b.click(dismissButton(newestVideo))
	b.run(chromedp.WaitVisible(chromedp.CSS(seenBadge(newestVideo))))

	if !eval[bool](b, fmt.Sprintf(`document.activeElement.matches(%q) && document.body.dataset.testPage === "original"`, unseenButton(newestVideo))) {
		t.Error("Mark seen should keep the channel document and focus Mark unseen")
	}

	b.screenshot("dismissed")

	if !b.has(seenBadge(newestVideo)) {
		t.Errorf("after Mark seen, channel page doesn't mark %s as seen", newestVideo)
	}

	checkCardAction(t, b, newestVideo, unseenButton(newestVideo), "Mark unseen")

	b.followTo(unseenButton(newestVideo), page)

	if b.has(seenBadge(newestVideo)) {
		t.Errorf("after Mark unseen, channel page still marks %s as seen", newestVideo)
	}

	b.open("/channels")
	b.screenshot("channels")

	youtube := `.name a[href="` + channelURL + `"]`
	if got := eval[string](b, fmt.Sprintf(`document.querySelector(%q).getAttribute("aria-label")`, youtube)); got != "Open "+channelName+" on YouTube" {
		t.Errorf("Channels page's YouTube link has label %q, want %q", got, "Open "+channelName+" on YouTube")
	}

	b.followTo(`.name a[href="`+page+`"]`, page)
}

func TestBrowserChannelPageWithoutVideos(t *testing.T) {
	srv := newServer(t, false)
	if _, err := srv.Store.AddChannel(t.Context(), &feed.Feed{ChannelID: channelID, ChannelName: channelName}, store.Subscribed, 0); err != nil {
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
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	b := newBrowser(t, srv)
	for _, tt := range []struct{ path, link string }{
		{"/", "Home"},
		{"/seen", "Recently seen"},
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
	srv := newServer(t, false)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.followTo("nav .brand", "/")
	b.screenshot("home")

	if b.has(`nav .brand[aria-current]`) {
		t.Errorf("nav marks the brand as the current page, as well as Home")
	}
}

func TestBrowserPhoneWidth(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	b.resize(390, 844, chromedp.EmulateTouch)

	for _, tt := range []struct{ path, name string }{
		{"/", "home"},
		{"/seen", "seen"},
		{"/channels", "channels"},
		{"/watch/" + newestVideo, "watch"},
		{"/channels/" + channelID, "channel"},
	} {
		b.open(tt.path)
		b.screenshot("phone-" + tt.name)

		if eval[bool](b, `document.documentElement.scrollWidth > innerWidth`) {
			t.Errorf("%s scrolls sideways at 390 pixels wide", tt.path)
		}
	}

	b.open("/")

	height := eval[float64](b, fmt.Sprintf(`document.querySelector(%q).getBoundingClientRect().height`, dismissButton(newestVideo)))
	if height < 44 {
		t.Errorf("Mark seen on a touch screen is %v pixels tall, want at least 44", height)
	}
}
