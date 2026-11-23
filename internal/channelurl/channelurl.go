// Package channelurl finds the ID of the YouTube channel that a URL points
// to, such as an @handle URL.
package channelurl

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/levriero/unrecommended/internal/feed"
)

// DefaultEndpoint is the endpoint of YouTube's internal API that resolves a
// URL to the page it points to. YouTube doesn't document it.
const DefaultEndpoint = "https://www.youtube.com/youtubei/v1/navigation/resolve_url"

// The endpoint rejects a request without a client name and version with
// "400 FAILED_PRECONDITION". It accepts this fixed version.
const (
	clientName    = "WEB"
	clientVersion = "2.20260101.00.00"
)

const maxResponseSize = 1 << 20

var defaultHTTPClient = &http.Client{Timeout: 30 * time.Second}

// ErrNotChannel is the error that Resolve wraps when its input isn't the URL
// of a YouTube channel that exists.
var ErrNotChannel = errors.New("not a YouTube channel URL")

// A Resolver finds channel IDs. The zero value is ready to use.
type Resolver struct {
	// HTTPClient sends the requests. If it is nil, Resolve uses a client
	// with a 30-second timeout.
	HTTPClient *http.Client

	// Endpoint is the URL Resolve sends requests to. If it is empty, Resolve
	// uses DefaultEndpoint.
	Endpoint string
}

// Resolve returns the ID of the channel that rawURL points to. It accepts
// youtube.com URLs with or without the scheme, such as
// "https://www.youtube.com/@name", "youtube.com/c/name" or
// "https://www.youtube.com/channel/UC…/videos", and a bare "@name" handle.
//
// Resolve reads the ID from a /channel/ URL itself. For other URLs it asks
// YouTube, and returns an error wrapping ErrNotChannel if YouTube doesn't
// know the URL or says it points to something other than a channel. It also
// wraps ErrNotChannel for input that isn't a youtube.com URL. Any other error
// means Resolve couldn't reach YouTube or couldn't use its reply, such as a
// status other than 200 or 404; Resolve doesn't retry.
func (r *Resolver) Resolve(ctx context.Context, rawURL string) (string, error) {
	u, err := parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("channelurl: %q: %w", rawURL, err)
	}

	if rest, ok := strings.CutPrefix(u.Path, "/channel/"); ok {
		id, _, _ := strings.Cut(rest, "/")
		if !feed.ValidChannelID(id) {
			return "", fmt.Errorf("channelurl: %q: %w", rawURL, ErrNotChannel)
		}

		return id, nil
	}

	id, err := r.resolve(ctx, u.String())
	if err != nil {
		return "", fmt.Errorf("channelurl: resolve %s: %w", u, err)
	}

	return id, nil
}

// parse returns rawURL as an https://www.youtube.com URL without a query or
// fragment.
func parse(rawURL string) (*url.URL, error) {
	s := strings.TrimSpace(rawURL)
	if strings.HasPrefix(s, "@") {
		s = "www.youtube.com/" + s
	}

	if !strings.Contains(s, "://") {
		s = "https://" + s
	}

	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, ErrNotChannel
	}

	switch strings.ToLower(u.Hostname()) {
	case "youtube.com", "www.youtube.com", "m.youtube.com":
	default:
		return nil, ErrNotChannel
	}

	if u.Path == "" || u.Path == "/" {
		return nil, ErrNotChannel
	}

	return &url.URL{Scheme: "https", Host: "www.youtube.com", Path: u.Path}, nil
}

func (r *Resolver) resolve(ctx context.Context, channelURL string) (string, error) {
	var reqBody struct {
		Context struct {
			Client struct {
				ClientName    string `json:"clientName"`
				ClientVersion string `json:"clientVersion"`
			} `json:"client"`
		} `json:"context"`
		URL string `json:"url"`
	}

	reqBody.Context.Client.ClientName = clientName
	reqBody.Context.Client.ClientVersion = clientVersion
	reqBody.URL = channelURL

	b, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cmp.Or(r.Endpoint, DefaultEndpoint), bytes.NewReader(b))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := cmp.Or(r.HTTPClient, defaultHTTPClient).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return "", ErrNotChannel
	}

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("YouTube replied %s", resp.Status)
	}

	var respBody struct {
		Endpoint struct {
			BrowseEndpoint struct {
				BrowseID string `json:"browseId"`
			} `json:"browseEndpoint"`
		} `json:"endpoint"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(&respBody); err != nil {
		return "", fmt.Errorf("reading YouTube's reply: %w", err)
	}
	// A video URL resolves to a watchEndpoint and has no browseId.
	id := respBody.Endpoint.BrowseEndpoint.BrowseID
	if !feed.ValidChannelID(id) {
		return "", ErrNotChannel
	}

	return id, nil
}
