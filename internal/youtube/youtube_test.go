package youtube_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/levriero/unrecommended/internal/youtube"
)

func newClient(t *testing.T, wantPath, wantID string, status int, reply string) *youtube.Client {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != wantPath || !strings.Contains(string(body), `"`+wantID+`"`) {
			t.Errorf("request = %s %s, want %s with ID %s", r.URL.Path, body, wantPath, wantID)
		}

		w.WriteHeader(status)
		w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)

	return &youtube.Client{Endpoint: srv.URL}
}

func readTestdata(t *testing.T, name string) string {
	t.Helper()

	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func TestVideoLength(t *testing.T) {
	const id = "1BL7yrV1BBQ"

	c := newClient(t, "/player", id, http.StatusOK, readTestdata(t, "player.json"))

	got, err := c.VideoLength(t.Context(), id)
	if want := 12*time.Minute + 53*time.Second; err != nil || got != want {
		t.Errorf("VideoLength() = %v, %v, want %v", got, err, want)
	}
}

func TestVideoLengthErrors(t *testing.T) {
	const id = "aaaaaaaaaaa"

	for _, tt := range []struct {
		name   string
		status int
		reply  string
	}{
		{"video that doesn't exist", http.StatusOK, "{}"},
		{"field that YouTube has renamed", http.StatusBadRequest, readTestdata(t, "player.json")},
		{"reply that isn't JSON", http.StatusOK, "<!doctype html>"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := newClient(t, "/player", id, tt.status, tt.reply)
			if got, err := c.VideoLength(t.Context(), id); err == nil {
				t.Errorf("VideoLength() = %v, want an error", got)
			}
		})
	}
}

func TestChannelPicture(t *testing.T) {
	const id = "UC_BzFbxG2za3bp5NRRRXJSw"

	c := newClient(t, "/browse", id, http.StatusOK, readTestdata(t, "browse.json"))

	const want = "https://yt3.googleusercontent.com/ytc/AIdro_n9LDT-mntkADLpiqw_jAX5EJI3XXANWAtPmZIXQG5-vA=s176"
	if got, err := c.ChannelPicture(t.Context(), id); err != nil || got != want {
		t.Errorf("ChannelPicture() = %q, %v, want %q", got, err, want)
	}

	c = newClient(t, "/browse", id, http.StatusOK, "{}")
	if got, err := c.ChannelPicture(t.Context(), id); err == nil {
		t.Errorf("ChannelPicture() of a channel that doesn't exist = %q, want an error", got)
	}
}
