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
	"testing"
	"testing/synctest"
	"time"

	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/refresh"
	"github.com/levriero/unrecommended/internal/store"
)

const (
	// goodChannel is the channel whose feed is saved in testdata/uploads.xml.
	// Its newest video is newestVideo.
	goodChannel = "UC_BzFbxG2za3bp5NRRRXJSw"
	newestVideo = "1BL7yrV1BBQ"

	// badChannel's feed always returns 404.
	badChannel = "UCbbbbbbbbbbbbbbbbbbbbbb"

	// goneVideo is a video that the store has for goodChannel but that its
	// feed no longer lists.
	goneVideo = "gonegonegon"
)

// serveFeeds starts a server outside the synctest bubble that serves
// testdata/uploads.xml for goodChannel and 404 for every other channel, and
// counts the requests for each channel's playlist.
func serveFeeds(t *testing.T) (string, *requestCounts) {
	t.Helper()

	uploads, err := os.ReadFile("testdata/uploads.xml")
	if err != nil {
		t.Fatal(err)
	}

	counts := &requestCounts{m: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

// setup opens a store in the bubble and adds goodChannel as subscribed with
// goneVideo in place of newestVideo, so that a refresh adds newestVideo and
// leaves goneVideo out of the latest fetch.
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

	uploads, err := os.ReadFile("testdata/uploads.xml")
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

	// An idle connection leaves a transport goroutine in the bubble waiting
	// on the network, and the bubble's clock doesn't advance while it waits,
	// so the client keeps no idle connections.
	client := &feed.Client{
		HTTPClient: &http.Client{Transport: &http.Transport{DisableKeepAlives: true}},
		Endpoint:   endpoint,
		Attempts:   1,
	}

	return s, &refresh.Refresher{Store: s, Feeds: client}
}

// start runs r in a goroutine and returns a function that stops it and
// waits for it to return.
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

		subs, err := s.Subscriptions(t.Context())
		if err != nil {
			t.Fatal(err)
		}

		if len(subs) != 1 || subs[0].ID != newestVideo {
			t.Errorf("Subscriptions() = %+v, want only %s", subs, newestVideo)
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
