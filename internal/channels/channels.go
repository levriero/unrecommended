// Package channels adds YouTube channels to the store and keeps them up to
// date.
package channels

import (
	"cmp"
	"context"
	"errors"
	"log/slog"

	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

const unseenOnAdd = 3

// ErrNotChannel identifies input that isn't a channel URL or @handle, or that
// YouTube can't resolve to a channel. Use [errors.Is] to check for it.
var ErrNotChannel = youtube.ErrNotChannel

// A FetchError reports a failed request to YouTube or an unusable response.
type FetchError struct {
	Err error
}

func (e *FetchError) Error() string { return e.Err.Error() }

func (e *FetchError) Unwrap() error { return e.Err }

// A Manager adds channels, fetches their feeds and cleans up the store. Store
// and YouTube must be set before its methods are called.
type Manager struct {
	Store   *store.Store
	YouTube *youtube.Client

	// Logger records errors and refresh and cleanup summaries. It
	// defaults to [slog.Default].
	Logger *slog.Logger

	// AllUnseen makes all of a newly added channel's videos unseen, instead
	// of only its 3 most recent.
	AllUnseen bool
}

// Add stores the channel at rawURL, which is a YouTube channel URL or @handle,
// with the videos in its feed. It only logs errors fetching the picture or
// video lengths, which [Manager.Run] tries again.
//
// Add wraps [ErrNotChannel], a [store.DuplicateChannelError] if the channel was
// already added, or a [FetchError] if YouTube fails or has no feed for it.
func (m *Manager) Add(ctx context.Context, rawURL string, tier store.Tier) (store.Channel, error) {
	id, err := m.YouTube.ChannelID(ctx, rawURL)
	if errors.Is(err, ErrNotChannel) {
		return store.Channel{}, err
	}

	if err != nil {
		return store.Channel{}, &FetchError{Err: err}
	}

	c, err := m.Store.Channel(ctx, id)
	if err == nil {
		return store.Channel{}, &store.DuplicateChannelError{Channel: c}
	}

	if !errors.Is(err, store.ErrNotFound) {
		return store.Channel{}, err
	}

	f, err := m.YouTube.Feed(ctx, id)
	if err != nil {
		return store.Channel{}, &FetchError{Err: err}
	}

	unseen := unseenOnAdd
	if m.AllUnseen {
		unseen = len(f.Videos)
	}

	c, err = m.Store.AddChannel(ctx, f, tier, unseen)
	if err != nil {
		return store.Channel{}, err
	}

	if err := m.updateDetails(ctx, c); err != nil {
		m.logger().Warn("adding channel: updating details", "channel", c.ID, "name", c.Name, "err", err)
	}

	return c, nil
}

func (m *Manager) logger() *slog.Logger {
	return cmp.Or(m.Logger, slog.Default())
}
