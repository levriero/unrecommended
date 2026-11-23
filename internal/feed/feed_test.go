package feed_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/levriero/unrecommended/internal/feed"
)

// channelID is the ID of the channel whose feed is saved in testdata/uploads.xml.
const channelID = "UC_BzFbxG2za3bp5NRRRXJSw"

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()

	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func TestParse(t *testing.T) {
	f, err := feed.Parse(bytes.NewReader(readTestdata(t, "uploads.xml")))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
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

	for i, want := range map[int]feed.Video{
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

func TestParseNoEntries(t *testing.T) {
	const doc = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom">
 <yt:channelId>UC_BzFbxG2za3bp5NRRRXJSw</yt:channelId>
 <title>Videos</title>
 <author><name>justforfunc: Programming in Go</name></author>
</feed>`

	f, err := feed.Parse(strings.NewReader(doc))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if len(f.Videos) != 0 {
		t.Errorf("got %d videos, want 0", len(f.Videos))
	}
}

func TestParseRejectsInvalidFeeds(t *testing.T) {
	const (
		head = `<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns="http://www.w3.org/2005/Atom">`
		ch   = `<yt:channelId>UC_BzFbxG2za3bp5NRRRXJSw</yt:channelId>`
		auth = `<author><name>justforfunc</name></author>`
	)

	tests := []struct {
		name string
		doc  string
	}{
		{"HTML error page", string(readTestdata(t, "notfound.html"))},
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
		{"truncated", string(readTestdata(t, "uploads.xml"))[:5000]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if f, err := feed.Parse(strings.NewReader(tt.doc)); err == nil {
				t.Errorf("Parse() = %+v, want error", f)
			}
		})
	}
}

func serve(t *testing.T, h http.HandlerFunc) (*httptest.Server, *atomic.Int32) {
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

	b := readTestdata(t, name)

	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		w.Write(b)
	}
}

func TestFetch(t *testing.T) {
	var gotQuery string

	uploads := serveFile(t, http.StatusOK, "uploads.xml")
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		uploads(w, r)
	})
	c := &feed.Client{Endpoint: srv.URL}

	f, err := c.Fetch(t.Context(), channelID)
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}

	if want := "playlist_id=UULF_BzFbxG2za3bp5NRRRXJSw"; gotQuery != want {
		t.Errorf("request query = %q, want %q", gotQuery, want)
	}

	if f.ChannelName != "justforfunc: Programming in Go" || len(f.Videos) != 15 {
		t.Errorf("Fetch() = %q with %d videos, want the captured feed", f.ChannelName, len(f.Videos))
	}
}

func TestFetchRejectsInvalidChannelID(t *testing.T) {
	srv, n := serve(t, serveFile(t, http.StatusOK, "uploads.xml"))
	c := &feed.Client{Endpoint: srv.URL}

	for _, id := range []string{
		"",
		"_BzFbxG2za3bp5NRRRXJSw",       // no UC prefix
		"UC_BzFbxG2za3bp5NRRRXJS",      // too short
		"UC_BzFbxG2za3bp5NRRRXJSww",    // too long
		"UC_BzFbxG2za3bp5NRRRXJS&",     // not URL-safe base64
		"UULF_BzFbxG2za3bp5NRRRXJSw",   // a playlist ID
		"https://www.youtube.com/@foo", // a URL
	} {
		if _, err := c.Fetch(t.Context(), id); err == nil {
			t.Errorf("Fetch(%q) succeeded, want error", id)
		}
	}

	if got := n.Load(); got != 0 {
		t.Errorf("server received %d requests, want 0", got)
	}
}

func TestFetchRejectsFeedForOtherChannelWithoutRetrying(t *testing.T) {
	srv, n := serve(t, serveFile(t, http.StatusOK, "uploads.xml"))

	synctest.Test(t, func(t *testing.T) {
		c := &feed.Client{HTTPClient: bubbleClient(), Endpoint: srv.URL, Attempts: 3}

		if _, err := c.Fetch(t.Context(), "UCxxxxxxxxxxxxxxxxxxxxxx"); err == nil {
			t.Error("Fetch() succeeded for a feed that names another channel, want error")
		}

		if got := n.Load(); got != 1 {
			t.Errorf("server received %d requests, want 1", got)
		}
	})
}

func TestFetchRejectsOversizedFeed(t *testing.T) {
	uploads := readTestdata(t, "uploads.xml")
	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		i := bytes.Index(uploads, []byte("<entry>"))
		w.Write(uploads[:i])
		w.Write([]byte("<!--" + strings.Repeat(" ", 1<<20) + "-->"))
		w.Write(uploads[i:])
	})
	c := &feed.Client{Endpoint: srv.URL, Attempts: 1}

	_, err := c.Fetch(t.Context(), channelID)
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("Fetch() error = %v, want it to say the response is too large", err)
	}
}

// bubbleClient returns an HTTP client for tests that run in a synctest
// bubble, where retry delays take no real time. The bubble's clock doesn't
// advance while a goroutine in it waits on the network, so the client keeps
// no idle connections and the tests start their servers outside the bubble.
func bubbleClient() *http.Client {
	return &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
}

func TestFetchRetriesIntermittentFailures(t *testing.T) {
	notFound := serveFile(t, http.StatusNotFound, "notfound.html")
	uploads := serveFile(t, http.StatusOK, "uploads.xml")

	var calls atomic.Int32

	srv, n := serve(t, func(w http.ResponseWriter, r *http.Request) {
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
		c := &feed.Client{HTTPClient: bubbleClient(), Endpoint: srv.URL, Attempts: 3, RetryDelay: 5 * time.Second}
		start := time.Now()

		f, err := c.Fetch(t.Context(), channelID)
		if err != nil {
			t.Fatalf("Fetch() error = %v", err)
		}

		if len(f.Videos) != 15 {
			t.Errorf("got %d videos, want 15", len(f.Videos))
		}

		if got := n.Load(); got != 3 {
			t.Errorf("server received %d requests, want 3", got)
		}

		if got, want := time.Since(start), 10*time.Second; got != want {
			t.Errorf("Fetch() took %v, want %v", got, want)
		}
	})
}

func TestFetchGivesUpAfterAttempts(t *testing.T) {
	srv, n := serve(t, serveFile(t, http.StatusNotFound, "notfound.html"))

	synctest.Test(t, func(t *testing.T) {
		c := &feed.Client{HTTPClient: bubbleClient(), Endpoint: srv.URL, Attempts: 4, RetryDelay: time.Second}
		start := time.Now()

		_, err := c.Fetch(t.Context(), channelID)
		if err == nil {
			t.Fatal("Fetch() succeeded, want error")
		}

		if !strings.Contains(err.Error(), "404") {
			t.Errorf("Fetch() error = %q, want it to mention the 404 status", err)
		}

		if got := n.Load(); got != 4 {
			t.Errorf("server received %d requests, want 4", got)
		}

		if got, want := time.Since(start), 3*time.Second; got != want {
			t.Errorf("Fetch() took %v, want %v", got, want)
		}
	})
}

func TestFetchRetriesUnparsableResponse(t *testing.T) {
	uploads := readTestdata(t, "uploads.xml")

	var calls atomic.Int32

	srv, n := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Write(uploads[:5000])
			return
		}

		w.Write(uploads)
	})

	synctest.Test(t, func(t *testing.T) {
		c := &feed.Client{HTTPClient: bubbleClient(), Endpoint: srv.URL, Attempts: 2, RetryDelay: time.Second}
		if _, err := c.Fetch(t.Context(), channelID); err != nil {
			t.Fatalf("Fetch() error = %v", err)
		}

		if got := n.Load(); got != 2 {
			t.Errorf("server received %d requests, want 2", got)
		}
	})
}

func TestFetchStopsWhenContextDone(t *testing.T) {
	srv, n := serve(t, serveFile(t, http.StatusNotFound, "notfound.html"))

	synctest.Test(t, func(t *testing.T) {
		c := &feed.Client{HTTPClient: bubbleClient(), Endpoint: srv.URL, Attempts: 5, RetryDelay: 10 * time.Second}

		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()

		start := time.Now()

		_, err := c.Fetch(ctx, channelID)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Fetch() error = %v, want %v", err, context.DeadlineExceeded)
		}

		if got := n.Load(); got != 2 {
			t.Errorf("server received %d requests, want 2", got)
		}

		if got, want := time.Since(start), 15*time.Second; got != want {
			t.Errorf("Fetch() took %v, want %v", got, want)
		}
	})
}
