package web_test

import (
	"errors"
	"html"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/web"
	"github.com/levriero/unrecommended/internal/youtube"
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

func newServer(t *testing.T, dev bool) *web.Server {
	t.Helper()
	uploads := readFile(t, "../feed/testdata/uploads.xml")
	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("playlist_id") != "UULF"+strings.TrimPrefix(channelID, "UC") {
			http.NotFound(w, r)
			return
		}

		w.Write(uploads)
	}))
	t.Cleanup(feeds.Close)

	resolved, notFound := readFile(t, "testdata/resolve.json"), readFile(t, "testdata/notfound.json")
	player, browse := readFile(t, "../youtube/testdata/player.json"), readFile(t, "../youtube/testdata/browse.json")
	api := http.NewServeMux()
	api.HandleFunc("POST /player", func(w http.ResponseWriter, _ *http.Request) { w.Write(player) })
	api.HandleFunc("POST /browse", func(w http.ResponseWriter, _ *http.Request) { w.Write(browse) })
	api.HandleFunc("POST /navigation/resolve_url", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"https://www.youtube.com/@justforfunc"`) {
			w.WriteHeader(http.StatusNotFound)
			w.Write(notFound)

			return
		}

		w.Write(resolved)
	})

	yt := httptest.NewServer(api)
	t.Cleanup(yt.Close)

	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	return &web.Server{
		Store:   s,
		Feeds:   &feed.Client{Endpoint: feeds.URL, Attempts: 1},
		YouTube: &youtube.Client{Endpoint: yt.URL},
		Dev:     dev,
	}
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
	for _, id := range newVideos {
		if !strings.Contains(resp.body, "/videos/"+id+"/open") {
			t.Errorf("GET / doesn't list %s, one of the 3 newest videos in the feed when the channel was added", id)
		}
	}

	if strings.Contains(resp.body, backlogVideo) {
		t.Errorf("GET / lists %s, which is older than the 3 newest videos in the feed when the channel was added", backlogVideo)
	}

	for _, want := range []string{">12:53</span>", `src="https://yt3.googleusercontent.com/`} {
		if !strings.Contains(resp.body, want) {
			t.Errorf("GET / after adding a channel doesn't contain %q\n%s", want, resp.body)
		}
	}
}

func TestAddChannelWithoutDetails(t *testing.T) {
	srv := newServer(t, false)
	srv.YouTube.Endpoint += "/missing"

	if resp := addChannel(t, srv, "https://www.youtube.com/channel/"+channelID, store.Subscribed); resp.status != http.StatusSeeOther {
		t.Fatalf("POST /channels = %d, want 303 although YouTube gives no details\n%s", resp.status, resp.body)
	}

	resp := do(t, srv, http.MethodGet, "/", nil)
	if !strings.Contains(resp.body, "/videos/"+newestVideo+"/open") {
		t.Errorf("GET / doesn't list %s\n%s", newestVideo, resp.body)
	}

	if strings.Contains(resp.body, `class="length"`) || strings.Contains(resp.body, `class="picture"`) {
		t.Errorf("GET / shows a length or picture that YouTube didn't give\n%s", resp.body)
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

func TestDismissAndMarkUnseen(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := do(t, srv, http.MethodPost, "/videos/"+newestVideo+"/dismiss", url.Values{})
	if resp.status != http.StatusSeeOther || resp.location != "/" {
		t.Fatalf("POST dismiss = %d to %q, want 303 to /", resp.status, resp.location)
	}

	if resp := do(t, srv, http.MethodGet, "/", nil); strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / still lists %s after it was dismissed", newestVideo)
	}

	if resp := do(t, srv, http.MethodGet, "/seen", nil); resp.status != http.StatusOK || !strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET /seen = %d, want 200 listing dismissed video %s\n%s", resp.status, newestVideo, resp.body)
	}

	resp = do(t, srv, http.MethodPost, "/videos/"+newestVideo+"/unseen", url.Values{})
	if resp.status != http.StatusSeeOther || resp.location != "/seen" {
		t.Fatalf("POST unseen = %d to %q, want 303 to /seen", resp.status, resp.location)
	}

	if resp := do(t, srv, http.MethodGet, "/", nil); !strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / doesn't list %s after it was marked unseen", newestVideo)
	}

	if resp := do(t, srv, http.MethodGet, "/seen", nil); strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET /seen still lists %s after it was marked unseen", newestVideo)
	}
}

func TestRecentlySeenListsOpenedVideos(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	do(t, srv, http.MethodPost, "/videos/"+newestVideo+"/open", url.Values{})

	if resp := do(t, srv, http.MethodGet, "/seen", nil); !strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET /seen doesn't list opened video %s\n%s", newestVideo, resp.body)
	}
}

func TestRecentlySeenOmitsBacklog(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := do(t, srv, http.MethodGet, "/seen", nil)
	if resp.status != http.StatusOK {
		t.Fatalf("GET /seen = %d, want 200\n%s", resp.status, resp.body)
	}

	if strings.Contains(resp.body, backlogVideo) {
		t.Errorf("GET /seen lists %s, which was in the feed when the channel was added", backlogVideo)
	}
}

func TestDismissEnhancedResponse(t *testing.T) {
	for _, tc := range []struct {
		mode, site string
		status     int
	}{
		{"empty", "same-origin", http.StatusNoContent},
		{"card", "same-origin", http.StatusOK},
		{"empty", "cross-site", http.StatusForbidden},
	} {
		t.Run(tc.mode+"/"+tc.site, func(t *testing.T) {
			srv := newServer(t, false)
			addChannel(t, srv, channelURL, store.Subscribed)

			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost:8080/videos/"+newestVideo+"/dismiss", nil)
			req.Header.Set("X-Unrecommended-Response", tc.mode)
			req.Header.Set("Sec-Fetch-Site", tc.site)

			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if rec.Code != tc.status || rec.Header().Get("Location") != "" {
				t.Fatalf("enhanced POST = %d to %q, want %d without a redirect", rec.Code, rec.Header().Get("Location"), tc.status)
			}

			if tc.status == http.StatusNoContent && rec.Body.Len() != 0 {
				t.Errorf("empty response contained %q", rec.Body.String())
			}

			if tc.status == http.StatusOK && !strings.Contains(rec.Body.String(), "/videos/"+newestVideo+"/unseen") {
				t.Errorf("card response doesn't offer Mark unseen: %s", rec.Body.String())
			}

			v, err := srv.Store.Video(t.Context(), newestVideo)
			if err != nil || v.SeenAt.IsZero() != (tc.status == http.StatusForbidden) {
				t.Errorf("Video after POST: SeenAt = %v, err = %v", v.SeenAt, err)
			}
		})
	}
}

func TestDismissOnlyOnSubscriptions(t *testing.T) {
	tests := []struct {
		tier store.Tier
		want bool
	}{
		{store.Subscribed, true},
		{store.Followed, false},
	}
	for _, tt := range tests {
		t.Run(string(tt.tier), func(t *testing.T) {
			srv := newServer(t, false)
			addChannel(t, srv, channelURL, tt.tier)
			const id = "recent00001"

			f := &feed.Feed{ChannelID: channelID, Videos: []feed.Video{
				{ID: id, Title: "Recent", Published: time.Now().Add(-time.Hour)},
			}}
			if err := srv.Store.RecordFetch(t.Context(), f); err != nil {
				t.Fatal(err)
			}

			resp := do(t, srv, http.MethodGet, "/", nil)
			if !strings.Contains(resp.body, "/videos/"+id+"/open") {
				t.Fatalf("GET / with a %s channel doesn't list %s\n%s", tt.tier, id, resp.body)
			}

			if got := strings.Contains(resp.body, "/videos/"+id+"/dismiss"); got != tt.want {
				t.Errorf("GET / with a %s channel has a dismiss action for %s: %t, want %t\n%s", tt.tier, id, got, tt.want, resp.body)
			}
		})
	}
}

func TestRefusedSeenChanges(t *testing.T) {
	t.Run("dismiss followed video", func(t *testing.T) {
		srv := newServer(t, true)
		addChannel(t, srv, channelURL, store.Followed)

		resp := do(t, srv, http.MethodPost, "/videos/"+newestVideo+"/dismiss", url.Values{})
		if resp.status != http.StatusConflict {
			t.Errorf("POST dismiss of a followed video = %d, want 409", resp.status)
		}

		if resp := do(t, srv, http.MethodGet, "/seen", nil); strings.Contains(resp.body, newestVideo) {
			t.Errorf("GET /seen lists %s after a refused dismiss", newestVideo)
		}
	})

	for _, action := range []string{"dismiss", "unseen"} {
		t.Run(action+" backlog video", func(t *testing.T) {
			srv := newServer(t, false)
			addChannel(t, srv, channelURL, store.Subscribed)

			resp := do(t, srv, http.MethodPost, "/videos/"+backlogVideo+"/"+action, url.Values{})
			if resp.status != http.StatusConflict {
				t.Errorf("POST %s of a video that was in the feed when the channel was added = %d, want 409", action, resp.status)
			}

			if resp := do(t, srv, http.MethodGet, "/", nil); strings.Contains(resp.body, backlogVideo) {
				t.Errorf("GET / lists %s after a refused %s", backlogVideo, action)
			}

			if resp := do(t, srv, http.MethodGet, "/seen", nil); strings.Contains(resp.body, backlogVideo) {
				t.Errorf("GET /seen lists %s after a refused %s", backlogVideo, action)
			}
		})
	}
}

func TestOpenBacklogVideo(t *testing.T) {
	srv := newServer(t, false)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := do(t, srv, http.MethodPost, "/videos/"+backlogVideo+"/open", url.Values{})
	if want := "/watch/" + backlogVideo; resp.status != http.StatusSeeOther || resp.location != want {
		t.Fatalf("POST open of a video that was in the feed when the channel was added = %d to %q, want 303 to %q", resp.status, resp.location, want)
	}

	if resp := do(t, srv, http.MethodGet, "/seen", nil); strings.Contains(resp.body, backlogVideo) {
		t.Errorf("GET /seen lists %s, which was in the feed when the channel was added", backlogVideo)
	}

	if resp := do(t, srv, http.MethodPost, "/videos/"+backlogVideo+"/unseen", url.Values{}); resp.status != http.StatusConflict {
		t.Errorf("POST unseen after opening %s = %d, want 409", backlogVideo, resp.status)
	}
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

	if resp := do(t, srv, http.MethodGet, "/", nil); !strings.Contains(resp.body, newestVideo) {
		t.Fatalf("before the tier change, GET / doesn't list %s", newestVideo)
	}

	resp := setTier(t, srv, channelID, store.Followed)
	if resp.status != http.StatusSeeOther || resp.location != "/channels" {
		t.Fatalf("POST tier = %d to %q, want 303 to /channels\n%s", resp.status, resp.location, resp.body)
	}

	if got := channelTier(t, srv, channelID); got != store.Followed {
		t.Errorf("after moving the channel to Followed, its tier is %q", got)
	}
	if resp := do(t, srv, http.MethodGet, "/", nil); strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / lists %s after its channel moved to Followed", newestVideo)
	}

	setTier(t, srv, channelID, store.Subscribed)

	if got := channelTier(t, srv, channelID); got != store.Subscribed {
		t.Errorf("after moving the channel back to Subscribed, its tier is %q", got)
	}

	if resp := do(t, srv, http.MethodGet, "/", nil); strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / lists %s, which dropped off while its channel was followed", newestVideo)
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

func TestRemoveChannel(t *testing.T) {
	srv := newServer(t, true)
	addChannel(t, srv, channelURL, store.Subscribed)

	if resp := do(t, srv, http.MethodGet, "/", nil); !strings.Contains(resp.body, newestVideo) {
		t.Fatalf("before the removal, GET / doesn't list %s", newestVideo)
	}

	resp := do(t, srv, http.MethodPost, "/channels/"+channelID+"/remove", url.Values{})
	if resp.status != http.StatusSeeOther || resp.location != "/channels" {
		t.Fatalf("POST remove = %d to %q, want 303 to /channels\n%s", resp.status, resp.location, resp.body)
	}

	if resp := do(t, srv, http.MethodGet, "/channels", nil); strings.Contains(resp.body, channelName) {
		t.Errorf("GET /channels still lists %q after it was removed", channelName)
	}

	if resp := do(t, srv, http.MethodGet, "/", nil); strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / still lists %s after its channel was removed", newestVideo)
	}

	if resp := do(t, srv, http.MethodGet, "/watch/"+newestVideo, nil); resp.status != http.StatusNotFound {
		t.Errorf("GET /watch/%s after its channel was removed = %d, want 404", newestVideo, resp.status)
	}
}

func TestNotFound(t *testing.T) {
	srv := newServer(t, false)
	for _, tt := range []struct{ method, target string }{
		{http.MethodGet, "/watch/nope"},
		{http.MethodPost, "/videos/nope/open"},
		{http.MethodPost, "/videos/nope/dismiss"},
		{http.MethodPost, "/videos/nope/unseen"},
		{http.MethodPost, "/channels/UCnope/tier"},
		{http.MethodPost, "/channels/UCnope/remove"},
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
	addChannel(t, srv, channelURL, store.Subscribed)

	const recent = "recent00001"

	f := &feed.Feed{ChannelID: channelID, Videos: []feed.Video{
		{ID: recent, Title: "Recent", Published: time.Now().Add(-time.Hour)},
		{ID: backlogVideo, Title: "Backlog", Published: time.Now().Add(-48 * time.Hour)},
	}}
	if err := srv.Store.RecordFetch(t.Context(), f); err != nil {
		t.Fatal(err)
	}

	path := "/channels/" + channelID

	resp := do(t, srv, http.MethodGet, path, nil)
	if resp.status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200\n%s", path, resp.status, resp.body)
	}

	for _, want := range []string{
		html.EscapeString(channelName),
		`href="` + channelURL + `"`,
		"/videos/" + recent + "/open",
		"/videos/" + recent + "/dismiss",
		`name="channel" value="` + channelID + `"`,
		"/videos/" + backlogVideo + "/open",
	} {
		if !strings.Contains(resp.body, want) {
			t.Errorf("GET %s doesn't contain %q\n%s", path, want, resp.body)
		}
	}

	for _, action := range []string{"dismiss", "unseen"} {
		if want := "/videos/" + backlogVideo + "/" + action; strings.Contains(resp.body, want) {
			t.Errorf("GET %s offers %s for a video that was in the feed when the channel was added", path, action)
		}
	}

	resp = do(t, srv, http.MethodPost, "/videos/"+recent+"/dismiss", url.Values{"channel": {channelID}})
	if resp.status != http.StatusSeeOther || resp.location != path {
		t.Fatalf("POST dismiss from the channel page = %d to %q, want 303 to %q", resp.status, resp.location, path)
	}

	if resp := do(t, srv, http.MethodGet, path, nil); !strings.Contains(resp.body, "/videos/"+recent+"/unseen") {
		t.Errorf("after Dismiss, GET %s doesn't offer to mark %s unseen\n%s", path, recent, resp.body)
	}

	resp = do(t, srv, http.MethodPost, "/videos/"+recent+"/unseen", url.Values{"channel": {channelID}})
	if resp.status != http.StatusSeeOther || resp.location != path {
		t.Fatalf("POST unseen from the channel page = %d to %q, want 303 to %q", resp.status, resp.location, path)
	}

	if err := srv.Store.SetTier(t.Context(), channelID, store.Followed); err != nil {
		t.Fatal(err)
	}

	if resp := do(t, srv, http.MethodGet, path, nil); strings.Contains(resp.body, "/videos/"+recent+"/dismiss") {
		t.Errorf("GET %s offers to dismiss %s from a followed channel\n%s", path, recent, resp.body)
	}
}

func TestActionsReturnOnlyToChannelPages(t *testing.T) {
	for _, id := range []string{"https://evil.example/", "//evil.example/", `\evil.example/`, "\t/evil.example/", "../../evil.example"} {
		srv := newServer(t, true)
		addChannel(t, srv, channelURL, store.Subscribed)

		for _, action := range []string{"dismiss", "unseen"} {
			resp := do(t, srv, http.MethodPost, "/videos/"+newestVideo+"/"+action, url.Values{"channel": {id}})

			rest, ok := strings.CutPrefix(resp.location, "/channels/")
			if resp.status != http.StatusSeeOther || !ok || strings.ContainsAny(rest, "/\\\t") {
				t.Errorf("POST %s with channel %q = %d to %q, want 303 to a path under /channels/", action, id, resp.status, resp.location)
			}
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
