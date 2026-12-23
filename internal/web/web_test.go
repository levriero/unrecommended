package web_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/levriero/unrecommended/internal/channelurl"
	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/web"
)

const (
	channelID   = "UC_BzFbxG2za3bp5NRRRXJSw"
	channelURL  = "https://www.youtube.com/channel/" + channelID
	channelName = "justforfunc: Programming in Go"

	newestVideo  = "1BL7yrV1BBQ"
	backlogVideo = "d5Ay3q4u3oE"
)

var newVideos = []string{newestVideo, "0c-1KJwSMCw", "7YPaozbYPDk"}

func readFile(t *testing.T, path string) []byte {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func openStore(t *testing.T) *store.Store {
	t.Helper()

	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	return s
}

func newServer(t *testing.T, dev bool) *web.Server {
	t.Helper()
	uploads, page := readFile(t, "../feed/testdata/uploads.xml"), readFile(t, "../feed/testdata/videos.html")
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/channel/"+channelID+"/videos" {
			w.Write(page)
			return
		}

		if r.URL.Query().Get("playlist_id") != "UULF"+strings.TrimPrefix(channelID, "UC") {
			http.NotFound(w, r)
			return
		}

		w.Write(uploads)
	}))
	t.Cleanup(feeds.Close)

	resolved, notFound := readFile(t, "testdata/resolve.json"), readFile(t, "testdata/notfound.json")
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

	return &web.Server{
		Store:    openStore(t),
		Feeds:    &feed.Client{Endpoint: feeds.URL, Attempts: 1, ChannelEndpoint: feeds.URL + "/channel/"},
		Resolver: &channelurl.Resolver{Endpoint: resolver.URL},
		Dev:      dev,
	}
}

func addVideos(t *testing.T, srv *web.Server, id, name string, tier store.Tier, n int) []string {
	t.Helper()

	f := &feed.Feed{ChannelID: id, ChannelName: name}
	ids := make([]string, 0, n)

	for i := range n {
		v := feed.Video{
			ID:        fmt.Sprintf("%.4s-%06d", strings.TrimPrefix(id, "UC"), i),
			Title:     fmt.Sprintf("%s video %d", name, i),
			Published: time.Now().Add(-time.Duration(i+1) * time.Hour),
		}
		f.Videos = append(f.Videos, v)
		ids = append(ids, v.ID)
	}

	if _, err := srv.Store.AddChannel(t.Context(), f, tier, n); err != nil {
		t.Fatal(err)
	}

	return ids
}

var cardID = regexp.MustCompile(`<li class="card" id="video-([^"]+)"`)

func listed(body string) []string {
	ids := []string{}
	for _, m := range cardID.FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
	}

	return ids
}

type response struct {
	status   int
	location string
	body     string
}

func do(t *testing.T, srv *web.Server, method, target string, form url.Values) response {
	t.Helper()

	if strings.HasPrefix(target, "/") {
		target = "http://localhost:8080" + target
	}

	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}

	req := httptest.NewRequestWithContext(t.Context(), method, target, body)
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
	if want := "/channels?added=" + channelID; resp.status != http.StatusSeeOther || resp.location != want {
		t.Fatalf("POST /channels = %d to %q, want 303 to %q\n%s", resp.status, resp.location, want, resp.body)
	}

	if resp := do(t, srv, http.MethodGet, "/channels", nil); !strings.Contains(resp.body, channelName) {
		t.Errorf("GET /channels doesn't list %q\n%s", channelName, resp.body)
	}

	resp = do(t, srv, http.MethodGet, "/", nil)
	if got := listed(resp.body); !slices.Equal(got, newVideos) {
		t.Errorf("GET / lists %q, want the 3 newest videos in the feed when the channel was added, %q", got, newVideos)
	}

	for _, want := range []string{">12:53</span>", `src="https://yt3.googleusercontent.com/`} {
		if !strings.Contains(resp.body, want) {
			t.Errorf("GET / after adding a channel doesn't contain %q\n%s", want, resp.body)
		}
	}
}

func TestAddChannelWithoutDetails(t *testing.T) {
	srv := newServer(t, false)
	srv.Feeds.ChannelEndpoint = srv.Feeds.Endpoint + "/missing/"

	if resp := addChannel(t, srv, channelURL, store.Subscribed); resp.status != http.StatusSeeOther {
		t.Fatalf("POST /channels = %d, want 303 although the channel's page is missing\n%s", resp.status, resp.body)
	}

	resp := do(t, srv, http.MethodGet, "/", nil)
	if got := listed(resp.body); !slices.Equal(got, newVideos) || strings.Contains(resp.body, `class="length"`) {
		t.Errorf("GET / lists %q, want %q without lengths\n%s", got, newVideos, resp.body)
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
	if !strings.Contains(resp.body, backlogVideo) {
		t.Errorf("in dev mode, GET / doesn't list %s\n%s", backlogVideo, resp.body)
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
	srv.Feeds = &feed.Client{Endpoint: feeds.URL, Attempts: 1, ChannelEndpoint: feeds.URL}

	resp := addChannel(t, srv, channelURL+"/videos", store.Followed)
	if resp.status != http.StatusConflict || !strings.Contains(resp.body, channelName) {
		t.Errorf("adding a channel twice = %d, want 409 with a page naming %q\n%s", resp.status, channelName, resp.body)
	}
}

func TestWatch(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := do(t, srv, http.MethodGet, "/watch/"+newestVideo, nil)
	if want := "https://www.youtube-nocookie.com/embed/" + newestVideo; resp.status != http.StatusOK || !strings.Contains(resp.body, want) {
		t.Errorf("GET /watch = %d, want 200 with an embed of %q\n%s", resp.status, want, resp.body)
	}

	if got := listed(resp.body); len(got) != 7 || slices.Contains(got, newestVideo) || got[0] != newVideos[1] {
		t.Errorf("GET /watch lists %q, want the channel's 7 latest other videos", got)
	}

	latest := listed(do(t, srv, http.MethodGet, "/channels/"+channelID, nil).body)[:7]
	if got := listed(do(t, srv, http.MethodGet, "/watch/-XSlev-d7UY", nil).body); !slices.Equal(got, latest) {
		t.Errorf("GET /watch of an old video lists %q, want the channel's 7 latest, %q", got, latest)
	}

	if resp := do(t, srv, http.MethodGet, "/", nil); !slices.Contains(listed(resp.body), newestVideo) {
		t.Errorf("GET / doesn't list %s after a GET of its Watch page", newestVideo)
	}
}

func TestMarkSeenAndUnseen(t *testing.T) {
	for _, tt := range []struct {
		tier store.Tier
		list string
	}{
		{store.Subscribed, "/"},
		{store.Followed, "/followed"},
	} {
		t.Run(string(tt.tier), func(t *testing.T) {
			srv := newServer(t, false)
			addChannel(t, srv, channelURL, tt.tier)

			check := func(when string, unseen, seen []string) {
				t.Helper()

				if got := listed(do(t, srv, http.MethodGet, tt.list, nil).body); !slices.Equal(got, unseen) {
					t.Errorf("%s, GET %s lists %q, want %q", when, tt.list, got, unseen)
				}

				if got := listed(do(t, srv, http.MethodGet, "/history", nil).body); !slices.Equal(got, seen) {
					t.Errorf("%s, GET /history lists %q, want %q", when, got, seen)
				}
			}
			check("at first", newVideos, []string{})

			resp := do(t, srv, http.MethodPost, "/videos/"+newestVideo+"/seen", url.Values{"return": {tt.list}})
			if resp.status != http.StatusSeeOther || resp.location != tt.list {
				t.Fatalf("POST seen = %d to %q, want 303 to %s", resp.status, resp.location, tt.list)
			}

			check("after marking a video seen", newVideos[1:], []string{newestVideo})

			resp = do(t, srv, http.MethodPost, "/videos/"+newestVideo+"/unseen", url.Values{"return": {"/history"}})
			if resp.status != http.StatusSeeOther || resp.location != "/history" {
				t.Fatalf("POST unseen = %d to %q, want 303 to /history", resp.status, resp.location)
			}

			check("after marking it unseen", newVideos, []string{})
		})
	}
}

func TestMarkSeenFromScript(t *testing.T) {
	for _, tt := range []struct {
		site string
		want int
	}{
		{"same-origin", http.StatusOK},
		{"cross-site", http.StatusForbidden},
	} {
		t.Run(tt.site, func(t *testing.T) {
			srv := newServer(t, false)
			addChannel(t, srv, channelURL, store.Subscribed)

			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost:8080/videos/"+newestVideo+"/seen", nil)
			req.Header.Set("Accept", "application/json")
			req.Header.Set("Sec-Fetch-Site", tt.site)

			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Fatalf("POST seen = %d, want %d", rec.Code, tt.want)
			}

			if rec.Code == http.StatusOK {
				var got map[string]int
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !maps.Equal(got, map[string]int{"subscribed": 2, "followed": 0}) {
					t.Errorf("POST seen replied %s (%v), want 2 subscribed and 0 followed", rec.Body, err)
				}
			}

			v, err := srv.Store.Video(t.Context(), newestVideo)
			if err != nil || v.Seen() != (tt.want == http.StatusOK) {
				t.Errorf("after the POST, Video() is seen: %t, err = %v", v.Seen(), err)
			}
		})
	}
}

func TestReturnsOnlyToThisSite(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	for _, tt := range []struct{ target, want string }{
		{"/followed?p=2&since=1#video-x", "/followed?p=2&since=1#video-x"},
		{"", "/"},
		{"history", "/"},
		{"https://evil.example/", "/"},
		{"//evil.example/", "/"},
		{"///evil.example/", "/"},
		{"/\t/evil.example/", "/"},
		{`/\evil.example/`, "/%5Cevil.example/"},
		{"javascript:alert(1)", "/"},
	} {
		resp := do(t, srv, http.MethodPost, "/videos/"+newestVideo+"/seen", url.Values{"return": {tt.target}})
		if resp.status != http.StatusSeeOther || resp.location != tt.want {
			t.Errorf("POST seen with return %q = %d to %q, want 303 to %q", tt.target, resp.status, resp.location, tt.want)
		}
	}
}

func TestHistoryPages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &web.Server{Store: openStore(t)}
		ids := addVideos(t, srv, "UCpages0000000000000001", "Pages", store.Followed, 73)
		unwatched, seen := ids[0], ids[1:]

		for _, id := range slices.Backward(seen) {
			if err := srv.Store.MarkSeen(t.Context(), id); err != nil {
				t.Fatal(err)
			}

			time.Sleep(time.Minute)
		}

		open := func(path, position string, want []string) string {
			t.Helper()

			body := do(t, srv, http.MethodGet, path, nil).body
			if got := listed(body); !slices.Equal(got, want) {
				t.Errorf("GET %s lists %q, want %q", path, got, want)
			}

			if !strings.Contains(body, position) {
				t.Errorf("GET %s doesn't say %q", path, position)
			}

			return body
		}
		link := func(body, label string) string {
			t.Helper()

			m := regexp.MustCompile(`href="([^"]+)" aria-label="` + label + `"`).FindStringSubmatch(body)
			if m == nil {
				t.Fatalf("History has no link to %s\n%s", label, body)
			}

			return html.UnescapeString(m[1])
		}
		markUnseen := func(ids []string) {
			t.Helper()

			for _, id := range ids {
				if err := srv.Store.MarkUnseen(t.Context(), id); err != nil {
					t.Fatal(err)
				}
			}
		}

		first := open("/history", "Page 1 of 3", seen[:24])
		last := open(link(first, "Page 3"), "Page 3 of 3", seen[48:])

		markUnseen(seen[48:53])

		if err := srv.Store.MarkSeen(t.Context(), unwatched); err != nil {
			t.Fatal(err)
		}

		open(link(last, "Previous page"), "Page 2 of 3", seen[24:48])
		open(link(last, "Page 2"), "Page 2 of 3", seen[24:48])

		markUnseen(seen[:5])
		open(link(first, "Next page"), "Page 2 of 3", seen[24:48])
		open(link(first, "Page 2"), "Page 2 of 3", seen[24:48])

		if resp := do(t, srv, http.MethodGet, "/history?p=9223372036854775000&after=1.x", nil); resp.status != http.StatusOK {
			t.Errorf("GET /history with a huge page number = %d, want 200", resp.status)
		}
	})
}

func TestPages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &web.Server{Store: openStore(t)}
		ids := addVideos(t, srv, "UCpages0000000000000001", "Pages", store.Followed, 60)
		next := regexp.MustCompile(`href="([^"]+)" aria-label="Next page"`)

		first := do(t, srv, http.MethodGet, "/followed", nil).body
		if got := listed(first); !slices.Equal(got, ids[:24]) {
			t.Errorf("GET /followed lists %q, want the newest 24", got)
		}

		time.Sleep(time.Minute)

		for _, id := range ids[:5] {
			if err := srv.Store.MarkSeen(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		}

		m := next.FindStringSubmatch(first)
		if m == nil {
			t.Fatalf("GET /followed doesn't link to the next page\n%s", first)
		}

		second := do(t, srv, http.MethodGet, html.UnescapeString(m[1]), nil).body
		if got := listed(second); !slices.Equal(got, ids[24:48]) {
			t.Errorf("after seeing videos on page 1, page 2 lists %q, want the videos that followed page 1, %q", got, ids[24:48])
		}

		if !strings.Contains(second, "Page 2 of 3") {
			t.Errorf("page 2 doesn't say it is page 2 of 3\n%s", second)
		}

		time.Sleep(time.Minute)

		if got := listed(do(t, srv, http.MethodGet, "/followed", nil).body); !slices.Equal(got, ids[5:29]) {
			t.Errorf("opened again, GET /followed lists %q, want the 24 newest unseen, %q", got, ids[5:29])
		}

		for _, id := range ids[24:48] {
			if err := srv.Store.MarkSeen(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		}

		if body := do(t, srv, http.MethodGet, html.UnescapeString(m[1]), nil).body; !strings.Contains(body, "everything on this page") || !next.MatchString(body) {
			t.Errorf("a page whose videos are all seen doesn't say so and lead to the next page\n%s", body)
		}
	})
}

func setTier(t *testing.T, srv *web.Server, id string, tier store.Tier) response {
	t.Helper()
	return do(t, srv, http.MethodPost, "/channels/"+id+"/tier", url.Values{"tier": {string(tier)}})
}

func channelTier(t *testing.T, srv *web.Server, id string) store.Tier {
	t.Helper()

	c, err := srv.Store.Channel(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}

	return c.Tier
}

func TestSetTier(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := setTier(t, srv, channelID, store.Followed)
	if want := "/channels?moved=" + channelID; resp.status != http.StatusSeeOther || resp.location != want {
		t.Fatalf("POST tier = %d to %q, want 303 to %q\n%s", resp.status, resp.location, want, resp.body)
	}

	if got := channelTier(t, srv, channelID); got != store.Followed {
		t.Errorf("after moving the channel to Followed, its tier is %q", got)
	}

	for path, want := range map[string]bool{"/": false, "/followed": true} {
		if got := slices.Contains(listed(do(t, srv, http.MethodGet, path, nil).body), newestVideo); got != want {
			t.Errorf("after moving the channel to Followed, GET %s lists its video: %t, want %t", path, got, want)
		}
	}

	page := "/channels/" + channelID

	resp = do(t, srv, http.MethodPost, page+"/tier", url.Values{"tier": {"subscribed"}, "return": {page}})
	if want := page + "?moved=" + channelID; resp.status != http.StatusSeeOther || resp.location != want {
		t.Errorf("POST tier from the channel's page = %d to %q, want 303 to %q", resp.status, resp.location, want)
	}
}

func TestSetTierRejectsInvalidTier(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	if resp := setTier(t, srv, channelID, "favourite"); resp.status != http.StatusBadRequest {
		t.Errorf("POST tier with an invalid tier = %d, want 400", resp.status)
	}

	if got := channelTier(t, srv, channelID); got != store.Subscribed {
		t.Errorf("after a rejected tier change, the channel's tier is %q, want subscribed", got)
	}
}

func TestRemoveAndRestoreChannel(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := do(t, srv, http.MethodPost, "/channels/"+channelID+"/remove", url.Values{})
	if want := "/channels?removed=" + channelID; resp.status != http.StatusSeeOther || resp.location != want {
		t.Fatalf("POST remove = %d to %q, want 303 to %q\n%s", resp.status, resp.location, want, resp.body)
	}

	if resp := do(t, srv, http.MethodGet, resp.location, nil); !strings.Contains(resp.body, "/channels/"+channelID+"/restore") {
		t.Errorf("the page after removing a channel doesn't offer to undo it\n%s", resp.body)
	}

	if resp := do(t, srv, http.MethodGet, "/channels", nil); strings.Contains(resp.body, channelID) {
		t.Errorf("GET /channels still lists %s after it was removed", channelID)
	}

	if got := listed(do(t, srv, http.MethodGet, "/", nil).body); len(got) != 0 {
		t.Errorf("GET / still lists %q after their channel was removed", got)
	}

	if resp := do(t, srv, http.MethodGet, "/watch/"+newestVideo, nil); resp.status != http.StatusNotFound {
		t.Errorf("GET /watch/%s after its channel was removed = %d, want 404", newestVideo, resp.status)
	}

	resp = do(t, srv, http.MethodPost, "/channels/"+channelID+"/remove", url.Values{})
	if want := "/channels?removed=" + channelID; resp.status != http.StatusSeeOther || resp.location != want {
		t.Errorf("second POST remove = %d to %q, want 303 to %q", resp.status, resp.location, want)
	}

	for _, attempt := range []string{"first", "second"} {
		resp := do(t, srv, http.MethodPost, "/channels/"+channelID+"/restore", url.Values{})
		if resp.status != http.StatusSeeOther || resp.location != "/channels" {
			t.Fatalf("%s POST restore = %d to %q, want 303 to /channels", attempt, resp.status, resp.location)
		}
	}

	if got := listed(do(t, srv, http.MethodGet, "/", nil).body); !slices.Contains(got, newestVideo) {
		t.Errorf("after restoring the channel, GET / lists %q, want its videos", got)
	}
}

func TestNotFound(t *testing.T) {
	srv := newServer(t, false)
	for _, tt := range []struct{ method, target string }{
		{http.MethodGet, "/watch/nope"},
		{http.MethodPost, "/videos/nope/seen"},
		{http.MethodPost, "/videos/nope/unseen"},
		{http.MethodPost, "/channels/UCnope/tier"},
		{http.MethodPost, "/channels/UCnope/remove"},
		{http.MethodPost, "/channels/UCnope/restore"},
		{http.MethodGet, "/channels/UCnope"},
		{http.MethodGet, "/nope"},
	} {
		if resp := do(t, srv, tt.method, tt.target, url.Values{"tier": {"followed"}}); resp.status != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", tt.method, tt.target, resp.status)
		}
	}
}

func TestChannelLinks(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	page := `href="/channels/` + channelID + `"`

	for _, path := range []string{"/", "/channels"} {
		if resp := do(t, srv, http.MethodGet, path, nil); !strings.Contains(resp.body, page) {
			t.Errorf("GET %s doesn't link to the channel's page\n%s", path, resp.body)
		}
	}

	youtube := `href="` + channelURL + `"`
	if resp := do(t, srv, http.MethodGet, "/channels", nil); !strings.Contains(resp.body, youtube) {
		t.Errorf("GET /channels doesn't link to the channel on YouTube\n%s", resp.body)
	}
}

func TestChannelPage(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Followed)

	path := "/channels/" + channelID

	resp := do(t, srv, http.MethodGet, path, nil)
	if resp.status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200\n%s", path, resp.status, resp.body)
	}

	if got := listed(resp.body); len(got) != 15 {
		t.Errorf("GET %s lists %d videos, want all 15, seen or not", path, len(got))
	}

	for _, want := range []string{
		html.EscapeString(channelName),
		`href="` + channelURL + `"`,
		"/videos/" + newestVideo + "/seen",
		"/videos/" + backlogVideo + "/unseen",
	} {
		if !strings.Contains(resp.body, want) {
			t.Errorf("GET %s doesn't contain %q\n%s", path, want, resp.body)
		}
	}
}

func TestChannelsPage(t *testing.T) {
	srv := newServer(t, false)
	ids := addVideos(t, srv, "UCaaaa00000000000000001", "First", store.Followed, 5)
	addVideos(t, srv, "UCbbbb00000000000000001", "Second", store.Subscribed, 2)
	markSeen(t, srv, ids[0])

	if err := srv.Store.RecordFetchError(t.Context(), "UCaaaa00000000000000001", errors.New("GET feed: 500 Internal Server Error")); err != nil {
		t.Fatal(err)
	}

	resp := do(t, srv, http.MethodGet, "/channels", nil)

	subscribed, followed, ok := strings.Cut(resp.body, "<h2>Followed")
	if !ok {
		t.Fatalf("GET /channels has no Followed section\n%s", resp.body)
	}

	for _, tt := range []struct {
		section, body string
		want          []string
		other         string
	}{
		{"Subscribed", subscribed, []string{"Second", "2 unseen"}, "First"},
		{"Followed", followed, []string{"First", "4 unseen", "Not updating"}, "Second"},
	} {
		for _, want := range tt.want {
			if !strings.Contains(tt.body, want) {
				t.Errorf("%s on Channels doesn't contain %q\n%s", tt.section, want, tt.body)
			}
		}

		if strings.Contains(tt.body, tt.other) {
			t.Errorf("%s on Channels lists %q, a channel of the other tier", tt.section, tt.other)
		}
	}
}

func TestChannelsPageSaysWhenChecked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &web.Server{Store: openStore(t)}

		check := func(when, want string) {
			t.Helper()

			body := do(t, srv, http.MethodGet, "/channels", nil).body
			_, head, _ := strings.Cut(body, "<h1>Channels</h1>")
			head, _, _ = strings.Cut(head, "</div>")

			if got := strings.TrimSpace(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(head, "")); got != want {
				t.Errorf("%s, Channels says %q, want %q", when, got, want)
			}
		}
		fail := func(id string) {
			t.Helper()

			if err := srv.Store.RecordFetchError(t.Context(), id, errors.New("GET feed: 500 Internal Server Error")); err != nil {
				t.Fatal(err)
			}
		}

		addVideos(t, srv, "UCaaaa00000000000000001", "First", store.Followed, 1)
		time.Sleep(2 * time.Hour)
		addVideos(t, srv, "UCbbbb00000000000000001", "Second", store.Subscribed, 1)
		check("with one channel checked and one waiting", "Checked 2 hours ago")
		fail("UCaaaa00000000000000001")
		check("with one channel failing", "Checked just now · 1 not updating")
		fail("UCbbbb00000000000000001")
		check("with every channel failing", "2 not updating")
	})
}

func TestFetchErrorIsShown(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	if err := srv.Store.RecordFetchError(t.Context(), channelID, errors.New("GET feed: 500 Internal Server Error")); err != nil {
		t.Fatal(err)
	}

	for path, want := range map[string]string{
		"/channels":              "Not updating",
		"/channels/" + channelID: "500 Internal Server Error",
	} {
		resp := do(t, srv, http.MethodGet, path, nil)
		if resp.status != http.StatusOK || !strings.Contains(resp.body, want) {
			t.Errorf("GET %s = %d, want 200 with %q\n%s", path, resp.status, want, resp.body)
		}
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

func TestStylesheet(t *testing.T) {
	srv := newServer(t, false)
	get := func(target string, header http.Header) *httptest.ResponseRecorder {
		t.Helper()

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost:8080"+target, nil)
		maps.Copy(req.Header, header)

		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		return rec
	}

	m := regexp.MustCompile(`<link rel="stylesheet" href="(/static/style\.css\?v=[^"]+)">`).FindStringSubmatch(get("/", nil).Body.String())
	if m == nil {
		t.Fatal("home page doesn't link a versioned /static/style.css")
	}

	href := html.UnescapeString(m[1])

	rec := get(href, nil)
	if ct := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || !strings.HasPrefix(ct, "text/css") {
		t.Fatalf("GET %s = %d with Content-Type %q, want 200 with text/css", href, rec.Code, ct)
	}

	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("GET %s has Cache-Control %q, want an immutable response", href, cc)
	}

	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Errorf("GET %s has no ETag", href)
	}

	for _, target := range []string{"/static/style.css", "/static/style.css?v=old"} {
		if cc := get(target, nil).Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET %s has Cache-Control %q, want no-cache", target, cc)
		}
	}

	if rec := get("/static/style.css", http.Header{"If-None-Match": {etag}}); rec.Code != http.StatusNotModified {
		t.Errorf("GET /static/style.css with the current ETag = %d, want 304", rec.Code)
	}

	for _, target := range []string{"/static/", "/static/nope.css"} {
		if rec := get(target, nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
}
