// Package youtube reads channel feeds, and looks up channel and video details
// through the undocumented API used by YouTube’s website.
package youtube

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultEndpoint is the address of YouTube's internal API.
const DefaultEndpoint = "https://www.youtube.com/youtubei/v1"

const maxResponseSize = 1 << 20

// The API rejects a request without a client name and version with
// "400 FAILED_PRECONDITION". It accepts this fixed version.
var webClient = json.RawMessage(`{"client": {"clientName": "WEB", "clientVersion": "2.20260101.00.00"}}`)

var defaultHTTPClient = &http.Client{Timeout: 30 * time.Second}

// ErrNotFound is the error that VideoLength and ChannelPicture wrap when YouTube
// doesn't have the video or picture.
var ErrNotFound = errors.New("not found")

// A Client reads feeds and calls the API. The zero value is ready to use. Only
// Feed retries.
type Client struct {
	// HTTPClient defaults to a client with a 30-second timeout.
	HTTPClient *http.Client

	// Endpoint defaults to [DefaultEndpoint].
	Endpoint string

	// FeedEndpoint defaults to [DefaultFeedEndpoint].
	FeedEndpoint string

	// FeedAttempts defaults to three. A negative value disables retries.
	FeedAttempts int

	// FeedRetryDelay defaults to two seconds. A negative value disables
	// the delay.
	FeedRetryDelay time.Duration
}

// VideoLength returns how long the video with the given ID is.
func (c *Client) VideoLength(ctx context.Context, videoID string) (time.Duration, error) {
	var reply struct {
		Video *struct {
			Seconds int64 `json:"lengthSeconds,string"`
		} `json:"videoDetails"`
	}

	if err := c.call(ctx, "player", request{VideoID: videoID}, "videoDetails.lengthSeconds", &reply); err != nil {
		return 0, fmt.Errorf("youtube: length of video %s: %w", videoID, err)
	}

	if reply.Video == nil {
		return 0, fmt.Errorf("youtube: length of video %s: %w", videoID, ErrNotFound)
	}

	return time.Duration(reply.Video.Seconds) * time.Second, nil
}

type channelMetadata struct {
	Avatar struct {
		Thumbnails []struct {
			URL string `json:"url"`
		} `json:"thumbnails"`
	} `json:"avatar"`
}

// ChannelPicture returns the address of a 176-pixel square picture of the
// channel with the given ID.
func (c *Client) ChannelPicture(ctx context.Context, channelID string) (string, error) {
	var reply struct {
		Metadata struct {
			Channel channelMetadata `json:"channelMetadataRenderer"`
		} `json:"metadata"`
	}

	if err := c.call(ctx, "browse", request{BrowseID: channelID}, "metadata.channelMetadataRenderer.avatar", &reply); err != nil {
		return "", fmt.Errorf("youtube: picture of channel %s: %w", channelID, err)
	}

	pictures := reply.Metadata.Channel.Avatar.Thumbnails
	if len(pictures) == 0 {
		return "", fmt.Errorf("youtube: picture of channel %s: %w", channelID, ErrNotFound)
	}

	// YouTube's image server scales a picture to the size after the "=".
	base, _, _ := strings.Cut(pictures[0].URL, "=")

	return base + "=s176", nil
}

type request struct {
	Context  json.RawMessage `json:"context"`
	BrowseID string          `json:"browseId,omitempty"`
	URL      string          `json:"url,omitempty"`
	VideoID  string          `json:"videoId,omitempty"`
}

func (c *Client) call(ctx context.Context, method string, r request, fields string, reply any) error {
	r.Context = webClient

	body, err := json.Marshal(r)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cmp.Or(c.Endpoint, DefaultEndpoint)+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	// The API replies with only these fields, and with 400 if it doesn't have
	// one of them.
	req.Header.Set("X-Goog-FieldMask", fields)

	resp, err := cmp.Or(c.HTTPClient, defaultHTTPClient).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("YouTube replied %s", resp.Status)
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(reply); err != nil {
		return fmt.Errorf("reading YouTube's reply: %w", err)
	}

	return nil
}
