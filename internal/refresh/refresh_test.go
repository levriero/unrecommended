package refresh_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/refresh"
	"github.com/levriero/unrecommended/internal/store"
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
	page, err := os.ReadFile("../feed/testdata/videos.html")
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := strings.CutPrefix(r.URL.Path, "/channel/"); ok {
			counts.add(id)
			w.Write(page)

			return
		}

		id := "UC" + strings.TrimPrefix(r.URL.Query().Get("playlist_id"), "UULF")
		counts.add(id)

		if id != goodChannel {
			http.NotFound(w, r)
			return
		}

		w.Write(uploads)
	}))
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
	client := &feed.Client{
		HTTPClient: &http.Client{Transport: &http.Transport{DisableKeepAlives: true}},
		Endpoint:   endpoint,
		Attempts:   1,

		ChannelEndpoint: endpoint + "/channel/",
	}

	return s, &refresh.Refresher{Store: s, Feeds: client}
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

		unseen, err := s.Unseen(t.Context(), store.Subscribed, time.Now(), 1, 100)
		if err != nil {
			t.Fatal(err)
		}

		if len(unseen.Videos) != 1 || unseen.Videos[0].ID != newestVideo {
			t.Errorf("Unseen() = %+v, want only %s", unseen.Videos, newestVideo)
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

func TestRunFetchesDetailsOnlyWhenNeeded(t *testing.T) {
	endpoint, counts := serveFeeds(t)
	synctest.Test(t, func(t *testing.T) {
		s, r := setup(t, endpoint)

		stop := start(t, r)
		defer stop()

		time.Sleep(time.Hour)
		synctest.Wait()

		if got := counts.get(goodChannel + "/videos"); got != 1 {
			t.Errorf("after 3 refreshes without new videos, server received %d requests for the channel's page, want 1", got)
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

func TestRunFetchesEveryFeedBeforeDetails(t *testing.T) {
	endpoint, counts := serveFeeds(t)

	var pages, early atomic.Int32

	details := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)

		if counts.get(goodChannel) == 0 {
			early.Add(1)
		}

		http.NotFound(w, r)
	}))
	t.Cleanup(details.Close)

	synctest.Test(t, func(t *testing.T) {
		s, r := setup(t, endpoint)
		r.Feeds.ChannelEndpoint = details.URL

		if _, err := s.AddChannel(t.Context(), &feed.Feed{ChannelID: badChannel, ChannelName: "A"}, store.Followed, 0); err != nil {
			t.Fatal(err)
		}

		stop := start(t, r)
		defer stop()

		synctest.Wait()

		if pages.Load() != 2 || early.Load() != 0 {
			t.Errorf("server received %d requests for channel pages, %d of them before the last feed, want 2 and 0", pages.Load(), early.Load())
		}
	})
}

func TestRunKeepsRefreshingWithoutDetails(t *testing.T) {
	endpoint, counts := serveFeeds(t)
	synctest.Test(t, func(t *testing.T) {
		s, r := setup(t, endpoint)
		r.Feeds.ChannelEndpoint = endpoint + "/missing/"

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
