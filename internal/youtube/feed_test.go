package youtube_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/levriero/unrecommended/internal/youtube"
)

const channelID = "UC_BzFbxG2za3bp5NRRRXJSw"

func TestParseFeed(t *testing.T) {
	f, err := youtube.ParseFeed(strings.NewReader(readTestdata(t, "uploads.xml")))
	if err != nil {
		t.Fatalf("ParseFeed() error = %v", err)
	}

	if f.ChannelID != channelID {
		t.Errorf("ChannelID = %q, want %q", f.ChannelID, channelID)
	}

	if want := "justforfunc: Programming in Go"; f.ChannelName != want {
		t.Errorf("ChannelName = %q, want %q", f.ChannelName, want)
	}

	if len(f.Videos) != 15 {
		t.Fatalf("got %d videos, want 15", len(f.Videos))
	}

	for i, want := range map[int]youtube.Video{
		0: {
			ID:        "1BL7yrV1BBQ",
			Title:     "Containerize your developer experience (Dockercon EU 2015)",
			Published: time.Date(2020, 5, 6, 23, 23, 20, 0, time.UTC),
		},
		14: {
			ID:        "-XSlev-d7UY",
			Title:     "justforfunc #36: Versions, build constraints, and ldflags",
			Published: time.Date(2018, 6, 28, 8, 28, 27, 0, time.UTC),
		},
	} {
		got := f.Videos[i]
		if got.ID != want.ID || got.Title != want.Title || !got.Published.Equal(want.Published) {
			t.Errorf("Videos[%d] = %+v, want %+v", i, got, want)
		}
	}
}

func TestParseFeedNoEntries(t *testing.T) {
	const doc = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom">
 <yt:channelId>UC_BzFbxG2za3bp5NRRRXJSw</yt:channelId>
 <title>Videos</title>
 <author><name>justforfunc: Programming in Go</name></author>
</feed>`

	f, err := youtube.ParseFeed(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("ParseFeed() error = %v", err)
	}

	if len(f.Videos) != 0 {
		t.Errorf("got %d videos, want 0", len(f.Videos))
	}
}

func TestParseFeedRejectsInvalidFeeds(t *testing.T) {
	const (
		head = `<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom">`
		ch   = `<yt:channelId>UC_BzFbxG2za3bp5NRRRXJSw</yt:channelId>`
		auth = `<author><name>justforfunc</name></author>`
	)

	tests := []struct {
		name string
		doc  string
	}{
		{"HTML error page", readTestdata(t, "notfound.html")},
		{"empty body", ""},
		{"not Atom", `<rss version="2.0"><channel><title>x</title></channel></rss>`},
		{"Atom without namespace", `<feed>` + ch + auth + `</feed>`},
		{"missing channel ID", head + auth + `</feed>`},
		{"missing author", head + ch + `</feed>`},
		{"entry without video ID", head + ch + auth +
			`<entry><title>t</title><published>2020-05-06T23:23:20+00:00</published></entry></feed>`},
		{"entry without publish time", head + ch + auth +
			`<entry><yt:videoId>1BL7yrV1BBQ</yt:videoId><title>t</title></entry></feed>`},
		{"entry with bad publish time", head + ch + auth +
			`<entry><yt:videoId>1BL7yrV1BBQ</yt:videoId><title>t</title><published>yesterday</published></entry></feed>`},
		{"entry without title", head + ch + auth +
			`<entry><yt:videoId>1BL7yrV1BBQ</yt:videoId><published>2020-05-06T23:23:20+00:00</published></entry></feed>`},
		{"truncated", readTestdata(t, "uploads.xml")[:5000]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if f, err := youtube.ParseFeed(strings.NewReader(tt.doc)); err == nil {
				t.Errorf("ParseFeed() = %+v, want error", f)
			}
		})
	}
}

func serveFeed(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	var n atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)

	return srv, &n
}

func serveFile(t *testing.T, status int, name string) http.HandlerFunc {
	t.Helper()

	b := []byte(readTestdata(t, name))

	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		w.Write(b)
	}
}

func TestFeed(t *testing.T) {
	var gotQuery string

	uploads := serveFile(t, http.StatusOK, "uploads.xml")
	srv, _ := serveFeed(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		uploads(w, r)
	})
	c := &youtube.Client{FeedEndpoint: srv.URL}

	f, err := c.Feed(t.Context(), channelID)
	if err != nil {
		t.Fatalf("Feed() error = %v", err)
	}

	if want := "playlist_id=UULF_BzFbxG2za3bp5NRRRXJSw"; gotQuery != want {
		t.Errorf("request query = %q, want %q", gotQuery, want)
	}

	if f.ChannelName != "justforfunc: Programming in Go" || len(f.Videos) != 15 {
		t.Errorf("Feed() = %q with %d videos, want the captured feed", f.ChannelName, len(f.Videos))
	}
}

func TestFeedRejectsInvalidChannelID(t *testing.T) {
	srv, n := serveFeed(t, serveFile(t, http.StatusOK, "uploads.xml"))
	c := &youtube.Client{FeedEndpoint: srv.URL}

	for _, id := range []string{
		"",
		"_BzFbxG2za3bp5NRRRXJSw",
		"UC_BzFbxG2za3bp5NRRRXJS",
		"UC_BzFbxG2za3bp5NRRRXJSww",
		"UC_BzFbxG2za3bp5NRRRXJS&",
		"UULF_BzFbxG2za3bp5NRRRXJSw",
		"https://www.youtube.com/@foo",
	} {
		if _, err := c.Feed(t.Context(), id); err == nil {
			t.Errorf("Feed(%q) succeeded, want error", id)
		}
	}

	if got := n.Load(); got != 0 {
		t.Errorf("server received %d requests, want 0", got)
	}
}

func TestFeedRejectsFeedForOtherChannelWithoutRetrying(t *testing.T) {
	srv, n := serveFeed(t, serveFile(t, http.StatusOK, "uploads.xml"))

	synctest.Test(t, func(t *testing.T) {
		c := &youtube.Client{HTTPClient: bubbleClient(), FeedEndpoint: srv.URL, FeedAttempts: 3}

		if _, err := c.Feed(t.Context(), "UCxxxxxxxxxxxxxxxxxxxxxx"); err == nil {
			t.Error("Feed() succeeded for a feed that names another channel, want error")
		}

		if got := n.Load(); got != 1 {
			t.Errorf("server received %d requests, want 1", got)
		}
	})
}

func TestFeedRejectsOversizedFeed(t *testing.T) {
	uploads := []byte(readTestdata(t, "uploads.xml"))
	srv, _ := serveFeed(t, func(w http.ResponseWriter, _ *http.Request) {
		i := bytes.Index(uploads, []byte("<entry>"))
		w.Write(uploads[:i])
		w.Write([]byte("<!--" + strings.Repeat(" ", 1<<20) + "-->"))
		w.Write(uploads[i:])
	})
	c := &youtube.Client{FeedEndpoint: srv.URL, FeedAttempts: 1}

	_, err := c.Feed(t.Context(), channelID)
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("Feed() error = %v, want it to say the response is too large", err)
	}
}

// A synctest bubble's clock doesn't advance while a goroutine in it waits on
// the network.
func bubbleClient() *http.Client {
	return &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
}

func TestFeedRetriesIntermittentFailures(t *testing.T) {
	notFound := serveFile(t, http.StatusNotFound, "notfound.html")
	uploads := serveFile(t, http.StatusOK, "uploads.xml")

	var calls atomic.Int32

	srv, n := serveFeed(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			http.Error(w, "internal error", http.StatusInternalServerError)
		case 2:
			notFound(w, r)
		default:
			uploads(w, r)
		}
	})

	synctest.Test(t, func(t *testing.T) {
		c := &youtube.Client{HTTPClient: bubbleClient(), FeedEndpoint: srv.URL, FeedAttempts: 3, FeedRetryDelay: 5 * time.Second}
		start := time.Now()

		f, err := c.Feed(t.Context(), channelID)
		if err != nil {
			t.Fatalf("Feed() error = %v", err)
		}

		if len(f.Videos) != 15 {
			t.Errorf("got %d videos, want 15", len(f.Videos))
		}

		if got := n.Load(); got != 3 {
			t.Errorf("server received %d requests, want 3", got)
		}

		if got, want := time.Since(start), 10*time.Second; got != want {
			t.Errorf("Feed() took %v, want %v", got, want)
		}
	})
}

func TestFeedGivesUpAfterAttempts(t *testing.T) {
	srv, n := serveFeed(t, serveFile(t, http.StatusNotFound, "notfound.html"))

	synctest.Test(t, func(t *testing.T) {
		c := &youtube.Client{HTTPClient: bubbleClient(), FeedEndpoint: srv.URL, FeedAttempts: 4, FeedRetryDelay: time.Second}
		start := time.Now()

		_, err := c.Feed(t.Context(), channelID)
		if err == nil {
			t.Fatal("Feed() succeeded, want error")
		}

		if !strings.Contains(err.Error(), "404") {
			t.Errorf("Feed() error = %q, want it to mention the 404 status", err)
		}

		if got := n.Load(); got != 4 {
			t.Errorf("server received %d requests, want 4", got)
		}

		if got, want := time.Since(start), 3*time.Second; got != want {
			t.Errorf("Feed() took %v, want %v", got, want)
		}
	})
}

func TestFeedRetriesUnparsableResponse(t *testing.T) {
	uploads := []byte(readTestdata(t, "uploads.xml"))

	var calls atomic.Int32

	srv, n := serveFeed(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Write(uploads[:5000])
			return
		}

		w.Write(uploads)
	})

	synctest.Test(t, func(t *testing.T) {
		c := &youtube.Client{HTTPClient: bubbleClient(), FeedEndpoint: srv.URL, FeedAttempts: 2, FeedRetryDelay: time.Second}
		if _, err := c.Feed(t.Context(), channelID); err != nil {
			t.Fatalf("Feed() error = %v", err)
		}

		if got := n.Load(); got != 2 {
			t.Errorf("server received %d requests, want 2", got)
		}
	})
}

func TestFeedStopsWhenContextDone(t *testing.T) {
	srv, n := serveFeed(t, serveFile(t, http.StatusNotFound, "notfound.html"))

	synctest.Test(t, func(t *testing.T) {
		c := &youtube.Client{HTTPClient: bubbleClient(), FeedEndpoint: srv.URL, FeedAttempts: 5, FeedRetryDelay: 10 * time.Second}

		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()

		start := time.Now()

		_, err := c.Feed(ctx, channelID)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Feed() error = %v, want %v", err, context.DeadlineExceeded)
		}

		if got := n.Load(); got != 2 {
			t.Errorf("server received %d requests, want 2", got)
		}

		if got, want := time.Since(start), 15*time.Second; got != want {
			t.Errorf("Feed() took %v, want %v", got, want)
		}
	})
}
