package youtube

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/levriero/unrecommended/internal/feed"
)

// ErrNotChannel is the error that ChannelID wraps when its input isn't the URL
// of a YouTube channel that exists.
var ErrNotChannel = errors.New("not a YouTube channel URL")

// ChannelID resolves a bare @handle or a youtube.com channel URL with or
// without a scheme. It reads IDs from /channel/ URLs without checking that
// the channel exists. Other inputs may require a request to YouTube.
//
// Invalid inputs and unknown channels yield errors wrapping [ErrNotChannel].
// Other errors indicate a failed request or an unusable response.
func (c *Client) ChannelID(ctx context.Context, rawURL string) (string, error) {
	u, err := parseChannelURL(rawURL)
	if err != nil {
		return "", fmt.Errorf("youtube: %q: %w", rawURL, err)
	}

	if rest, ok := strings.CutPrefix(u.Path, "/channel/"); ok {
		id, _, _ := strings.Cut(rest, "/")
		if !feed.ValidChannelID(id) {
			return "", fmt.Errorf("youtube: %q: %w", rawURL, ErrNotChannel)
		}

		return id, nil
	}

	var reply struct {
		Endpoint struct {
			Browse struct {
				ID string `json:"browseId"`
			} `json:"browseEndpoint"`
		} `json:"endpoint"`
	}

	err = c.call(ctx, "navigation/resolve_url", request{URL: u.String()}, "endpoint.browseEndpoint.browseId", &reply)
	if err != nil && !errors.Is(err, errNotFound) {
		return "", fmt.Errorf("youtube: channel ID of %s: %w", u, err)
	}

	// YouTube resolves a video URL to a watchEndpoint, which has no browseId.
	id := reply.Endpoint.Browse.ID
	if !feed.ValidChannelID(id) {
		return "", fmt.Errorf("youtube: channel ID of %s: %w", u, ErrNotChannel)
	}

	return id, nil
}

func parseChannelURL(rawURL string) (*url.URL, error) {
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
