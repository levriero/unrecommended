package feed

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
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DefaultChannelEndpoint is the address that YouTube's channel pages start
// with.
const DefaultChannelEndpoint = "https://www.youtube.com/channel/"

const maxPageSize = 8 << 20

// Details holds what a channel's page on YouTube shows and its feed leaves
// out.
type Details struct {
	ChannelID string

	// Picture is the address of the channel's picture, or empty if the page
	// has none.
	Picture string

	// Lengths maps the IDs of the channel's latest videos to how long they
	// are. It leaves out videos without a length, such as live streams.
	Lengths map[string]time.Duration
}

type initialData struct {
	Metadata struct {
		Channel struct {
			ID     string `json:"externalId"`
			Avatar struct {
				Thumbnails []struct {
					URL string `json:"url"`
				} `json:"thumbnails"`
			} `json:"avatar"`
		} `json:"channelMetadataRenderer"`
	} `json:"metadata"`
	Contents struct {
		Browse struct {
			Tabs []struct {
				Tab struct {
					Content struct {
						Grid struct {
							Items []gridItem `json:"contents"`
						} `json:"richGridRenderer"`
					} `json:"content"`
				} `json:"tabRenderer"`
			} `json:"tabs"`
		} `json:"twoColumnBrowseResultsRenderer"`
	} `json:"contents"`
}

type gridItem struct {
	Item struct {
		Content struct {
			Video struct {
				ID    string `json:"contentId"`
				Image struct {
					Thumbnail struct {
						Overlays []struct {
							Bottom struct {
								Badges []struct {
									Badge struct {
										Text string `json:"text"`
									} `json:"thumbnailBadgeViewModel"`
								} `json:"badges"`
							} `json:"thumbnailBottomOverlayViewModel"`
						} `json:"overlays"`
					} `json:"thumbnailViewModel"`
				} `json:"contentImage"`
			} `json:"lockupViewModel"`
		} `json:"content"`
	} `json:"richItemRenderer"`
}

func (g *gridItem) length() (time.Duration, bool) {
	for _, o := range g.Item.Content.Video.Image.Thumbnail.Overlays {
		for _, b := range o.Bottom.Badges {
			if d, ok := parseLength(b.Badge.Text); ok {
				return d, true
			}
		}
	}

	return 0, false
}

var pictureSize = regexp.MustCompile(`=s\d+-`)

// ParseDetails reads the page of a channel's videos from r. It returns an
// error if the page doesn't hold the data that YouTube's own script builds the
// page from, or if that data names no channel.
func ParseDetails(r io.Reader) (*Details, error) {
	page, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("feed: parse details: %w", err)
	}

	_, script, ok := bytes.Cut(page, []byte("var ytInitialData = "))
	if !ok {
		return nil, errors.New("feed: parse details: page has no ytInitialData")
	}

	var data initialData
	if err := json.NewDecoder(bytes.NewReader(script)).Decode(&data); err != nil {
		return nil, fmt.Errorf("feed: parse details: %w", err)
	}

	d := &Details{ChannelID: data.Metadata.Channel.ID, Lengths: make(map[string]time.Duration)}
	if d.ChannelID == "" {
		return nil, errors.New("feed: parse details: no channel ID")
	}

	if t := data.Metadata.Channel.Avatar.Thumbnails; len(t) > 0 {
		// YouTube's image server scales a picture to the size in its address.
		d.Picture = pictureSize.ReplaceAllString(t[0].URL, "=s176-")
	}

	for _, t := range data.Contents.Browse.Tabs {
		for _, item := range t.Tab.Content.Grid.Items {
			if length, ok := item.length(); ok {
				d.Lengths[item.Item.Content.Video.ID] = length
			}
		}
	}

	return d, nil
}

func parseLength(s string) (time.Duration, bool) {
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}

	var seconds int

	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return 0, false
		}

		seconds = seconds*60 + n
	}

	return time.Duration(seconds) * time.Second, true
}

// FetchDetails downloads and parses the page that lists the latest videos of
// the channel with the given ID. It returns an error without sending a request
// if the ID isn't valid, and an error if the page is for another channel.
// FetchDetails doesn't retry.
//
// YouTube doesn't document the format of the page, so FetchDetails could stop
// working while Fetch still works.
func (c *Client) FetchDetails(ctx context.Context, channelID string) (*Details, error) {
	if !ValidChannelID(channelID) {
		return nil, fmt.Errorf("feed: invalid channel ID %q", channelID)
	}

	pageURL, err := url.JoinPath(cmp.Or(c.ChannelEndpoint, DefaultChannelEndpoint), channelID, "videos")
	if err != nil {
		return nil, fmt.Errorf("feed: channel endpoint: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return nil, fmt.Errorf("feed: fetch details of %s: %w", channelID, err)
	}
	// In some countries YouTube sends a visitor without this cookie to a page
	// that asks for consent.
	req.Header.Set("Cookie", "SOCS=CAI")
	// Without a language YouTube picks one, and some write 6:24 as 6.24.
	req.Header.Set("Accept-Language", "en")

	body, err := c.get(req, maxPageSize)
	if err != nil {
		return nil, fmt.Errorf("feed: fetch details of %s: %w", channelID, err)
	}

	d, err := ParseDetails(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("feed: fetch details of %s: %w", channelID, err)
	}

	if d.ChannelID != channelID {
		return nil, fmt.Errorf("feed: fetch details of %s: page is for channel %s", channelID, d.ChannelID)
	}

	return d, nil
}
