package refresh_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/refresh"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

const (
	goodChannel = "UC_BzFbxG2za3bp5NRRRXJSw"
	newestVideo = "1BL7yrV1BBQ"

	badChannel = "UCbbbbbbbbbbbbbbbbbbbbbb"

	goneVideo = "gonegonegon"
)

func serveFeeds(t *testing.T) (string, *requestCounts) {
	t.Helper()

	uploads, err := os.ReadFile("../feed/testdata/uploads.xml")
	if err != nil {
		t.Fatal(err)
	}

	counts := &requestCounts{m: map[string]int{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/", func(w http.ResponseWriter, r *http.Request) {
		counts.add(r.URL.Path)

		if counts.get(goodChannel) == 0 {
			t.Errorf("%s requested before the last feed", r.URL.Path)
		}

		http.ServeFile(w, r, "../youtube/testdata/"+path.Base(r.URL.Path)+".json")
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		id := "UC" + strings.TrimPrefix(r.URL.Query().Get("playlist_id"), "UULF")
		counts.add(id)

		if id != goodChannel {
			http.NotFound(w, r)
			return
		}

		w.Write(uploads)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return srv.URL, counts
}

type requestCounts struct {
	mu sync.Mutex
	m  map[string]int
}

func (c *requestCounts) add(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.m[id]++
}

func (c *requestCounts) get(id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.m[id]
}

func setup(t *testing.T, endpoint string) (*store.Store, *refresh.Refresher) {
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

	uploads, err := os.ReadFile("../feed/testdata/uploads.xml")
	if err != nil {
		t.Fatal(err)
	}

	f, err := feed.Parse(bytes.NewReader(uploads))
	if err != nil {
		t.Fatal(err)
	}

	f.Videos[0] = feed.Video{ID: goneVideo, Title: "Gone", Published: f.Videos[0].Published}
	if _, err := s.AddChannel(t.Context(), f, store.Subscribed, 0); err != nil {
		t.Fatal(err)
	}

	// A synctest bubble's clock doesn't advance while an idle connection's
	// transport goroutine waits on the network.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

	return s, &refresh.Refresher{
		Store:   s,
		Feeds:   &feed.Client{HTTPClient: client, Endpoint: endpoint, Attempts: 1},
		YouTube: &youtube.Client{HTTPClient: client, Endpoint: endpoint + "/api"},
	}
}

func start(t *testing.T, r *refresh.Refresher) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		r.Run(ctx)
		close(done)
	}()

	return func() {
		cancel()
		<-done
	}
}

func TestRunRecordsFetches(t *testing.T) {
	endpoint, _ := serveFeeds(t)
	synctest.Test(t, func(t *testing.T) {
		s, r := setup(t, endpoint)
		if _, err := s.AddChannel(t.Context(), &feed.Feed{ChannelID: badChannel, ChannelName: "Bad"}, store.Followed, 0); err != nil {
			t.Fatal(err)
		}

		time.Sleep(time.Hour)

		stop := start(t, r)
		defer stop()

		synctest.Wait()

		page, err := s.Unseen(t.Context(), store.Subscribed, "", 10)
		if err != nil {
			t.Fatal(err)
		}

		if len(page.Videos) != 1 || page.Videos[0].ID != newestVideo {
			t.Errorf("Unseen() = %+v, want only %s", page.Videos, newestVideo)
		}

		good, err := s.Channel(t.Context(), goodChannel)
		if err != nil {
			t.Fatal(err)
		}

		if !good.LastSuccess.Equal(time.Now()) || good.LastError != "" {
			t.Errorf("good channel = %+v, want LastSuccess now and no error", good)
		}

		bad, err := s.Channel(t.Context(), badChannel)
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(bad.LastError, "404") || !bad.FailingSince.Equal(time.Now()) {
			t.Errorf("bad channel = %+v, want a 404 error failing since now", bad)
		}
	})
}

func TestRunRefreshesEvery30Minutes(t *testing.T) {
	endpoint, counts := serveFeeds(t)
	synctest.Test(t, func(t *testing.T) {
		_, r := setup(t, endpoint)

		stop := start(t, r)
		defer stop()

		for _, step := range []struct {
			after time.Duration
			want  int
		}{
			{0, 1},
			{29 * time.Minute, 1},
			{time.Minute, 2},
			{30 * time.Minute, 3},
		} {
			time.Sleep(step.after)
			synctest.Wait()

			if got := counts.get(goodChannel); got != step.want {
				t.Fatalf("after %v more, server received %d requests, want %d", step.after, got, step.want)
			}
		}
	})
}

func TestRunFetchesDetailsAfterFeeds(t *testing.T) {
	endpoint, counts := serveFeeds(t)
	synctest.Test(t, func(t *testing.T) {
		s, r := setup(t, endpoint)
		if _, err := s.AddChannel(t.Context(), &feed.Feed{ChannelID: badChannel, ChannelName: "A"}, store.Followed, 0); err != nil {
			t.Fatal(err)
		}

		stop := start(t, r)
		defer stop()

		synctest.Wait()

		if got := counts.get("/api/browse"); got != 2 {
			t.Errorf("YouTube received %d requests for pictures, want one for each of the 2 channels", got)
		}

		v, err := s.Video(t.Context(), newestVideo)
		if err != nil {
			t.Fatal(err)
		}

		if v.Length != 12*time.Minute+53*time.Second || v.ChannelPicture == "" {
			t.Errorf("Video(%s) = %+v, want a length of 12m53s and a channel picture", newestVideo, v)
		}
	})
}

func TestRunKeepsRefreshingWithoutDetails(t *testing.T) {
	endpoint, counts := serveFeeds(t)
	synctest.Test(t, func(t *testing.T) {
		s, r := setup(t, endpoint)
		r.YouTube.Endpoint = endpoint + "/missing"

		stop := start(t, r)
		defer stop()

		time.Sleep(30 * time.Minute)
		synctest.Wait()

		if got := counts.get(goodChannel); got != 2 {
			t.Errorf("server received %d requests for the feed, want 2", got)
		}

		c, err := s.Channel(t.Context(), goodChannel)
		if err != nil {
			t.Fatal(err)
		}

		if c.LastError != "" {
			t.Errorf("channel has the error %q, want none while its feed works", c.LastError)
		}
	})
}

func TestRunCleansUpAtStart(t *testing.T) {
	endpoint, _ := serveFeeds(t)
	synctest.Test(t, func(t *testing.T) {
		s, r := setup(t, endpoint)

		time.Sleep(49 * time.Hour)

		stop := start(t, r)
		defer stop()

		synctest.Wait()

		if _, err := s.Video(t.Context(), goneVideo); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Video(%s) error = %v, want ErrNotFound", goneVideo, err)
		}
	})
}

func TestRunCleansUpEvery48Hours(t *testing.T) {
	endpoint, _ := serveFeeds(t)
	synctest.Test(t, func(t *testing.T) {
		s, r := setup(t, endpoint)

		time.Sleep(time.Hour)

		stop := start(t, r)
		defer stop()

		time.Sleep(47*time.Hour + 59*time.Minute)
		synctest.Wait()

		if _, err := s.Video(t.Context(), goneVideo); err != nil {
			t.Fatalf("before the second cleanup, Video(%s) error = %v", goneVideo, err)
		}

		time.Sleep(time.Minute)
		synctest.Wait()

		if _, err := s.Video(t.Context(), goneVideo); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("after the second cleanup, Video(%s) error = %v, want ErrNotFound", goneVideo, err)
		}
	})
}

func TestRunStopsWhenContextDone(t *testing.T) {
	endpoint, counts := serveFeeds(t)
	synctest.Test(t, func(t *testing.T) {
		_, r := setup(t, endpoint)
		stop := start(t, r)

		synctest.Wait()
		stop()

		time.Sleep(time.Hour)

		if got := counts.get(goodChannel); got != 1 {
			t.Errorf("server received %d requests, want 1", got)
		}
	})
}
