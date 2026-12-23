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

func (b *browser) run(actions ...chromedp.Action[chromedp.Void]) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if err := chromedp.Do(ctx, actions...); err != nil {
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

func (b *browser) setScriptsDisabled(disabled bool) {
	b.t.Helper()

	ctx, cancel := b.timeout()
	defer cancel()

	if _, err := chromedp.Call(ctx, emulation.SetScriptExecutionDisabled, emulation.SetScriptExecutionDisabledParams{Value: disabled}); err != nil {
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

func channelForm(id, action string) string {
	return `form[action="/channels/` + id + "/" + action + `"] button`
}

func options(id string) string { return `[popovertarget="options-` + id + `"]` }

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

	if !inView(b, card(ids[6])) {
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

	b.followTo(`nav a[href="/channels"]`, "/channels")
	b.click(`[popovertarget="add"]`)
	b.typeInto("#url", channelURL)
	b.followTo("#add .solid", "/channels?added="+channelID)

	if got, want := b.text(".toast"), channelName+" added to Subscribed."; !strings.Contains(got, want) {
		t.Errorf("after adding a channel, the message is %q, want %q", got, want)
	}

	b.click(options(channelID))
	b.followTo(channelForm(channelID, "tier"), "/channels?moved="+channelID)
	b.followTo(".toast button", "/channels?moved="+channelID)

	if got := channelTier(t, srv, channelID); got != store.Subscribed {
		t.Errorf("after moving a channel and undoing it, its tier is %q, want subscribed", got)
	}

	b.click(options(channelID))
	b.followTo(channelForm(channelID, "remove"), "/channels?removed="+channelID)

	if b.has(options(channelID)) {
		t.Error("Channels still lists a removed channel")
	}

	b.followTo(".toast button", "/channels")

	if !b.has(options(channelID)) {
		t.Error("Channels doesn't list the channel after Undo")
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

		if got := eval[string](b, `document.querySelector("#url")?.value ?? ""`); got != address {
			t.Errorf("going back to the form %s shows the address %q, want %q", when, got, address)
		}
	}

	b.open("/channels")
	b.click(`[popovertarget="add"]`)
	b.typeInto("#url", address)
	back("before sending it")

	b.open("/channels")
	b.click(`[popovertarget="add"]`)
	b.typeInto("#url", address)

	if status := b.follow("#add .solid"); status != http.StatusBadRequest {
		t.Fatalf("adding an unknown handle: status %d, want 400", status)
	}

	back("after an error")
}

func TestBrowserAddChannel(t *testing.T) {
	srv := newServer(t, false)
	b := newBrowser(t, srv)

	b.open("/channels")
	b.click(`[popovertarget="add"]`)

	if !eval[bool](b, `document.activeElement.id === "url"`) {
		t.Error("Add channel doesn't focus the address field")
	}

	b.typeInto("#url", "https://www.youtube.com/@nobody")

	if status := b.follow("#add .solid"); status != http.StatusBadRequest {
		t.Errorf("adding an unknown handle: status %d, want 400", status)
	}

	b.screenshot("error")

	if got := b.text(`#add [role="alert"]`); !strings.Contains(got, "isn't a YouTube channel") {
		t.Errorf("the form shows the error %q, want one that explains it", got)
	}

	if got := b.value("#url"); got != "https://www.youtube.com/@nobody" {
		t.Errorf("after the error, the address field holds %q, want the rejected address", got)
	}

	b.open("/channels")
	b.click(`[popovertarget="add"]`)
	b.typeInto("#url", channelURL)
	b.click(`#add [value="followed"]`)

	if status := b.follow("#add .solid"); status != http.StatusOK {
		t.Fatalf("adding a channel: status %d, want 200", status)
	}

	b.screenshot("added")
	b.wait(`location.search === ""`)
	b.followTo(".toast a", "/channels/"+channelID)

	if got := channelTier(t, srv, channelID); got != store.Followed {
		t.Errorf("the added channel's tier is %q, want followed", got)
	}
}

func TestBrowserMoveAndRemoveChannelInPlace(t *testing.T) {
	srv := newServer(t, false)

	id := func(i int) string { return fmt.Sprintf("UCfiller%014d", i) }
	for i := range 60 {
		addVideos(t, srv, id(i), fmt.Sprintf("Channel %02d", i), store.Subscribed, 0)
	}

	b := newBrowser(t, srv)
	b.open("/channels")
	b.markPage()

	before := eval[float64](b, fmt.Sprintf(`document.querySelector(%q).scrollIntoView({block: "center"}); scrollY`, options(id(40))))

	step := func(name, sel, message string) {
		t.Helper()
		b.click(sel)
		b.wait(fmt.Sprintf(`(document.querySelector(".toast p")?.textContent ?? "") === %q`, message))
		b.checkSamePage(name)

		if pos := eval[float64](b, "scrollY"); before < 200 || pos != before {
			t.Errorf("%s moved the page from %v to %v", name, before, pos)
		}

		if got := b.path(); got != "/channels" {
			t.Errorf("after %s, the address is %q, want /channels", name, got)
		}
	}

	b.click(options(id(40)))
	b.screenshot("menu")
	step("Move", channelForm(id(40), "tier"), "Channel 40 moved to Followed.")

	if got := channelTier(t, srv, id(40)); got != store.Followed {
		t.Errorf("after Move, the channel's tier is %q", got)
	}

	eval[bool](b, `window.realFetch = fetch; window.fetch = () => Promise.reject(new Error("offline")); true`)
	step("a failed Undo", ".toast button", "Couldn’t save the change. Try again.")
	eval[bool](b, `window.fetch = realFetch; true`)
	step("Undo", ".toast button", "Channel 40 moved to Subscribed.")

	eval[bool](b, `window.requests = 0; window.fetch = async (...args) => {
		requests++;
		await new Promise(resolve => window.release = resolve);
		return realFetch(...args);
	}; true`)
	b.click(options(id(40)))
	b.click(channelForm(id(40), "tier"))
	b.click(options(id(41)))
	b.click(channelForm(id(41), "remove"))

	if got := eval[int](b, "requests"); got != 1 {
		t.Errorf("a second change during the first sends %d requests, want 1", got)
	}

	eval[bool](b, `window.fetch = realFetch; release(); true`)
	b.wait(`document.querySelector(".toast p")?.textContent === "Channel 40 moved to Followed."`)

	b.click(options(id(41)))
	step("Remove", channelForm(id(41), "remove"), "Channel 41 removed.")

	if b.has(options(id(41))) {
		t.Error("Channels still lists a removed channel")
	}

	step("Undo", ".toast button", "")

	if !b.has(options(id(41)) + ":focus") {
		t.Error("Undo doesn't list the channel again and focus its options button")
	}
}

func TestBrowserChannelPage(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)
	page := "/channels/" + channelID

	b.open("/")
	b.followTo(card(newestVideo)+" .channel", page)

	if got := b.text("h1"); got != channelName {
		t.Errorf("channel page's heading says %q, want %q", got, channelName)
	}

	b.click(channelForm(channelID, "tier"))
	b.wait(`document.querySelector(".toast p")?.textContent.endsWith("moved to Followed.")`)
	b.screenshot("moved")

	if got := b.path(); got != page {
		t.Errorf("after Move, page is %q, want %q", got, page)
	}

	if status := b.follow(channelForm(channelID, "remove")); status != http.StatusOK {
		t.Fatalf("Remove: status %d, want 200", status)
	}

	b.wait(`location.pathname === "/channels" && location.search === ""`)
	b.click(".toast button")
	b.wait(fmt.Sprintf("!!document.querySelector(%q)", options(channelID)))
}

func TestBrowserMoveChannelFromSecondPage(t *testing.T) {
	const id = "UClist00000000000000001"

	srv := newServer(t, false)
	addVideos(t, srv, id, "List", store.Subscribed, 120)
	b := newBrowser(t, srv)
	path := "/channels/" + id

	b.open(path + "?p=2")
	want := b.listed()

	check := func(after string) {
		t.Helper()

		if got := b.listed(); !slices.Equal(got, want) {
			t.Errorf("%s lists %q, want page 2: %q", after, got, want)
		}
	}

	b.click(channelForm(id, "tier"))
	b.wait(`document.querySelector(".toast p")?.textContent === "List moved to Followed."`)
	check("Move")

	if got := b.path(); got != path+"?p=2" {
		t.Errorf("after Move, page is %q, want %q", got, path+"?p=2")
	}

	b.click(".toast button")
	b.wait(`document.querySelector(".toast p")?.textContent === "List moved to Subscribed."`)
	check("Undo")

	b.setScriptsDisabled(true)
	b.open(path + "?p=2")
	b.followTo(channelForm(id, "tier"), path+"?moved="+id+"&p=2")
	check("Move without JavaScript")
	b.followTo(".toast button", path+"?moved="+id+"&p=2")
	check("Undo without JavaScript")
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

func inView(b *browser, sel string) bool {
	b.t.Helper()
	return eval[bool](b, fmt.Sprintf(`(r => r.top >= 0 && r.left >= 0 && r.right <= innerWidth && r.top < innerHeight)(document.querySelector(%q).getBoundingClientRect())`, sel))
}

func fullyInView(b *browser, sel string) bool {
	b.t.Helper()
	return inView(b, sel) && eval[bool](b, fmt.Sprintf(`document.querySelector(%q).getBoundingClientRect().bottom <= innerHeight`, sel))
}

func TestBrowserMenuNearBottom(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)
	b := newBrowser(t, srv)

	b.resize(390, 844)
	b.open("/channels")
	bottom := eval[float64](b, fmt.Sprintf(`document.querySelector(%q).getBoundingClientRect().bottom`, options(channelID)))

	b.resize(390, int64(bottom)+8)
	b.click(options(channelID))
	b.screenshot("menu")

	if !fullyInView(b, "#options-"+channelID) {
		t.Error("the menu of a channel at the bottom of the window opens partly out of view")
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

		b.open("/channels")

		for _, sel := range []string{"add", "options-" + channelID, "options-UClist00000000000000001"} {
			b.click(`[popovertarget="` + sel + `"]`)

			if !fullyInView(b, "#"+sel) {
				t.Errorf("at %d pixels wide, #%s opens partly out of view", width, sel)
			}

			eval[bool](b, `document.querySelector(":popover-open").hidePopover(); true`)
		}
	}
}

func markSeen(t *testing.T, srv *web.Server, id string) {
	t.Helper()

	if err := srv.Store.MarkSeen(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}
