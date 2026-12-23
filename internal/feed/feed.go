// Package feed fetches and parses the Atom feed of a YouTube channel's
// long-form uploads playlist, and the channel's page for the details the feed
// leaves out.
//
// YouTube documents neither of them.
package feed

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

// DefaultEndpoint is YouTube's feed endpoint.
const DefaultEndpoint = "https://www.youtube.com/feeds/videos.xml"

const (
	defaultAttempts   = 3
	defaultRetryDelay = 2 * time.Second

	maxFeedSize = 1 << 20
)

var defaultHTTPClient = &http.Client{Timeout: 30 * time.Second}

// A Feed holds the channel and videos read from an uploads feed.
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

// Parse reads a channel's uploads feed from r. It takes the channel name from
// the feed's author, because the feed's title is always "Videos". Parse
// returns an error if r doesn't hold an Atom feed, if the feed has no channel
// ID or author name, or if an entry has no video ID, title or valid publish
// time.
func Parse(r io.Reader) (*Feed, error) {
	var af atomFeed
	if err := xml.NewDecoder(r).Decode(&af); err != nil {
		return nil, fmt.Errorf("feed: parse: %w", err)
	}

	if af.ChannelID == "" {
		return nil, errors.New("feed: parse: no channel ID")
	}

	if af.Author == "" {
		return nil, errors.New("feed: parse: no author name")
	}

	f := &Feed{
		ChannelID:   af.ChannelID,
		ChannelName: af.Author,
		Videos:      make([]Video, 0, len(af.Entries)),
	}
	for i, e := range af.Entries {
		if e.VideoID == "" {
			return nil, fmt.Errorf("feed: parse: entry %d has no video ID", i)
		}

		if e.Title == "" {
			return nil, fmt.Errorf("feed: parse: video %s has no title", e.VideoID)
		}

		published, err := time.Parse(time.RFC3339, e.Published)
		if err != nil {
			return nil, fmt.Errorf("feed: parse: video %s: publish time: %w", e.VideoID, err)
		}

		f.Videos = append(f.Videos, Video{
			ID:        e.VideoID,
			Title:     e.Title,
			Published: published.UTC(),
		})
	}

	return f, nil
}

// A Client fetches channel feeds. The zero value is ready to use.
type Client struct {
	// HTTPClient sends the requests. If it is nil, the client uses one with
	// a 30-second timeout.
	HTTPClient *http.Client

	// Endpoint is the URL Fetch requests feeds from. If it is empty, Fetch
	// uses DefaultEndpoint.
	Endpoint string

	// ChannelEndpoint is the address that FetchDetails adds a channel ID and
	// "/videos" to. If it is empty, FetchDetails uses DefaultChannelEndpoint.
	ChannelEndpoint string

	// Attempts is how many times Fetch tries before it gives up. If it is
	// zero, Fetch tries 3 times; if it is negative, Fetch tries once.
	Attempts int

	// RetryDelay is how long Fetch waits between attempts. If it is zero,
	// Fetch waits 2 seconds; if it is negative, Fetch doesn't wait.
	RetryDelay time.Duration
}

// Fetch downloads and parses the uploads feed of the channel with the given
// ID, which must be a "UC" channel ID rather than a handle or URL. Fetch
// returns an error without sending a request if the ID isn't valid, and
// without retrying if the feed is for another channel.
//
// YouTube's feed endpoint sometimes returns 404 or 500 for channels that work,
// so Fetch retries all other failures, including a 404, a response that Parse
// rejects and a response larger than 1 MiB. It stops after the number of
// attempts set in c.Attempts and returns the last attempt's error. If ctx is
// done first, Fetch stops waiting and returns an error that wraps ctx.Err().
func (c *Client) Fetch(ctx context.Context, channelID string) (*Feed, error) {
	if !ValidChannelID(channelID) {
		return nil, fmt.Errorf("feed: invalid channel ID %q", channelID)
	}

	u, err := url.Parse(cmp.Or(c.Endpoint, DefaultEndpoint))
	if err != nil {
		return nil, fmt.Errorf("feed: endpoint: %w", err)
	}
	// The UULF prefix selects the channel's long-form uploads. YouTube doesn't
	// document it, so it could stop working without notice.
	q := u.Query()
	q.Set("playlist_id", "UULF"+strings.TrimPrefix(channelID, "UC"))
	u.RawQuery = q.Encode()
	feedURL := u.String()

	attempts := max(cmp.Or(c.Attempts, defaultAttempts), 1)
	delay := cmp.Or(c.RetryDelay, defaultRetryDelay)

	for attempt := 1; ; attempt++ {
		var f *Feed

		f, err = c.fetchOnce(ctx, feedURL)
		if err == nil && f.ChannelID != channelID {
			return nil, fmt.Errorf("feed: fetch %s: feed lists channel %s", channelID, f.ChannelID)
		}

		if err == nil {
			return f, nil
		}

		if attempt == attempts {
			break
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("feed: fetch %s: %w (attempt %d: %w)", channelID, ctx.Err(), attempt, err)
		case <-time.After(delay):
		}
	}

	return nil, fmt.Errorf("feed: fetch %s: gave up after %d attempts: %w", channelID, attempts, err)
}

func (c *Client) fetchOnce(ctx context.Context, feedURL string) (*Feed, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, err
	}

	body, err := c.get(req, maxFeedSize)
	if err != nil {
		return nil, err
	}

	return Parse(bytes.NewReader(body))
}

func (c *Client) get(req *http.Request, maxSize int64) ([]byte, error) {
	resp, err := cmp.Or(c.HTTPClient, defaultHTTPClient).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", req.URL, resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return nil, err
	}

	if int64(len(body)) > maxSize {
		return nil, fmt.Errorf("GET %s: response larger than %d bytes", req.URL, maxSize)
	}

	return body, nil
}

// ValidChannelID reports whether id has the form of a YouTube channel ID: "UC"
// followed by 22 characters of URL-safe base64. It doesn't check that the
// channel exists.
func ValidChannelID(id string) bool {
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
