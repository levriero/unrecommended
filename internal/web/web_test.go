package web_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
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

	"github.com/levriero/unrecommended/internal/channels"
	"github.com/levriero/unrecommended/internal/password"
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

type testServer struct {
	*web.Server

	token string
}

func (s *testServer) signIn(req *http.Request) {
	req.AddCookie(&http.Cookie{Name: web.SessionCookieName(req.Host), Value: s.token})
}

const ownerPassword = "correct horse battery"

var ownerHash = password.Hash(ownerPassword)

func newSetupCode(t *testing.T, srv *web.Server) string {
	t.Helper()

	code, err := srv.Store.NewSetupCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	return code
}

func withOwner(t *testing.T, srv *web.Server) *testServer {
	t.Helper()

	if err := srv.Store.SetPassword(t.Context(), newSetupCode(t, srv), ownerHash); err != nil {
		t.Fatal(err)
	}

	token, err := srv.Store.CreateSession(t.Context(), ownerHash)
	if err != nil {
		t.Fatal(err)
	}

	return &testServer{srv, token}
}

func newServer(t *testing.T) *testServer {
	t.Helper()
	uploads := readFile(t, "../youtube/testdata/uploads.xml")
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

	s := openStore(t)

	return withOwner(t, &web.Server{Store: s, Channels: &channels.Manager{
		Store:   s,
		YouTube: &youtube.Client{Endpoint: yt.URL, FeedEndpoint: feeds.URL, FeedAttempts: 1},
	}})
}

type response struct {
	status   int
	location string
	body     string
	cookies  []*http.Cookie
}

func do(t *testing.T, srv *testServer, method, target string, form url.Values) response {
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

	srv.signIn(req)

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	return response{rec.Code, rec.Header().Get("Location"), rec.Body.String(), rec.Result().Cookies()}
}

func addChannel(t *testing.T, srv *testServer, rawURL string, tier store.Tier) response {
	t.Helper()
	return do(t, srv, http.MethodPost, "/channels", url.Values{"url": {rawURL}, "tier": {string(tier)}})
}

func addUnseenChannel(t *testing.T, srv *testServer) {
	t.Helper()

	feed, err := srv.Channels.YouTube.Feed(t.Context(), channelID)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := srv.Store.AddChannel(t.Context(), feed, store.Subscribed, len(feed.Videos)); err != nil {
		t.Fatal(err)
	}
}

func changed(page, change string) string {
	return page + "?change=" + change + "&channel=" + channelID
}

func TestAddChannel(t *testing.T) {
	srv := newServer(t)

	resp := addChannel(t, srv, channelURL, store.Subscribed)
	if want := changed("/channels", "added"); resp.status != http.StatusSeeOther || resp.location != want {
		t.Fatalf("POST /channels = %d to %q, want 303 to %q\n%s", resp.status, resp.location, want, resp.body)
	}

	if resp := do(t, srv, http.MethodGet, "/channels", nil); !strings.Contains(resp.body, channelName) {
		t.Errorf("GET /channels doesn't list %q\n%s", channelName, resp.body)
	}

	resp = do(t, srv, http.MethodGet, "/", nil)
	for _, id := range newVideos {
		if !strings.Contains(resp.body, "/watch/"+id) {
			t.Errorf("GET / doesn't list %s, one of the 3 newest videos in the feed when the channel was added", id)
		}
	}

	if strings.Contains(resp.body, backlogVideo) {
		t.Errorf("GET / lists %s, which is older than the 3 newest videos in the feed when the channel was added", backlogVideo)
	}

	for _, want := range []string{">12:53</span>", `src="https://yt3.googleusercontent.com/`, `title="6 May 2020"`} {
		if !strings.Contains(resp.body, want) {
			t.Errorf("GET / after adding a channel doesn't contain %q\n%s", want, resp.body)
		}
	}
}

func TestAddChannelWithoutDetails(t *testing.T) {
	srv := newServer(t)
	srv.Channels.YouTube.Endpoint += "/missing"

	if resp := addChannel(t, srv, "https://www.youtube.com/channel/"+channelID, store.Subscribed); resp.status != http.StatusSeeOther {
		t.Fatalf("POST /channels = %d, want 303 although YouTube gives no details\n%s", resp.status, resp.body)
	}

	resp := do(t, srv, http.MethodGet, "/", nil)
	if !strings.Contains(resp.body, "/watch/"+newestVideo) {
		t.Errorf("GET / doesn't list %s\n%s", newestVideo, resp.body)
	}

	if strings.Contains(resp.body, `class="length"`) || strings.Contains(resp.body, `class="picture"`) {
		t.Errorf("GET / shows a length or picture that YouTube didn't give\n%s", resp.body)
	}
}

func TestAddChannelByHandle(t *testing.T) {
	srv := newServer(t)

	resp := addChannel(t, srv, "https://www.youtube.com/@justforfunc", store.Subscribed)
	if resp.status != http.StatusSeeOther {
		t.Fatalf("POST /channels with a handle URL = %d, want 303\n%s", resp.status, resp.body)
	}

	if resp := do(t, srv, http.MethodGet, "/channels", nil); !strings.Contains(resp.body, channelName) {
		t.Errorf("GET /channels doesn't list %q\n%s", channelName, resp.body)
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
			srv := newServer(t)

			resp := addChannel(t, srv, tt.url, store.Subscribed)
			if resp.status != tt.wantStatus || !strings.Contains(resp.body, tt.wantText) {
				t.Errorf("POST /channels with %q = %d, want %d with a page that mentions %q\n%s",
					tt.url, resp.status, tt.wantStatus, tt.wantText, resp.body)
			}
		})
	}
}

func TestAddChannelDuplicate(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	feeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("fetched %s for a channel that was already added", r.URL)
		http.NotFound(w, r)
	}))
	t.Cleanup(feeds.Close)
	srv.Channels.YouTube.FeedEndpoint = feeds.URL

	resp := addChannel(t, srv, channelURL+"/videos", store.Followed)
	if resp.status != http.StatusConflict || !strings.Contains(resp.body, channelName) {
		t.Errorf("adding a channel twice = %d, want 409 with a page naming %q\n%s", resp.status, channelName, resp.body)
	}
}

func TestWatch(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := do(t, srv, http.MethodGet, "/watch/"+newestVideo, nil)
	if want := "https://www.youtube-nocookie.com/embed/" + newestVideo; resp.status != http.StatusOK || !strings.Contains(resp.body, want) {
		t.Errorf("GET /watch = %d, want 200 with an embed of %q\n%s", resp.status, want, resp.body)
	}

	if resp := do(t, srv, http.MethodGet, "/", nil); !strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / doesn't list %s after its Watch page was loaded", newestVideo)
	}
}

func TestMarkSeenAndUnseen(t *testing.T) {
	const id = "recent00001"

	for tier, list := range map[store.Tier]string{store.Subscribed: "/", store.Followed: "/followed"} {
		t.Run(string(tier), func(t *testing.T) {
			srv := newServer(t)

			f := &youtube.Feed{ChannelID: channelID, ChannelName: channelName, Videos: []youtube.Video{
				{ID: id, Title: "Recent", Published: time.Now().Add(-time.Hour)},
			}}
			if _, err := srv.Store.AddChannel(t.Context(), f, tier, 1); err != nil {
				t.Fatal(err)
			}

			for _, tt := range []struct{ action, listed, omitted string }{
				{"seen", "/history", list},
				{"unseen", list, "/history"},
			} {
				resp := do(t, srv, http.MethodPost, "/videos/"+id+"/"+tt.action, url.Values{})
				if resp.status != http.StatusSeeOther || resp.location != "/" {
					t.Fatalf("POST %s without a Referer = %d to %q, want 303 to /", tt.action, resp.status, resp.location)
				}

				if resp := do(t, srv, http.MethodGet, tt.listed, nil); !strings.Contains(resp.body, id) {
					t.Errorf("GET %s doesn't list the video after it was marked %s\n%s", tt.listed, tt.action, resp.body)
				}

				if resp := do(t, srv, http.MethodGet, tt.omitted, nil); strings.Contains(resp.body, id) {
					t.Errorf("GET %s lists the video after it was marked %s", tt.omitted, tt.action)
				}
			}
		})
	}
}

func TestMarkSeenRejectsOtherSites(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost:8080/videos/"+newestVideo+"/seen", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Referer", "https://evil.example/")
	srv.signIn(req)

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Errorf("POST seen from another site = %d to %q, want 403", rec.Code, rec.Header().Get("Location"))
	}

	if v, err := srv.Store.Video(t.Context(), newestVideo); err != nil || v.Seen() {
		t.Errorf("after a POST from another site, the video is seen: %t, err = %v", v.Seen(), err)
	}
}

func TestHistoryOmitsBacklog(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	resp := do(t, srv, http.MethodGet, "/history", nil)
	if resp.status != http.StatusOK {
		t.Fatalf("GET /history = %d, want 200\n%s", resp.status, resp.body)
	}

	if strings.Contains(resp.body, backlogVideo) {
		t.Errorf("GET /history lists %s, which was in the feed when the channel was added", backlogVideo)
	}
}

func addVideos(t *testing.T, srv *testServer, tier store.Tier, n int) []string {
	t.Helper()

	f := &youtube.Feed{ChannelID: channelID, ChannelName: channelName}
	ids := make([]string, n)

	for i := range ids {
		ids[i] = fmt.Sprintf("video%06d", i)
		f.Videos = append(f.Videos, youtube.Video{ID: ids[i], Title: ids[i], Published: time.Now().Add(-time.Duration(i) * time.Hour)})
	}

	if _, err := srv.Store.AddChannel(t.Context(), f, tier, n); err != nil {
		t.Fatal(err)
	}

	return ids
}

var cardLink = regexp.MustCompile(`class="open" href="/watch/([^"]+)"`)

func cardIDs(body string) []string {
	var ids []string
	for _, m := range cardLink.FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
	}

	return ids
}

func TestWatchListsLatestVideos(t *testing.T) {
	srv := newServer(t)
	ids := addVideos(t, srv, store.Followed, 9)

	for id, want := range map[string][]string{
		ids[1]: {ids[0], ids[2], ids[3], ids[4], ids[5], ids[6], ids[7]},
		ids[8]: ids[:7],
	} {
		if got := cardIDs(do(t, srv, http.MethodGet, "/watch/"+id, nil).body); !slices.Equal(got, want) {
			t.Errorf("GET /watch/%s lists %q, want the channel's 7 latest other videos %q", id, got, want)
		}
	}
}

func TestPages(t *testing.T) {
	srv := newServer(t)
	ids := addVideos(t, srv, store.Followed, 50)

	for _, id := range slices.Backward(ids[25:]) {
		if err := srv.Store.MarkSeen(t.Context(), id); err != nil {
			t.Fatal(err)
		}

		time.Sleep(2 * time.Millisecond)
	}

	next := regexp.MustCompile(`href="([^"]+)">Next page<`)
	previous := regexp.MustCompile(`href="([^"]+)">Previous page<`)

	for path, want := range map[string][]string{
		"/followed":              ids[:25],
		"/history":               ids[25:],
		"/channels/" + channelID: ids,
	} {
		var (
			got   []string
			pages [][]string
			body  string
		)

		for query := ""; ; {
			body = do(t, srv, http.MethodGet, path+query, nil).body

			cards := cardIDs(body)
			pages = append(pages, cards)

			if len(cards) > 24 {
				t.Errorf("GET %s lists %d videos, want at most 24", path+query, len(cards))
			}

			got = append(got, cards...)

			m := next.FindStringSubmatch(body)
			if m == nil {
				break
			}

			query = html.UnescapeString(m[1])
		}

		for i, want := range slices.Backward(pages[:len(pages)-1]) {
			m := previous.FindStringSubmatch(body)
			if m == nil {
				t.Fatalf("page %d of %s has no link to the previous page\n%s", i+2, path, body)
			}

			body = do(t, srv, http.MethodGet, path+html.UnescapeString(m[1]), nil).body
			if got := cardIDs(body); !slices.Equal(got, want) {
				t.Errorf("going back to page %d of %s lists %q, want %q", i+1, path, got, want)
			}
		}

		if previous.MatchString(body) {
			t.Errorf("the first page of %s links to a previous page", path)
		}

		if body := do(t, srv, http.MethodGet, path+"?after=0.", nil).body; !strings.Contains(body, "No more videos.") {
			t.Errorf("a page of %s after the last video doesn't say there are no more\n%s", path, body)
		}

		if !slices.Equal(got, want) {
			t.Errorf("the pages of %s list %q, want %q", path, got, want)
		}
	}
}

func TestSetTierKeepsPlaceInList(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	page := "http://localhost:8080/channels/" + channelID
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, page+"/tier?tier=followed", nil)
	req.Header.Set("Referer", page+"?after=1.a&change=restored&channel=other")
	srv.signIn(req)

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if got, want := rec.Header().Get("Location"), page+"?after=1.a&change=moved&channel="+channelID; got != want {
		t.Errorf("POST tier from a later page of a channel's videos redirects to %q, want %q", got, want)
	}
}

func setTier(t *testing.T, srv *testServer, id string, tier store.Tier) response {
	t.Helper()
	return do(t, srv, http.MethodPost, "/channels/"+id+"/tier", url.Values{"tier": {string(tier)}})
}

func channelTier(t *testing.T, srv *testServer, id string) store.Tier {
	t.Helper()

	c, err := srv.Store.Channel(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}

	return c.Tier
}

func TestSetTier(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	if resp := do(t, srv, http.MethodGet, "/", nil); !strings.Contains(resp.body, newestVideo) {
		t.Fatalf("before the tier change, GET / doesn't list %s", newestVideo)
	}

	resp := setTier(t, srv, channelID, store.Followed)
	if want := changed("/channels", "moved"); resp.status != http.StatusSeeOther || resp.location != want {
		t.Fatalf("POST tier = %d to %q, want 303 to %q\n%s", resp.status, resp.location, want, resp.body)
	}

	if got := channelTier(t, srv, channelID); got != store.Followed {
		t.Errorf("after moving the channel to Followed, its tier is %q", got)
	}

	for path, want := range map[string]bool{"/": false, "/followed": true} {
		if got := strings.Contains(do(t, srv, http.MethodGet, path, nil).body, newestVideo); got != want {
			t.Errorf("after moving the channel to Followed, GET %s lists its video: %t, want %t", path, got, want)
		}
	}

	setTier(t, srv, channelID, store.Subscribed)

	if got := channelTier(t, srv, channelID); got != store.Subscribed {
		t.Errorf("after moving the channel back to Subscribed, its tier is %q", got)
	}
}

func TestSetTierRejectsInvalidTier(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	if resp := setTier(t, srv, channelID, "favourite"); resp.status != http.StatusBadRequest {
		t.Errorf("POST tier with an invalid tier = %d, want 400", resp.status)
	}

	if got := channelTier(t, srv, channelID); got != store.Subscribed {
		t.Errorf("after a rejected tier change, the channel's tier is %q, want subscribed", got)
	}
}

func TestRemoveAndRestoreChannel(t *testing.T) {
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	if resp := do(t, srv, http.MethodGet, "/", nil); !strings.Contains(resp.body, newestVideo) {
		t.Fatalf("before the removal, GET / doesn't list %s", newestVideo)
	}

	resp := do(t, srv, http.MethodPost, "/channels/"+channelID+"/remove", url.Values{})
	if want := changed("/channels", "removed"); resp.status != http.StatusSeeOther || resp.location != want {
		t.Fatalf("POST remove = %d to %q, want 303 to %q\n%s", resp.status, resp.location, want, resp.body)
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

	resp = do(t, srv, http.MethodPost, "/channels/"+channelID+"/restore", url.Values{})
	if want := changed("/channels", "restored"); resp.status != http.StatusSeeOther || resp.location != want {
		t.Fatalf("POST restore = %d to %q, want 303 to %q\n%s", resp.status, resp.location, want, resp.body)
	}

	if resp := do(t, srv, http.MethodGet, "/", nil); !strings.Contains(resp.body, newestVideo) {
		t.Errorf("GET / doesn't list %s after its channel was restored", newestVideo)
	}

	if resp := do(t, srv, http.MethodGet, changed("/channels", "removed"), nil); strings.Contains(resp.body, "/restore") {
		t.Error("GET /channels offers to restore a channel that isn't removed")
	}
}

func TestNotFound(t *testing.T) {
	srv := newServer(t)
	for _, tt := range []struct{ method, target string }{
		{http.MethodGet, "/watch/nope"},
		{http.MethodPost, "/videos/nope/seen"},
		{http.MethodPost, "/videos/nope/unseen"},
		{http.MethodPost, "/channels/UCnope/tier"},
		{http.MethodPost, "/channels/UCnope/remove"},
		{http.MethodPost, "/channels/UCnope/restore"},
		{http.MethodGet, "/channels/UCnope"},
		{http.MethodGet, "/nope"},
		{http.MethodGet, "/history?after=nope"},
	} {
		if resp := do(t, srv, tt.method, tt.target, url.Values{"tier": {"followed"}}); resp.status != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", tt.method, tt.target, resp.status)
		}
	}
}

func TestChannelLinks(t *testing.T) {
	srv := newServer(t)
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
	srv := newServer(t)
	addChannel(t, srv, channelURL, store.Subscribed)

	path := "/channels/" + channelID

	resp := do(t, srv, http.MethodGet, path, nil)
	if resp.status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200\n%s", path, resp.status, resp.body)
	}

	for _, want := range []string{
		html.EscapeString(channelName),
		`href="` + channelURL + `"`,
		"/watch/" + newestVideo,
		"/watch/" + backlogVideo,
	} {
		if !strings.Contains(resp.body, want) {
			t.Errorf("GET %s doesn't contain %q\n%s", path, want, resp.body)
		}
	}
}

func TestChannelsPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := withOwner(t, &web.Server{Store: openStore(t)})

		for i, c := range []struct {
			name   string
			tier   store.Tier
			unseen int
		}{
			{"Oldest", store.Followed, 0},
			{"Older", store.Followed, 1},
			{"Newest", store.Subscribed, 2},
		} {
			f := &youtube.Feed{ChannelID: c.name, ChannelName: c.name, Videos: []youtube.Video{
				{ID: fmt.Sprint(i, "a")}, {ID: fmt.Sprint(i, "b")},
			}}
			if _, err := srv.Store.AddChannel(t.Context(), f, c.tier, c.unseen); err != nil {
				t.Fatal(err)
			}

			time.Sleep(time.Hour)
		}

		if err := srv.Store.RecordFetchError(t.Context(), "Oldest", errors.New("GET feed: 500 Internal Server Error")); err != nil {
			t.Fatal(err)
		}

		body := do(t, srv, http.MethodGet, "/channels", nil).body
		text := strings.Join(strings.Fields(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(body, " ")), " ")

		for _, want := range []string{
			"Checked 2 hours ago 1 not updating",
			"Subscribed 1 Newest 2 unseen",
			"Followed 2 Older 1 unseen",
			"Oldest Not updating",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("GET /channels doesn't say %q\n%s", want, text)
			}
		}

		if body := do(t, srv, http.MethodGet, "/channels/Oldest", nil).body; !strings.Contains(body, "500 Internal Server Error") {
			t.Errorf("the page of a failing channel doesn't show its error\n%s", body)
		}
	})
}

func TestHealth(t *testing.T) {
	srv := newServer(t)

	if resp := do(t, srv, http.MethodGet, "/healthz", nil); resp.status != http.StatusOK {
		t.Errorf("GET /healthz = %d, want 200", resp.status)
	}

	if err := srv.Store.Close(); err != nil {
		t.Fatal(err)
	}

	if resp := do(t, srv, http.MethodGet, "/healthz", nil); resp.status != http.StatusInternalServerError {
		t.Errorf("GET /healthz without a working database = %d, want 500", resp.status)
	}
}

func TestPageHeaders(t *testing.T) {
	srv := newServer(t)

	for _, path := range []string{"/", "/channels", "/nope", "/sign-in"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost:8080"+path, nil)
		req.Header.Set("Sec-Fetch-Site", "none")
		srv.signIn(req)

		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		for name, want := range map[string]string{
			"Cache-Control":           "private, no-cache",
			"Content-Security-Policy": "frame-ancestors 'none'",
		} {
			if got := rec.Header().Get(name); got != want {
				t.Errorf("GET %s has %s %q, want %q", path, name, got, want)
			}
		}
	}
}

func TestServerErrorLog(t *testing.T) {
	srv := newServer(t)

	var logs bytes.Buffer

	srv.Logger = slog.New(slog.NewTextHandler(&logs, nil))

	get := func(ctx context.Context) {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://localhost:8080/", nil)
		srv.signIn(req)
		srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	get(ctx)

	if logs.Len() != 0 {
		t.Errorf("a request that the visitor abandoned logged %q, want nothing", &logs)
	}

	if err := srv.Store.Close(); err != nil {
		t.Fatal(err)
	}

	get(t.Context())

	if !strings.Contains(logs.String(), "request failed") {
		t.Errorf("a failed request logged %q, want an error", &logs)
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

	srv := newServer(t)
	for _, tt := range tests {
		if resp := do(t, srv, http.MethodGet, tt.target, nil); resp.status != tt.wantStatus {
			t.Errorf("GET %s = %d, want %d", tt.target, resp.status, tt.wantStatus)
		}
	}
}

func TestAllowedHosts(t *testing.T) {
	srv := newServer(t)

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
	srv := newServer(t)
	get := func(target string, header http.Header) *httptest.ResponseRecorder {
		t.Helper()

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost:8080"+target, nil)
		maps.Copy(req.Header, header)

		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		return rec
	}

	m := regexp.MustCompile(`<link rel="stylesheet" href="(/static/style\.css\?v=[^"]+)">`).FindStringSubmatch(do(t, srv, http.MethodGet, "/", nil).body)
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
