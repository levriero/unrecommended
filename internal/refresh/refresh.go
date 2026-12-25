// Package refresh schedules channel updates and database cleanup.
package refresh

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/levriero/unrecommended/internal/details"
	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

const (
	refreshInterval = 30 * time.Minute
	cleanupInterval = 48 * time.Hour
)

// A Refresher fetches channel feeds and cleans up the store. Store, Feeds and
// YouTube must be set before Run is called.
type Refresher struct {
	Store   *store.Store
	Feeds   *feed.Client
	YouTube *youtube.Client

	// Logger records errors and refresh and cleanup summaries. It
	// defaults to [slog.Default].
	Logger *slog.Logger
}

// Run refreshes channels every 30 minutes and cleans up the store every
// 48 hours until ctx is done. Both tasks run at startup. They never overlap
// and run at most once each to catch up after a delay.
//
// Run records feed failures separately from errors fetching pictures or video
// lengths, which it only logs. Cancellation leaves the current fetch
// unrecorded.
func (r *Refresher) Run(ctx context.Context) {
	refreshes := time.NewTicker(refreshInterval)
	defer refreshes.Stop()

	cleanups := time.NewTicker(cleanupInterval)
	defer cleanups.Stop()

	r.refresh(ctx)
	r.cleanup(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-refreshes.C:
			r.refresh(ctx)
		case <-cleanups.C:
			r.cleanup(ctx)
		}
	}
}

func (r *Refresher) logger() *slog.Logger {
	return cmp.Or(r.Logger, slog.Default())
}

func (r *Refresher) refresh(ctx context.Context) {
	channels, err := r.Store.Channels(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.logger().Error("refresh: listing channels", "err", err)
		}

		return
	}

	failed := 0

	for _, c := range channels {
		f, err := r.Feeds.Fetch(ctx, c.ID)
		if ctx.Err() != nil {
			return
		}

		if err == nil {
			err = r.Store.RecordFetch(ctx, f)
		} else {
			failed++

			r.logger().Warn("refresh: fetch failed", "channel", c.ID, "name", c.Name, "err", err)
			err = r.Store.RecordFetchError(ctx, c.ID, err)
		}

		if ctx.Err() != nil {
			return
		}
		if err != nil {
			r.logger().Error("refresh: recording fetch", "channel", c.ID, "err", err)
		}
	}

	for _, c := range channels {
		err := details.Update(ctx, r.Store, r.YouTube, c)
		if ctx.Err() != nil {
			return
		}

		if err != nil && !errors.Is(err, store.ErrNotFound) {
			r.logger().Warn("refresh: updating details", "channel", c.ID, "name", c.Name, "err", err)
		}
	}

	r.logger().Info("refresh: done", "channels", len(channels), "failed", failed)
}

func (r *Refresher) cleanup(ctx context.Context) {
	n, err := r.Store.Cleanup(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.logger().Error("cleanup", "err", err)
		}

		return
	}

	r.logger().Info("cleanup: done", "deleted", n)
}
