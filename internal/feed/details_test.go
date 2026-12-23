package feed_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/levriero/unrecommended/internal/feed"
)

func TestFetchDetails(t *testing.T) {
	var gotPath, gotLanguage, gotCookie string

	page := serveFile(t, http.StatusOK, "videos.html")
	srv, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotLanguage, gotCookie = r.URL.Path, r.Header.Get("Accept-Language"), r.Header.Get("Cookie")
		page(w, r)
	})
	c := &feed.Client{ChannelEndpoint: srv.URL + "/channel/"}

	d, err := c.FetchDetails(t.Context(), channelID)
	if err != nil {
		t.Fatalf("FetchDetails() error = %v", err)
	}

	if want := "/channel/" + channelID + "/videos"; gotPath != want {
		t.Errorf("request path = %q, want %q", gotPath, want)
	}

	if gotLanguage != "en" {
		t.Errorf("request asks for language %q, want en, which writes lengths with colons", gotLanguage)
	}

	if gotCookie != "SOCS=CAI" {
		t.Errorf("request has cookie %q, want SOCS=CAI, which avoids YouTube's consent page", gotCookie)
	}

	if !strings.HasPrefix(d.Picture, "https://yt3.googleusercontent.com/") || !strings.Contains(d.Picture, "=s176-") {
		t.Errorf("Picture = %q, want a 176-pixel picture from yt3.googleusercontent.com", d.Picture)
	}

	if len(d.Lengths) != 15 {
		t.Errorf("Lengths has %d videos, want 15", len(d.Lengths))
	}

	for id, want := range map[string]time.Duration{
		"1BL7yrV1BBQ": 12*time.Minute + 53*time.Second,
		"d5Ay3q4u3oE": time.Hour + 22*time.Minute + 42*time.Second,
	} {
		if got := d.Lengths[id]; got != want {
			t.Errorf("Lengths[%s] = %v, want %v", id, got, want)
		}
	}
}

func TestFetchDetailsLeavesOutVideosWithoutLength(t *testing.T) {
	page := strings.Replace(string(readTestdata(t, "videos.html")), `"12:53"`, `"LIVE"`, 1)

	srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(page)) })
	c := &feed.Client{ChannelEndpoint: srv.URL}

	d, err := c.FetchDetails(t.Context(), channelID)
	if err != nil {
		t.Fatalf("FetchDetails() error = %v", err)
	}

	if got, ok := d.Lengths["1BL7yrV1BBQ"]; ok || len(d.Lengths) != 14 {
		t.Errorf("FetchDetails() gives a live stream the length %v among %d lengths, want it left out of 14", got, len(d.Lengths))
	}
}

func TestFetchDetailsRejects(t *testing.T) {
	for _, tt := range []struct {
		name, channelID string
		status          int
		body            string
	}{
		{"error status", channelID, http.StatusNotFound, string(readTestdata(t, "videos.html"))},
		{"page without data", channelID, http.StatusOK, "<!doctype html><title>Before you continue</title>"},
		{"data without a channel", channelID, http.StatusOK, "<script>var ytInitialData = {};</script>"},
		{"truncated data", channelID, http.StatusOK, string(readTestdata(t, "videos.html"))[:5000]},
		{"page for another channel", "UCxxxxxxxxxxxxxxxxxxxxxx", http.StatusOK, string(readTestdata(t, "videos.html"))},
		{"invalid channel ID", "../watch", http.StatusOK, string(readTestdata(t, "videos.html"))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body))
			})
			c := &feed.Client{ChannelEndpoint: srv.URL}

			if d, err := c.FetchDetails(t.Context(), tt.channelID); err == nil {
				t.Errorf("FetchDetails() = %+v, want error", d)
			}
		})
	}
}
