package details_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/levriero/unrecommended/internal/details"
	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

const channelID = "UCaaaaaaaaaaaaaaaaaaaaaa"

func newFeed(ids ...string) *feed.Feed {
	f := &feed.Feed{ChannelID: channelID, ChannelName: "A"}
	for i, id := range ids {
		f.Videos = append(f.Videos, feed.Video{ID: id, Title: id, Published: time.Now().Add(-time.Duration(i) * time.Hour)})
	}

	return f
}

func TestUpdate(t *testing.T) {
	var requests []string

	mux := http.NewServeMux()
	mux.HandleFunc("POST /browse", func(w http.ResponseWriter, _ *http.Request) {
		requests = append(requests, "picture")

		w.Write([]byte(`{"metadata": {"channelMetadataRenderer": {"avatar": {"thumbnails": [{"url": "https://example.com/a=s900"}]}}}}`))
	})
	mux.HandleFunc("POST /player", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"broken"`) {
			requests = append(requests, "broken")

			w.WriteHeader(http.StatusInternalServerError)

			return
		}

		if strings.Contains(string(body), `"missing"`) {
			requests = append(requests, "missing")

			w.Write([]byte(`{}`))

			return
		}

		requests = append(requests, "length")

		w.Write([]byte(`{"videoDetails": {"lengthSeconds": "90"}}`))
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	if _, err := s.AddChannel(t.Context(), newFeed("v2", "v1"), store.Subscribed, 0); err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct {
		name    string
		videos  []string
		want    []string
		wantErr bool
	}{
		{"new channel", []string{"v2", "v1"}, []string{"picture", "length", "length"}, false},
		{"nothing new", []string{"v2", "v1"}, nil, false},
		{"new video", []string{"v3", "v2", "v1"}, []string{"picture", "length"}, false},
		{"error", []string{"broken", "v4", "v3"}, []string{"picture", "broken"}, true},
		{"missing video", []string{"missing", "v5", "v3"}, []string{"picture", "missing", "length"}, true},
	} {
		requests = nil

		if err := s.RecordFetch(t.Context(), newFeed(step.videos...)); err != nil {
			t.Fatal(err)
		}

		c, err := s.Channel(t.Context(), channelID)
		if err != nil {
			t.Fatal(err)
		}

		err = details.Update(t.Context(), s, &youtube.Client{Endpoint: srv.URL}, c)
		if (err != nil) != step.wantErr || !slices.Equal(requests, step.want) {
			t.Errorf("%s: Update() error = %v after requests %v, want error %t after %v", step.name, err, requests, step.wantErr, step.want)
		}
	}

	for _, id := range []string{"v3", "v5"} {
		v, err := s.Video(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}

		if v.Length != 90*time.Second || v.ChannelPicture != "https://example.com/a=s176" {
			t.Errorf("Video(%s) = %+v, want a length of 1m30s and a picture", id, v)
		}
	}
}
