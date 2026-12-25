package youtube

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultFeedEndpoint is the address of YouTube's undocumented Atom feeds.
const DefaultFeedEndpoint = "https://www.youtube.com/feeds/videos.xml"

const (
	defaultFeedAttempts   = 3
	defaultFeedRetryDelay = 2 * time.Second
)

// A Feed holds the channel and videos read from a feed of long-form uploads.
type Feed struct {
	ChannelID   string
	ChannelName string
	Videos      []Video
}

// A Video is an entry in a feed.
type Video struct {
	ID        string
	Title     string
	Published time.Time
}

type atomFeed struct {
	XMLName   xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	ChannelID string      `xml:"http://www.youtube.com/xml/schemas/2015 channelId"`
	Author    string      `xml:"author>name"`
	Entries   []atomEntry `xml:"entry"`
}

type atomEntry struct {
	VideoID   string `xml:"http://www.youtube.com/xml/schemas/2015 videoId"`
	Title     string `xml:"title"`
	Published string `xml:"published"`
}

// ParseFeed reads an Atom feed, taking the channel name from the author. It
// requires a channel ID and name, and a video ID, title and valid publication
// time for each entry.
func ParseFeed(r io.Reader) (*Feed, error) {
	var af atomFeed
	if err := xml.NewDecoder(r).Decode(&af); err != nil {
		return nil, fmt.Errorf("youtube: parse feed: %w", err)
	}

	if af.ChannelID == "" {
		return nil, errors.New("youtube: parse feed: no channel ID")
	}

	if af.Author == "" {
		return nil, errors.New("youtube: parse feed: no author name")
	}

	f := &Feed{
		ChannelID:   af.ChannelID,
		ChannelName: af.Author,
		Videos:      make([]Video, 0, len(af.Entries)),
	}
	for i, e := range af.Entries {
		if e.VideoID == "" {
			return nil, fmt.Errorf("youtube: parse feed: entry %d has no video ID", i)
		}

		if e.Title == "" {
			return nil, fmt.Errorf("youtube: parse feed: video %s has no title", e.VideoID)
		}

		published, err := time.Parse(time.RFC3339, e.Published)
		if err != nil {
			return nil, fmt.Errorf("youtube: parse feed: video %s: publish time: %w", e.VideoID, err)
		}

		f.Videos = append(f.Videos, Video{
			ID:        e.VideoID,
			Title:     e.Title,
			Published: published.UTC(),
		})
	}

	return f, nil
}

// Feed reads the uploads feed for a channel ID. It rejects invalid IDs before
// sending a request and never retries a feed for a different channel.
//
// Feed retries other failures, including HTTP 404 (sometimes temporary),
// malformed feeds and responses over 1 MiB. It returns the last error or
// wraps ctx.Err() if cancelled.
func (c *Client) Feed(ctx context.Context, channelID string) (*Feed, error) {
	if !validChannelID(channelID) {
		return nil, fmt.Errorf("youtube: invalid channel ID %q", channelID)
	}

	u, err := url.Parse(cmp.Or(c.FeedEndpoint, DefaultFeedEndpoint))
	if err != nil {
		return nil, fmt.Errorf("youtube: endpoint: %w", err)
	}
	// The UULF prefix selects the channel's long-form uploads. YouTube doesn't
	// document it, so it could stop working without notice.
	q := u.Query()
	q.Set("playlist_id", "UULF"+strings.TrimPrefix(channelID, "UC"))
	u.RawQuery = q.Encode()
	feedURL := u.String()

	attempts := max(cmp.Or(c.FeedAttempts, defaultFeedAttempts), 1)
	delay := cmp.Or(c.FeedRetryDelay, defaultFeedRetryDelay)

	for attempt := 1; ; attempt++ {
		var f *Feed

		f, err = c.fetchFeed(ctx, feedURL)
		if err == nil && f.ChannelID != channelID {
			return nil, fmt.Errorf("youtube: fetch feed of %s: feed lists channel %s", channelID, f.ChannelID)
		}

		if err == nil {
			return f, nil
		}

		if attempt == attempts {
			break
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("youtube: fetch feed of %s: %w (attempt %d: %w)", channelID, ctx.Err(), attempt, err)
		case <-time.After(delay):
		}
	}

	return nil, fmt.Errorf("youtube: fetch feed of %s: gave up after %d attempts: %w", channelID, attempts, err)
}

func (c *Client) fetchFeed(ctx context.Context, feedURL string) (*Feed, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}

	resp, err := cmp.Or(c.HTTPClient, defaultHTTPClient).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", feedURL, resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize+1))
	if err != nil {
		return nil, err
	}

	if len(body) > maxResponseSize {
		return nil, fmt.Errorf("GET %s: response larger than %d bytes", feedURL, maxResponseSize)
	}

	return ParseFeed(bytes.NewReader(body))
}

func validChannelID(id string) bool {
	rest, ok := strings.CutPrefix(id, "UC")
	if !ok || len(rest) != 22 {
		return false
	}

	for _, r := range rest {
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}

	return true
}
