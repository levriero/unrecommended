package channels

import (
	"context"
	"errors"
	"time"

	"github.com/levriero/unrecommended/internal/store"
)

const (
	refreshInterval = 30 * time.Minute
	cleanupInterval = 48 * time.Hour
)

// Run refreshes channels every 30 minutes and cleans up the store every
// 48 hours until ctx is done. Both tasks run at startup. They never overlap
// and run at most once each to catch up after a delay.
//
// Run records feed failures separately from errors fetching pictures or video
// lengths, which it only logs. Cancellation leaves the current fetch
// unrecorded.
func (m *Manager) Run(ctx context.Context) {
	refreshes := time.NewTicker(refreshInterval)
	defer refreshes.Stop()

	cleanups := time.NewTicker(cleanupInterval)
	defer cleanups.Stop()

	m.refresh(ctx)
	m.cleanup(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-refreshes.C:
			m.refresh(ctx)
		case <-cleanups.C:
			m.cleanup(ctx)
		}
	}
}

func (m *Manager) refresh(ctx context.Context) {
	channels, err := m.Store.Channels(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.logger().Error("refresh: listing channels", "err", err)
		}

		return
	}

	failed := 0

	for _, c := range channels {
		f, err := m.YouTube.Feed(ctx, c.ID)
		if ctx.Err() != nil {
			return
		}

		if err == nil {
			err = m.Store.RecordFetch(ctx, f)
		} else {
			failed++

			m.logger().Warn("refresh: fetch failed", "channel", c.ID, "name", c.Name, "err", err)
			err = m.Store.RecordFetchError(ctx, c.ID, err)
		}

		if ctx.Err() != nil {
			return
		}
		if err != nil {
			m.logger().Error("refresh: recording fetch", "channel", c.ID, "err", err)
		}
	}

	for _, c := range channels {
		err := m.updateDetails(ctx, c)
		if ctx.Err() != nil {
			return
		}

		if err != nil && !errors.Is(err, store.ErrNotFound) {
			m.logger().Warn("refresh: updating details", "channel", c.ID, "name", c.Name, "err", err)
		}
	}

	m.logger().Info("refresh: done", "channels", len(channels), "failed", failed)
}

func (m *Manager) cleanup(ctx context.Context) {
	n, err := m.Store.Cleanup(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.logger().Error("cleanup", "err", err)
		}

		return
	}

	m.logger().Info("cleanup: done", "deleted", n)
}
