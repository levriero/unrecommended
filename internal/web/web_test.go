package web_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/levriero/unrecommended/internal/channelurl"
	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/web"
)

const (
	// channelID is the ID of the channel whose feed is saved in
	// testdata/uploads.xml, and channelURL is that channel's URL.
	channelID   = "UC_BzFbxG2za3bp5NRRRXJSw"
	channelURL  = "https://www.youtube.com/channel/" + channelID
	channelName = "justforfunc: Programming in Go"

	// newestVideo is the first entry in testdata/uploads.xml.
	newestVideo = "1BL7yrV1BBQ"
)

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newServer returns a web.Server whose feed client reads testdata/uploads.xml
// for channelID and gets a 404 for every other channel, and whose resolver
// knows only the handle @justforfunc, as captured in testdata/resolve.json.
func newServer(t *testing.T, dev bool) *web.Server {
	t.Helper()
	uploads := readTestdata(t, "uploads.xml")
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("playlist_id") != "UULF"+strings.TrimPrefix(channelID, "UC") {
			http.NotFound(w, r)
			return
		}
		w.Write(uploads)
	}))
	t.Cleanup(feeds.Close)

	resolved, notFound := readTestdata(t, "resolve.json"), readTestdata(t, "notfound.json")
	resolver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"https://www.youtube.com/@justforfunc"`) {
			w.WriteHeader(http.StatusNotFound)
			w.Write(notFound)
			return
		}
		w.Write(resolved)
	}))
	t.Cleanup(resolver.Close)

	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })

	return &web.Server{
		Store:    s,
		Feeds:    &feed.Client{Endpoint: feeds.URL, Attempts: 1},
		Resolver: &channelurl.Resolver{Endpoint: resolver.URL},
		Dev:      dev,
	}
}

type response struct {
	status   int
	location string
	body     string
}

// do sends a request for target to srv's handler and returns the response. If
// target is only a path, do sends the request to localhost.
func do(t *testing.T, srv *web.Server, method, target string, form url.Values) response {
	t.Helper()
	if strings.HasPrefix(target, "/") {
		target = "http://localhost:8080" + target
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return response{rec.Code, rec.Header().Get("Location"), rec.Body.String()}
}

func addChannel(t *testing.T, srv *web.Server, rawURL string, tier store.Tier) response {
	t.Helper()
	return do(t, srv, http.MethodPost, "/channels", url.Values{"url": {rawURL}, "tier": {string(tier)}})
}

func TestAddChannel(t *testing.T) {
	srv := newServer(t, false)

	resp := addChannel(t, srv, channelURL, store.Subscribed)
	if resp.status != http.StatusSeeOther || resp.location != "/channels" {
		t.Fatalf("POST /channels = %d to %q, want 303 to /channels\n%s", resp.status, resp.location, resp.body)
	}

	if resp := do(t, srv, http.MethodGet, "/channels", nil); !strings.Contains(resp.body, channelName) {
		t.Errorf("GET /channels doesn't list %q\n%s", channelName, resp.body)
	}
	if resp := do(t, srv, http.MethodGet, "/", nil); strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / lists %s, which was in the feed when the channel was added", newestVideo)
	}
}

func TestAddChannelByHandle(t *testing.T) {
	srv := newServer(t, false)

	resp := addChannel(t, srv, "https://www.youtube.com/@justforfunc", store.Subscribed)
	if resp.status != http.StatusSeeOther {
		t.Fatalf("POST /channels with a handle URL = %d, want 303\n%s", resp.status, resp.body)
	}
	if resp := do(t, srv, http.MethodGet, "/channels", nil); !strings.Contains(resp.body, channelName) {
		t.Errorf("GET /channels doesn't list %q\n%s", channelName, resp.body)
	}
}

func TestAddChannelInDevModeShowsExistingVideos(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := do(t, srv, http.MethodGet, "/", nil)
	if !strings.Contains(resp.body, newestVideo) {
		t.Errorf("in dev mode, GET / doesn't list %s\n%s", newestVideo, resp.body)
	}
}

func TestAddChannelRejects(t *testing.T) {
	tests := []struct {
		name       string
		url        string
		wantStatus int
		wantText   string
	}{
		{"unknown handle", "https://www.youtube.com/@nobody", http.StatusBadRequest, "youtube.com/@"},
		{"other site", "https://example.com/channel/" + channelID, http.StatusBadRequest, "youtube.com/@"},
		{"bad channel ID", "https://www.youtube.com/channel/UCnope", http.StatusBadRequest, "youtube.com/@"},
		{"failing feed", "https://www.youtube.com/channel/UCxxxxxxxxxxxxxxxxxxxxxx", http.StatusBadGateway, "404"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newServer(t, false)
			resp := addChannel(t, srv, tt.url, store.Subscribed)
			if resp.status != tt.wantStatus || !strings.Contains(resp.body, tt.wantText) {
				t.Errorf("POST /channels with %q = %d, want %d with a page that mentions %q\n%s",
					tt.url, resp.status, tt.wantStatus, tt.wantText, resp.body)
			}
		})
	}
}

func TestAddChannelDuplicate(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("fetched %s for a channel that was already added", r.URL)
		http.NotFound(w, r)
	}))
	t.Cleanup(feeds.Close)
	srv.Feeds = &feed.Client{Endpoint: feeds.URL, Attempts: 1}

	resp := addChannel(t, srv, channelURL+"/videos", store.Followed)
	if resp.status != http.StatusConflict || !strings.Contains(resp.body, channelName) {
		t.Errorf("adding a channel twice = %d, want 409 with a page naming %q\n%s", resp.status, channelName, resp.body)
	}
}

func TestOpenVideo(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := do(t, srv, http.MethodPost, "/videos/"+newestVideo+"/open", url.Values{})
	if want := "/watch/" + newestVideo; resp.status != http.StatusSeeOther || resp.location != want {
		t.Fatalf("POST open = %d to %q, want 303 to %q", resp.status, resp.location, want)
	}
	if resp := do(t, srv, http.MethodGet, "/", nil); strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / still lists %s after it was opened", newestVideo)
	}

	resp = do(t, srv, http.MethodGet, "/watch/"+newestVideo, nil)
	if want := "https://www.youtube-nocookie.com/embed/" + newestVideo; resp.status != http.StatusOK || !strings.Contains(resp.body, want) {
		t.Errorf("GET /watch = %d, want 200 with an embed of %q\n%s", resp.status, want, resp.body)
	}
}

func TestWatchDoesNotMarkSeen(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	do(t, srv, http.MethodGet, "/watch/"+newestVideo, nil)
	if resp := do(t, srv, http.MethodGet, "/", nil); !strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / doesn't list %s after its Watch page was loaded", newestVideo)
	}
}

func TestNotFound(t *testing.T) {
	srv := newServer(t, false)
	for _, tt := range []struct{ method, target string }{
		{http.MethodGet, "/watch/nope"},
		{http.MethodPost, "/videos/nope/open"},
		{http.MethodGet, "/nope"},
	} {
		if resp := do(t, srv, tt.method, tt.target, url.Values{}); resp.status != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", tt.method, tt.target, resp.status)
		}
	}
}

func TestChannelsShowsFetchError(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)
	if err := srv.Store.RecordFetchError(t.Context(), channelID, errors.New("GET feed: 500 Internal Server Error")); err != nil {
		t.Fatal(err)
	}

	resp := do(t, srv, http.MethodGet, "/channels", nil)
	if resp.status != http.StatusOK || !strings.Contains(resp.body, "500 Internal Server Error") {
		t.Errorf("GET /channels = %d, want 200 with the channel's error\n%s", resp.status, resp.body)
	}
}

func TestHostCheck(t *testing.T) {
	tests := []struct {
		target     string
		wantStatus int
	}{
		{"http://localhost:8080/", http.StatusOK},
		{"http://app.localhost/", http.StatusOK},
		{"http://192.168.1.10:8080/channels", http.StatusOK},
		{"http://[::1]:8080/", http.StatusOK},
		{"http://[fe80::1%25en0]:8080/", http.StatusOK},
		{"http://unrecommended.lan:8080/", http.StatusBadRequest},
		{"http://evil.example:8080/", http.StatusBadRequest},
		{"http://localhost.evil.example/", http.StatusBadRequest},
	}
	srv := newServer(t, false)
	for _, tt := range tests {
		if resp := do(t, srv, http.MethodGet, tt.target, nil); resp.status != tt.wantStatus {
			t.Errorf("GET %s = %d, want %d", tt.target, resp.status, tt.wantStatus)
		}
	}
}

func TestAllowedHosts(t *testing.T) {
	srv := newServer(t, false)
	srv.AllowedHosts = []string{"unrecommended.lan"}
	for _, tt := range []struct {
		target     string
		wantStatus int
	}{
		{"http://unrecommended.lan/", http.StatusOK},
		{"http://Unrecommended.LAN:8080/", http.StatusOK},
		{"http://192.168.1.10:8080/", http.StatusOK},
		{"http://unrecommended.lan.evil.example/", http.StatusBadRequest},
		{"http://evil.example:8080/", http.StatusBadRequest},
	} {
		if resp := do(t, srv, http.MethodGet, tt.target, nil); resp.status != tt.wantStatus {
			t.Errorf("GET %s = %d, want %d", tt.target, resp.status, tt.wantStatus)
		}
	}
	resp := do(t, srv, http.MethodPost, "http://evil.example:8080/channels", url.Values{"url": {channelURL}, "tier": {"subscribed"}})
	if resp.status != http.StatusBadRequest {
		t.Errorf("POST /channels for another host = %d, want 400", resp.status)
	}
}
