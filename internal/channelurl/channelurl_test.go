package channelurl_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/levriero/unrecommended/internal/channelurl"
)

// bashbunni is the ID of the channel in testdata/channel.json, which is the
// response for https://www.youtube.com/@bashbunni.
const bashbunni = "UC9H0HzpKf5JlazkADWnW1Jw"

// serve returns a resolver whose endpoint replies with the given status and
// test data file, and a pointer to the url field of the last request body.
func serve(t *testing.T, status int, name string) (*channelurl.Resolver, *atomic.Pointer[string]) {
	t.Helper()

	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}

	var gotURL atomic.Pointer[string]

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Context struct {
				Client struct{ ClientName, ClientVersion string }
			}
			URL string
		}

		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || json.Unmarshal(body, &req) != nil ||
			req.Context.Client.ClientName == "" || req.Context.Client.ClientVersion == "" {
			t.Errorf("request = %s %s, want POST with a JSON body naming the client", r.Method, body)
		}

		gotURL.Store(&req.URL)
		w.WriteHeader(status)
		w.Write(b)
	}))
	t.Cleanup(srv.Close)

	return &channelurl.Resolver{Endpoint: srv.URL}, &gotURL
}

func TestResolve(t *testing.T) {
	tests := []struct {
		in, wantSent string
	}{
		{"https://www.youtube.com/@bashbunni", "https://www.youtube.com/@bashbunni"},
		{"https://youtube.com/@bashbunni/videos?si=x#top", "https://www.youtube.com/@bashbunni/videos"},
		{"youtube.com/@bashbunni", "https://www.youtube.com/@bashbunni"},
		{"m.youtube.com/c/bashbunni", "https://www.youtube.com/c/bashbunni"},
		{"  @bashbunni ", "https://www.youtube.com/@bashbunni"},
		{"YouTube.com/@bashbunni", "https://www.youtube.com/@bashbunni"},
		{"https://www.youtube.com:443/@bashbunni", "https://www.youtube.com/@bashbunni"},
	}
	for _, tt := range tests {
		r, gotURL := serve(t, http.StatusOK, "channel.json")

		id, err := r.Resolve(t.Context(), tt.in)
		if err != nil || id != bashbunni {
			t.Errorf("Resolve(%q) = %q, %v, want %q", tt.in, id, err, bashbunni)
		}

		if got := gotURL.Load(); got == nil || *got != tt.wantSent {
			t.Errorf("Resolve(%q) asked YouTube to resolve %v, want %q", tt.in, got, tt.wantSent)
		}
	}
}

func TestResolveChannelURLWithoutRequest(t *testing.T) {
	r, gotURL := serve(t, http.StatusOK, "channel.json")

	const id = "UC_BzFbxG2za3bp5NRRRXJSw"
	for _, in := range []string{
		"https://www.youtube.com/channel/" + id,
		"https://www.youtube.com/channel/" + id + "/videos",
		"www.youtube.com/channel/" + id,
	} {
		if got, err := r.Resolve(t.Context(), in); err != nil || got != id {
			t.Errorf("Resolve(%q) = %q, %v, want %q", in, got, err, id)
		}
	}

	if gotURL.Load() != nil {
		t.Error("Resolve() sent a request for a /channel/ URL")
	}
}

func TestResolveNotChannel(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		status int
		file   string
	}{
		{"unknown handle", "https://www.youtube.com/@doesnotexist-zz9q", http.StatusNotFound, "notfound.json"},
		{"video URL", "https://www.youtube.com/watch?v=vDmjw-c_R2k", http.StatusOK, "watch.json"},
		{"other site", "https://example.com/@bashbunni", http.StatusOK, "channel.json"},
		{"bad channel ID", "https://www.youtube.com/channel/UCnope", http.StatusOK, "channel.json"},
		{"empty", "", http.StatusOK, "channel.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := serve(t, tt.status, tt.file)
			if id, err := r.Resolve(t.Context(), tt.in); !errors.Is(err, channelurl.ErrNotChannel) {
				t.Errorf("Resolve(%q) = %q, %v, want ErrNotChannel", tt.in, id, err)
			}
		})
	}
}

func TestResolveServerError(t *testing.T) {
	r, _ := serve(t, http.StatusInternalServerError, "notfound.json")

	_, err := r.Resolve(t.Context(), "https://www.youtube.com/@bashbunni")
	if err == nil || errors.Is(err, channelurl.ErrNotChannel) {
		t.Errorf("Resolve() error = %v, want an error other than ErrNotChannel", err)
	}
}
