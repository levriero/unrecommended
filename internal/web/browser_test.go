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

func (b *browser) beforeScripts(js string) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if _, err := chromedp.Call(ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: js}); err != nil {
		b.t.Fatal(err)
	}
}

func (b *browser) wait(js string) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	for {
		ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](js))
		if ok {
			return
		}

		if ctx.Err() != nil {
			b.t.Fatalf("waited too long for %s: %v", js, err)
		}

		time.Sleep(20 * time.Millisecond)
	}
}

func (b *browser) listed() []string {
	b.t.Helper()
	return eval[[]string](b, `[...document.querySelectorAll(".card")].map(c => c.id.replace("video-", ""))`)
}

func (b *browser) markPage() {
	b.t.Helper()
	eval[bool](b, `document.body.dataset.testPage = "original"; true`)
}

func (b *browser) checkSamePage(after string) {
	b.t.Helper()

	if !eval[bool](b, `document.body.dataset.testPage === "original"`) {
		b.t.Errorf("%s loaded a new page", after)
	}
}

func card(id string) string { return `[id="video-` + id + `"]` }

func toggle(id string) string { return card(id) + " .mark" }

func title(id string) string { return card(id) + " .title" }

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

func TestBrowserWithoutJavaScript(t *testing.T) {
	srv := newServer(t, false)
	ids := addVideos(t, srv, "UClist00000000000000001", "List", store.Followed, 12)
	b := newBrowser(t, srv)
	b.setScriptsDisabled(true)

	b.open("/followed")
	b.followTo(toggle(ids[5]), "/followed#video-"+ids[6])

	if got := b.listed(); slices.Contains(got, ids[5]) || len(got) != 11 {
		t.Errorf("after Mark seen, Followed lists %q, want all but %s", got, ids[5])
	}

	if !inView(b, fmt.Sprintf(`document.querySelector(%q)`, card(ids[6]))) {
		t.Error("after Mark seen, the next video isn't in view")
	}

	b.followTo(`nav a[href="/history"]`, "/history")
	b.followTo(toggle(ids[5]), "/history")

	if got := b.listed(); len(got) != 0 {
		t.Errorf("after Mark unseen, History lists %q, want nothing", got)
	}

	watch, channel := "/watch/"+ids[5], "/channels/UClist00000000000000001"

	for _, tt := range []struct{ after, open, sel, path, video string }{
		{"Mark seen on the Watch page", watch, "article [data-toggle] button", watch, "article"},
		{"Mark seen next to the player", watch, toggle(ids[0]), watch + "#video-" + ids[0], card(ids[0])},
		{"Mark seen on the channel page", channel, toggle(ids[0]), channel + "#video-" + ids[0], card(ids[0])},
	} {
		b.open(tt.open)
		b.followTo(tt.sel, tt.path)

		if !b.has(tt.video + "[data-seen]") {
			t.Errorf("after %s, the video isn't marked seen", tt.after)
		}

		b.followTo(tt.sel, tt.path)

		if b.has(tt.video + "[data-seen]") {
			t.Errorf("after %s and Mark unseen, the video is still marked seen", tt.after)
		}
	}
}

func TestBrowserMarkSeenInPlace(t *testing.T) {
	srv := newServer(t, false)
	ids := addVideos(t, srv, "UClist00000000000000001", "List", store.Followed, 12)
	b := newBrowser(t, srv)
	b.resize(390, 700)
	b.open("/followed")
	b.markPage()

	sel := toggle(ids[8])
	before := eval[float64](b, fmt.Sprintf(`document.querySelector(%q).scrollIntoView({block: "center"}); scrollY`, sel))

	icon := fmt.Sprintf(`getComputedStyle(document.querySelector(%q)).fill`, sel+" circle")
	unseenIcon := eval[string](b, icon)

	check := func(after string, seen bool, label, count string) {
		t.Helper()
		b.wait(fmt.Sprintf(`document.querySelector(%q).hasAttribute("data-seen") === %t`, card(ids[8]), seen))
		b.checkSamePage(after)

		if pos := eval[float64](b, "scrollY"); before < 700 || pos != before {
			t.Errorf("%s moved the page from %v to %v", after, before, pos)
		}

		if !eval[bool](b, fmt.Sprintf("document.activeElement.matches(%q)", sel)) {
			t.Errorf("%s took the focus from the button", after)
		}

		if got, want := eval[string](b, fmt.Sprintf("document.querySelector(%q).textContent", sel)), label+": List video 8"; got != want {
			t.Errorf("%s names the button %q, want %q", after, got, want)
		}

		if filled := eval[string](b, icon) != unseenIcon; filled != seen {
			t.Errorf("%s leaves the button's icon filled: %t, want %t", after, filled, seen)
		}

		if got := b.text(`[data-count="followed"]`); got != count {
			t.Errorf("%s shows %s unseen followed videos, want %s", after, got, count)
		}
	}

	b.click(sel)
	check("Mark seen", true, "Mark unseen", "11")
	b.screenshot("seen")
	b.click(sel)
	check("Mark unseen", false, "Mark seen", "12")

	if v, err := srv.Store.Video(t.Context(), ids[8]); err != nil || v.Seen() {
		t.Errorf("after Mark seen and Mark unseen, Video() is seen: %t, err = %v", v.Seen(), err)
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

	b.click(toggle(newestVideo))
	b.wait(`!!document.querySelector(".toast")`)
	b.screenshot("error")

	if got := b.text(`.toast[role="alert"]`); !strings.Contains(got, "Try again") {
		t.Errorf("failure message = %q, want a way to recover", got)
	}

	if b.has(card(newestVideo) + "[data-seen]") {
		t.Error("the video looks seen although marking it failed")
	}
}

func TestBrowserWatch(t *testing.T) {
	srv := newServer(t, false)
	ids := addVideos(t, srv, "UClist00000000000000001", "List", store.Subscribed, 30)
	b := newBrowser(t, srv)
	b.open("/")
	b.followTo(`[aria-label="Next page"]`, eval[string](b, `(a => a.pathname + a.search)(document.querySelector('[aria-label="Next page"]'))`))
	b.open("/")

	before := eval[float64](b, fmt.Sprintf(`document.querySelector(%q).scrollIntoView({block: "center"}); scrollY`, title(ids[14])))
	b.followTo(title(ids[14]), "/watch/"+ids[14])
	b.wait(`document.querySelector("article").hasAttribute("data-seen")`)
	b.screenshot("watch")

	if got := b.text(".by [data-label]"); got != "Mark unseen" {
		t.Errorf("Watch page's button says %q, want Mark unseen", got)
	}

	if !eval[bool](b, `document.querySelector("iframe").getBoundingClientRect().bottom <= innerHeight`) {
		t.Error("Watch page's player doesn't fit in a 1280x720 viewport")
	}

	b.run(chromedp.NavigateBack())
	b.wait(fmt.Sprintf(`location.pathname === "/" && document.readyState === "complete" && !document.querySelector(%q)`, card(ids[14])))

	if pos := eval[float64](b, "scrollY"); before < 200 || pos < before-5 || pos > before+5 {
		t.Errorf("going back moved the list from %v to %v", before, pos)
	}

	b.open("/watch/" + ids[14])
	b.wait(`document.querySelector("article").hasAttribute("data-seen")`)
	b.click(".by [data-toggle] button")
	b.wait(`!document.querySelector("article").hasAttribute("data-seen")`)
	b.run(chromedp.Reload())
	time.Sleep(200 * time.Millisecond)

	if v, err := srv.Store.Video(t.Context(), ids[14]); err != nil || v.Seen() {
		t.Errorf("reloading the Watch page after Mark unseen marked the video seen: %t, err = %v", v.Seen(), err)
	}
}

func TestBrowserMarkUnseenWhileLoading(t *testing.T) {
	srv := newServer(t, false)
	ids := addVideos(t, srv, "UClist00000000000000001", "List", store.Subscribed, 1)

	if err := srv.Store.MarkSeen(t.Context(), ids[0]); err != nil {
		t.Fatal(err)
	}

	b := newBrowser(t, srv)
	b.beforeScripts(`new MutationObserver(() => {
		const button = document.querySelector("article [data-toggle] button");
		if (!button || sessionStorage.clicked) return;
		sessionStorage.clicked = "yes";
		button.click();
	}).observe(document, {childList: true, subtree: true})`)
	b.open("/watch/" + ids[0])
	b.wait(`sessionStorage.clicked && document.readyState === "complete"`)
	b.wait(`!document.querySelector("article").hasAttribute("data-seen")`)
	time.Sleep(200 * time.Millisecond)

	if v, err := srv.Store.Video(t.Context(), ids[0]); err != nil || v.Seen() {
		t.Errorf("after Mark unseen on a page that is still loading, Video() is seen: %t, err = %v", v.Seen(), err)
	}
}

func TestBrowserMarkUnseenWhileMarkingSeen(t *testing.T) {
	srv := newServer(t, false)
	ids := addVideos(t, srv, "UClist00000000000000001", "List", store.Subscribed, 1)

	if err := srv.Store.MarkSeen(t.Context(), ids[0]); err != nil {
		t.Fatal(err)
	}

	b := newBrowser(t, srv)
	b.beforeScripts(`const send = fetch; fetch = async (...args) => {
		await new Promise(done => setTimeout(done, 300));
		return send(...args);
	}`)
	b.open("/watch/" + ids[0])
	b.click("article [data-toggle] button")
	b.wait(`!document.querySelector("article").hasAttribute("data-seen")`)

	if v, err := srv.Store.Video(t.Context(), ids[0]); err != nil || v.Seen() {
		t.Errorf("after Mark unseen, Video() is seen: %t, err = %v", v.Seen(), err)
	}
}

func TestBrowserBackToAddChannel(t *testing.T) {
	const address = "https://www.youtube.com/@nobody"

	srv := newServer(t, false)
	b := newBrowser(t, srv)

	back := func(when string) {
		t.Helper()
		b.followTo(".brand", "/")
		eval[bool](b, `setTimeout(() => history.back()); true`)
		b.wait(`location.pathname === "/channels" && document.readyState === "complete"`)

		if got := eval[string](b, `document.querySelector("[name=url]")?.value ?? ""`); got != address {
			t.Errorf("going back to the form %s shows the address %q, want %q", when, got, address)
		}
	}

	b.open("/channels")
	b.typeInto("[name=url]", address)
	back("before sending it")

	b.open("/channels")
	b.typeInto("[name=url]", address)

	if status := b.follow(`form[action="/channels"] button`); status != http.StatusBadRequest {
		t.Fatalf("adding an unknown handle: status %d, want 400", status)
	}

	back("after an error")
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

	got := b.listed()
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

func TestBrowserChannelPage(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	page := "/channels/" + channelID

	b.open("/")

	b.followTo(card(newestVideo)+" .channel", page)
	b.screenshot("channel")

	if got := b.text("h1"); got != channelName {
		t.Errorf("channel page heading says %q, want %q", got, channelName)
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

	if text := b.text("main"); !strings.Contains(text, "This channel has no videos yet.") {
		t.Errorf("channel page with no videos doesn't say so:\n%s", text)
	}
}

func TestBrowserNavMarksCurrentPage(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	b := newBrowser(t, srv)
	for _, tt := range []struct{ path, link string }{
		{"/", "Subscribed"},
		{"/followed", "Followed"},
		{"/history", "History"},
		{"/channels", "Channels"},
		{"/channels/" + channelID, "Channels"},
	} {
		b.open(tt.path)

		got := eval[[]string](b, `[...document.querySelectorAll('nav [aria-current="page"]')].map(a => a.firstChild.textContent.trim())`)
		if !slices.Equal(got, []string{tt.link}) {
			t.Errorf("menu on %s marks %q as the current page, want %q", tt.path, got, tt.link)
		}
	}
}

func TestBrowserBrandLinksHome(t *testing.T) {
	srv := newServer(t, false)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.followTo(".bar .brand", "/")
	b.screenshot("home")

	if b.has(`.bar .brand[aria-current]`) {
		t.Errorf("nav marks the brand as the current page, as well as Subscribed")
	}
}

func TestBrowserWidths(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)
	addVideos(t, srv, "UClist00000000000000001", strings.Repeat("Long name ", 8), store.Followed, 1200)
	long := addVideos(t, srv, "UCword00000000000000001", strings.Repeat("Longname", 7), store.Subscribed, 2)
	addVideos(t, srv, "UCmany00000000000000001", "Many", store.Subscribed, 120)
	markSeen(t, srv, newestVideo)

	b := newBrowser(t, srv)
	for _, size := range []struct {
		width, height int64
		touch         bool
	}{
		{320, 844, true}, {360, 844, true}, {390, 844, true}, {844, 390, true}, {640, 900, false}, {768, 900, false}, {1440, 900, false},
	} {
		width := size.width
		if size.touch {
			b.resize(width, size.height, chromedp.EmulateTouch)
		} else {
			b.resize(width, size.height)
		}

		for _, tt := range []struct{ path, name string }{
			{"/", "subscribed"},
			{"/followed?p=20", "followed"},
			{"/history", "history"},
			{"/channels", "channels"},
			{"/channels/UClist00000000000000001", "channel"},
			{"/watch/" + newVideos[1], "watch"},
			{"/watch/" + long[0], "watch-long-name"},
		} {
			b.open(tt.path)
			b.screenshot(fmt.Sprintf("%d-%s", width, tt.name))

			if eval[bool](b, `document.documentElement.scrollWidth > innerWidth`) {
				t.Errorf("%s scrolls sideways at %d pixels wide", tt.path, width)
			}

			if cut := eval[int](b, `[...document.querySelectorAll(".side time")].filter(e => e.parentElement.scrollWidth > e.parentElement.clientWidth).length`); cut > 0 {
				t.Errorf("%s at %d pixels wide cuts off the dates of %d videos", tt.path, width, cut)
			}

			if !size.touch {
				continue
			}

			small := eval[[]string](b, `[...document.querySelectorAll("button, nav a, .btn, .step")]
				.filter(e => e.checkVisibility() && !e.closest("[popover]:not(:popover-open)"))
				.filter(e => e.getBoundingClientRect().height < 44 || e.getBoundingClientRect().width < 44)
				.map(e => e.outerHTML)`)
			if len(small) > 0 {
				t.Errorf("%s at %d pixels wide has controls smaller than 44 pixels: %q", tt.path, width, small)
			}
		}
	}
}

func markSeen(t *testing.T, srv *web.Server, id string) {
	t.Helper()

	if err := srv.Store.MarkSeen(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}
