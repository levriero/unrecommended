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

// ChannelID returns the ID of the channel that rawURL points to. It accepts
// youtube.com URLs with or without the scheme, such as
// "https://www.youtube.com/@name", "youtube.com/c/name" or
// "https://www.youtube.com/channel/UC…/videos", and a bare "@name" handle.
//
// ChannelID reads the ID from a /channel/ URL without a request and asks
// YouTube about other URLs. It returns an error wrapping ErrNotChannel if the
// input isn't a youtube.com URL, or YouTube doesn't know it or says it points
// to something other than a channel. Any other error means ChannelID couldn't
// reach YouTube or use its reply, such as a status other than 200 or 404.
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
