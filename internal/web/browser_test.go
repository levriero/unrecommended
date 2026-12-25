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

type browser struct {
	t   *testing.T
	ctx context.Context
	url string
}

func newBrowser(t *testing.T, srv *web.Server) *browser {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping browser test in short mode")
	}

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		// Chrome's host-resolver-rules apply to IP addresses as well as names.
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"),
		chromedp.Flag("no-proxy-server", true),
	)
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

func (b *browser) confirm(sel string, accept bool) string {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	dialogs := chromedp.Events(ctx, page.JavascriptDialogOpening)
	// chromedp's click doesn't return until the dialog is answered.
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

func checkSeen(t *testing.T, srv *web.Server, id string, want bool) {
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
	srv := newServer(t, false)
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
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)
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
	srv := newServer(t, false)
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

func TestBrowserBackToAddChannel(t *testing.T) {
	srv := newServer(t, false)
	ids := addVideos(t, srv, store.Followed, 3)
	b := newBrowser(t, srv)

	const address = "https://www.youtube.com/@nobody"

	b.open("/channels")
	b.typeInto(`input[name="url"]`, address)
	b.followTo(`nav a[href="/followed"]`, "/followed")
	b.click(seenButton(ids[0]))
	b.run(chromedp.WaitVisible(chromedp.CSS(unseenButton(ids[0]))))
	// chromedp waits for a load event and new nodes, and Chrome sends neither for
	// a page it kept in memory.
	eval[bool](b, `setTimeout(() => history.back()); true`)
	time.Sleep(500 * time.Millisecond)

	got := eval[[]string](b, `[document.querySelector("nav a[href='/followed'] small").textContent, document.querySelector("[name=url]")?.value]`)
	if want := []string{"2", address}; !slices.Equal(got, want) {
		t.Errorf("after going back, the unseen followed count and the form hold %q, want %q", got, want)
	}
}

func TestBrowserMarkSeenFailure(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	b.open("/")

	if err := srv.Store.RemoveChannel(t.Context(), channelID); err != nil {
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

func TestBrowserOpenVideo(t *testing.T) {
	srv := newServer(t, false)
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
	srv := newServer(t, false)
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
	srv := newServer(t, false)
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
	srv := newServer(t, false)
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

	got := eval[[]string](b, `[...document.querySelectorAll("a.open")].map(a => a.pathname.split("/").at(-1))`)
	if !slices.Equal(got, newVideos) {
		t.Errorf("after adding a subscribed channel, home page shows videos %q, want the feed's 3 newest %q", got, newVideos)
	}
}

func TestBrowserAddChannelShowsWhereItWent(t *testing.T) {
	srv := newServer(t, false)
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

func TestBrowserChannelsTableKeepsWordsWhole(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	fetchErr := errors.New(`feed: Get "https://www.youtube.com/feeds/videos.xml?playlist_id=UULF_BzFbxG2za3bp5NRRRXJSw": connection refused`)
	if err := srv.Store.RecordFetchError(t.Context(), channelID, fetchErr); err != nil {
		t.Fatal(err)
	}

	b := newBrowser(t, srv)
	b.resize(768, 900)
	b.open("/channels")
	b.screenshot("error")

	if got := eval[int](b, `(r => (r.selectNodeContents(document.querySelector("td.tier")), r.getClientRects().length))(document.createRange())`); got != 1 {
		t.Errorf("the tier in the Channels table is split over %d lines", got)
	}
}

func inView(b *browser, el string) bool {
	b.t.Helper()
	return eval[bool](b, fmt.Sprintf(`(r => r.top >= 0 && r.bottom <= innerHeight)(%s.getBoundingClientRect())`, el))
}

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

	checkCardAction(t, b, newestVideo, seenButton(newestVideo), "Mark seen")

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
	srv := newServer(t, false)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.followTo("nav .brand", "/")
	b.screenshot("home")

	if b.has(`nav .brand[aria-current]`) {
		t.Errorf("nav marks the brand as the current page, as well as Subscribed")
	}
}

func TestBrowserPhoneWidths(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	const longID = "UClong"

	longName := strings.Repeat("Longname", 8)

	f := &feed.Feed{ChannelID: longID, ChannelName: longName, Videos: []feed.Video{{ID: longID, Title: longName}}}
	if _, err := srv.Store.AddChannel(t.Context(), f, store.Subscribed, 1); err != nil {
		t.Fatal(err)
	}

	b := newBrowser(t, srv)

	for _, size := range []struct{ width, height int64 }{{320, 700}, {390, 844}, {844, 390}} {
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
		} {
			b.open(tt.path)
			b.screenshot(fmt.Sprintf("%d-%s", size.width, tt.name))

			if eval[bool](b, `document.documentElement.scrollWidth > innerWidth`) {
				t.Errorf("%s scrolls sideways at %d pixels wide", tt.path, size.width)
			}

			small := eval[[]string](b, `[...document.querySelectorAll("nav a, button")]
				.filter(e => e.checkVisibility())
				.filter(e => e.getBoundingClientRect().width < 44 || e.getBoundingClientRect().height < 44)
				.map(e => e.outerHTML)`)
			if len(small) > 0 {
				t.Errorf("%s at %d pixels wide has controls smaller than 44 pixels: %q", tt.path, size.width, small)
			}
		}
	}
}

func TestBrowserColumns(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)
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
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)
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
	b := newBrowser(t, newServer(t, false))
	b.open("/")
	b.run(chromedp.Poll[chromedp.Void](`[...document.fonts].some(f => f.family === "Roboto" && f.status === "loaded")`))
}
