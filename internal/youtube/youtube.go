// Package youtube looks up channel IDs, channel pictures and video lengths with
// the internal API that YouTube's website uses.
//
// YouTube doesn't document the API.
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

var errNotFound = errors.New("not found")

// A Client calls the API. The zero value is ready to use. Its methods don't
// retry.
type Client struct {
	// HTTPClient sends the requests. If it is nil, the Client uses one with a
	// 30-second timeout.
	HTTPClient *http.Client

	// Endpoint is the address of the API. If it is empty, the Client uses
	// DefaultEndpoint.
	Endpoint string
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
		return 0, fmt.Errorf("youtube: length of video %s: %w", videoID, errNotFound)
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
		return "", fmt.Errorf("youtube: picture of channel %s: %w", channelID, errNotFound)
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
		return errNotFound
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("YouTube replied %s", resp.Status)
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(reply); err != nil {
		return fmt.Errorf("reading YouTube's reply: %w", err)
	}

	return nil
}
