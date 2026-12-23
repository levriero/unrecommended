// Package store keeps the app's channels and videos in a SQLite database.
//
// Methods that depend on the time, such as Following and Cleanup, read the
// current time themselves. The store keeps times to the millisecond and
// returns them in UTC. A method that returns an error has changed nothing in
// the database.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver with database/sql

	"github.com/levriero/unrecommended/internal/feed"
)

const (
	// FollowWindow is how long a followed channel's videos stay on the home
	// page after they are published.
	FollowWindow = 15 * 24 * time.Hour

	seenRetention = 48 * time.Hour
	lengthRetry   = 24 * time.Hour
	lengthDelay   = time.Hour

	seenByUser = "user"
	seenByApp  = "app"
)

// ErrNotFound is the error that Store methods wrap when the channel or video
// they are given doesn't exist.
var ErrNotFound = errors.New("not found")

// ErrNotAllowed is the error that Store methods wrap when a video's seen state
// or its channel's tier doesn't allow the change they were asked to make.
var ErrNotAllowed = errors.New("not allowed")

// A Tier decides how long a channel's videos stay on the home page.
type Tier string

const (
	// Subscribed channels' videos stay on the home page until they are seen.
	Subscribed Tier = "subscribed"
	// Followed channels' videos stay on the home page until they are seen or
	// until FollowWindow has passed since they were published, whichever
	// comes first.
	Followed Tier = "followed"
)

// Valid reports whether t is Subscribed or Followed.
func (t Tier) Valid() bool { return t == Subscribed || t == Followed }

// A Channel is a YouTube channel the app reads videos from.
type Channel struct {
	ID   string
	Name string
	Tier Tier

	// Picture is the address of the channel's picture, or empty if
	// RecordDetails hasn't recorded one.
	Picture string

	// LastSuccess is when the channel's feed was last fetched successfully,
	// counting the fetch that added the channel.
	LastSuccess time.Time

	// LastError is the error from the latest fetch, or empty if that fetch
	// succeeded.
	LastError string

	// FailingSince is the time of the earliest failed fetch after
	// LastSuccess, or the zero time if the latest fetch succeeded.
	FailingSince time.Time
}

// A Video is a video from a channel's feed.
type Video struct {
	ID             string
	Title          string
	ChannelID      string
	ChannelName    string
	Published      time.Time
	ChannelPicture string

	// Length is how long the video is, or 0 if RecordDetails hasn't recorded
	// it.
	Length time.Duration

	// SeenAt is when the video was marked seen, or the zero time if it is
	// unseen.
	SeenAt time.Time

	// SeenByStore reports whether the store marked the video seen itself, as
	// AddChannel, SetTier and RecordFetch do, instead of MarkSeen or Dismiss.
	// Such a video can't be dismissed or marked unseen.
	SeenByStore bool
}

// A DuplicateChannelError reports an attempt to add a channel that the store
// already has. Its Channel field holds the stored channel.
type DuplicateChannelError struct {
	Channel Channel
}

func (e *DuplicateChannelError) Error() string {
	return fmt.Sprintf("channel already added as %q", e.Channel.Name)
}

// A Store holds the channels and videos. It is safe for concurrent use by
// multiple goroutines. Use Open to create one.
type Store struct {
	db *sql.DB
}

// Open opens the SQLite database at path, creating the file but not its
// directory, and brings its schema up to date. While the database is open,
// SQLite keeps its write-ahead log in two more files next to it, with "-wal"
// and "-shm" added to the name.
//
// Open returns an error if path is empty or contains a '?', or if the schema
// is newer than this package knows.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("store: open: empty path")
	}

	if strings.Contains(path, "?") {
		return nil, fmt.Errorf("store: open %s: path contains '?'", path)
	}
	// _txlock=immediate makes a transaction take the write lock when it
	// begins, so it waits for the busy timeout. A deferred transaction that
	// reads and then writes can fail at once with SQLITE_BUSY.
	dsn := path + "?_busy_timeout=5000&_foreign_keys=1&_journal_mode=WAL&_txlock=immediate"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}

	if err := migrate(ctx, db); err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, errors.Join(err, db.Close()))
	}

	return &Store{db: db}, nil
}

// Close releases the database. The store's other methods fail after Close
// returns.
func (s *Store) Close() error {
	return s.db.Close()
}

// AddChannel saves the channel that f was fetched from, with the given tier,
// and treats f as the channel's latest successful fetch. It stores as unseen
// the given number of f's videos, taking the most recently published first,
// and stores the rest as seen, so that a new channel's older videos stay off
// the home page. For a followed channel, it stores as unseen only those
// published within FollowWindow. If unseen is 0 or less, it stores them all
// as seen.
//
// AddChannel returns an error if tier isn't Subscribed or Followed, and an
// error wrapping a *DuplicateChannelError if the store already has the
// channel.
func (s *Store) AddChannel(ctx context.Context, f *feed.Feed, tier Tier, unseen int) (Channel, error) {
	if !tier.Valid() {
		return Channel{}, fmt.Errorf("store: add channel %s: invalid tier %q", f.ChannelID, tier)
	}

	now := time.Now()

	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		existing, err := channel(ctx, tx, f.ChannelID)
		if err == nil {
			return &DuplicateChannelError{Channel: existing}
		}

		if !errors.Is(err, ErrNotFound) {
			return err
		}

		_, err = tx.ExecContext(ctx,
			"INSERT INTO channel (id, name, tier, last_success_at) VALUES (?, ?, ?, ?)",
			f.ChannelID, f.ChannelName, tier, now.UnixMilli())
		if err != nil {
			return err
		}

		videos := slices.SortedStableFunc(slices.Values(f.Videos), func(a, b feed.Video) int {
			return b.Published.Compare(a.Published)
		})
		unseen = min(max(unseen, 0), len(videos))

		if tier == Followed {
			cutoff := now.Add(-FollowWindow)

			if i := slices.IndexFunc(videos[:unseen], func(v feed.Video) bool { return v.Published.Before(cutoff) }); i >= 0 {
				unseen = i
			}
		}

		if err := putVideos(ctx, tx, f.ChannelID, videos[:unseen], sql.Null[int64]{}); err != nil {
			return err
		}

		return putVideos(ctx, tx, f.ChannelID, videos[unseen:], sql.Null[int64]{V: now.UnixMilli(), Valid: true})
	})
	if err != nil {
		return Channel{}, fmt.Errorf("store: add channel %s: %w", f.ChannelID, err)
	}

	return Channel{ID: f.ChannelID, Name: f.ChannelName, Tier: tier, LastSuccess: fromMillis(now.UnixMilli())}, nil
}

// Channel returns the channel with the given ID.
func (s *Store) Channel(ctx context.Context, id string) (Channel, error) {
	c, err := channel(ctx, s.db, id)
	if err != nil {
		return Channel{}, fmt.Errorf("store: channel %s: %w", id, err)
	}

	return c, nil
}

// Channels returns all channels, sorted by name without regard to case.
func (s *Store) Channels(ctx context.Context) ([]Channel, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+channelColumns+" FROM channel ORDER BY name COLLATE NOCASE, id")
	if err != nil {
		return nil, fmt.Errorf("store: channels: %w", err)
	}
	defer rows.Close()

	var channels []Channel

	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, fmt.Errorf("store: channels: %w", err)
		}

		channels = append(channels, c)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: channels: %w", err)
	}

	return channels, nil
}

// SetTier moves the channel with the given ID to tier. When it moves a
// followed channel to Subscribed, it marks the channel's unseen videos that
// are older than FollowWindow as seen, so that videos that had dropped off the
// home page don't reappear. Those videos aren't listed by RecentlySeen. If the
// channel already has the tier, SetTier changes nothing.
//
// SetTier returns an error if tier isn't Subscribed or Followed, and an error
// wrapping ErrNotFound if the store doesn't have the channel.
func (s *Store) SetTier(ctx context.Context, id string, tier Tier) error {
	if !tier.Valid() {
		return fmt.Errorf("store: set tier of %s: invalid tier %q", id, tier)
	}

	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		var old Tier

		err := tx.QueryRowContext(ctx, "SELECT tier FROM channel WHERE id = ?", id).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}

		if err != nil || old == tier {
			return err
		}

		if _, err := tx.ExecContext(ctx, "UPDATE channel SET tier = ? WHERE id = ?", tier, id); err != nil {
			return err
		}

		if tier != Subscribed {
			return nil
		}

		now := time.Now()
		_, err = tx.ExecContext(ctx, `
			UPDATE video SET seen_at = ?, seen_by = ?
			WHERE channel_id = ? AND seen_at IS NULL AND published_at < ?`,
			now.UnixMilli(), seenByApp, id, now.Add(-FollowWindow).UnixMilli())

		return err
	})
	if err != nil {
		return fmt.Errorf("store: set tier of %s: %w", id, err)
	}

	return nil
}

// RemoveChannel deletes the channel with the given ID and its videos.
func (s *Store) RemoveChannel(ctx context.Context, id string) error {
	if err := execOne(ctx, s.db, "DELETE FROM channel WHERE id = ?", id); err != nil {
		return fmt.Errorf("store: remove channel %s: %w", id, err)
	}

	return nil
}

// RecordFetch saves a successful fetch of a channel's feed as the channel's
// latest, and clears the channel's error. It adds the videos in f that the
// store doesn't have, and updates the titles of the others without changing
// whether they are seen. It doesn't change the channel's name.
//
// RecordFetch adds a video as unseen, or as seen if it was published before
// every video in the previous successful fetch, as happens when the channel
// deletes or hides a later one.
//
// RecordFetch returns an error wrapping ErrNotFound if the store doesn't have
// the channel, for example because it was removed during the fetch.
func (s *Store) RecordFetch(ctx context.Context, f *feed.Feed) error {
	now := time.Now()

	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		err := execOne(ctx, tx,
			"UPDATE channel SET last_success_at = ?, last_error = NULL, failing_since = NULL WHERE id = ?",
			now.UnixMilli(), f.ChannelID)
		if err != nil {
			return err
		}

		var oldest sql.Null[int64]

		err = tx.QueryRowContext(ctx,
			"SELECT min(published_at) FROM video WHERE channel_id = ? AND in_feed = 1", f.ChannelID).Scan(&oldest)
		if err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, "UPDATE video SET in_feed = 0 WHERE channel_id = ?", f.ChannelID); err != nil {
			return err
		}

		var newer, older []feed.Video

		for _, v := range f.Videos {
			if oldest.Valid && v.Published.UnixMilli() < oldest.V {
				older = append(older, v)
			} else {
				newer = append(newer, v)
			}
		}

		if err := putVideos(ctx, tx, f.ChannelID, newer, sql.Null[int64]{}); err != nil {
			return err
		}

		return putVideos(ctx, tx, f.ChannelID, older, sql.Null[int64]{V: now.UnixMilli(), Valid: true})
	})
	if err != nil {
		return fmt.Errorf("store: record fetch of %s: %w", f.ChannelID, err)
	}

	return nil
}

// RecordFetchError saves fetchErr, which must not be nil, as the error of the
// latest fetch of the channel with the given ID. The channel keeps its videos.
// If the previous fetch succeeded, the current time becomes the channel's
// FailingSince.
func (s *Store) RecordFetchError(ctx context.Context, id string, fetchErr error) error {
	err := execOne(ctx, s.db,
		"UPDATE channel SET last_error = ?, failing_since = coalesce(failing_since, ?) WHERE id = ?",
		fetchErr.Error(), time.Now().UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("store: record fetch error for %s: %w", id, err)
	}

	return nil
}

// NeedsDetails reports whether the channel with the given ID has no picture,
// or has a video in its latest successful fetch with no length. It leaves out
// videos that RecordDetails got no length for in the last 24 hours, because
// some, such as Shorts and live streams, may never get one. Videos that were
// published less than an hour before RecordDetails still count.
func (s *Store) NeedsDetails(ctx context.Context, id string) (bool, error) {
	var needs bool

	err := s.db.QueryRowContext(ctx, `
		SELECT c.picture = '' OR EXISTS (
			SELECT 1 FROM video WHERE channel_id = c.id AND in_feed = 1 AND length_seconds IS NULL
				AND (no_length_at IS NULL OR no_length_at <= ?)
		)
		FROM channel c WHERE c.id = ?`, time.Now().Add(-lengthRetry).UnixMilli(), id).Scan(&needs)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}

	if err != nil {
		return false, fmt.Errorf("store: needs details of %s: %w", id, err)
	}

	return needs, nil
}

// RecordDetails saves the channel's picture and the lengths of those of its
// videos that the store has. It keeps the picture the store has if d has none.
//
// RecordDetails returns an error wrapping ErrNotFound if the store doesn't have
// the channel.
func (s *Store) RecordDetails(ctx context.Context, d *feed.Details) error {
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		err := execOne(ctx, tx,
			"UPDATE channel SET picture = coalesce(nullif(?, ''), picture) WHERE id = ?",
			d.Picture, d.ChannelID)
		if err != nil {
			return err
		}

		stmt, err := tx.PrepareContext(ctx, "UPDATE video SET length_seconds = ? WHERE id = ? AND channel_id = ?")
		if err != nil {
			return err
		}
		defer stmt.Close()

		for id, length := range d.Lengths {
			if _, err := stmt.ExecContext(ctx, int64(length/time.Second), id, d.ChannelID); err != nil {
				return fmt.Errorf("video %s: %w", id, err)
			}
		}

		now := time.Now()
		_, err = tx.ExecContext(ctx, `
			UPDATE video SET no_length_at = ?
			WHERE channel_id = ? AND in_feed = 1 AND length_seconds IS NULL AND published_at <= ?`,
			now.UnixMilli(), d.ChannelID, now.Add(-lengthDelay).UnixMilli())

		return err
	})
	if err != nil {
		return fmt.Errorf("store: record details of %s: %w", d.ChannelID, err)
	}

	return nil
}

// Video returns the video with the given ID, seen or not.
func (s *Store) Video(ctx context.Context, id string) (Video, error) {
	videos, err := s.videos(ctx, "WHERE v.id = ?", id)
	if err == nil && len(videos) == 0 {
		err = ErrNotFound
	}

	if err != nil {
		return Video{}, fmt.Errorf("store: video %s: %w", id, err)
	}

	return videos[0], nil
}

// Subscriptions returns the unseen videos from subscribed channels, newest
// first.
func (s *Store) Subscriptions(ctx context.Context) ([]Video, error) {
	videos, err := s.videos(ctx, `
		WHERE c.tier = ? AND v.seen_at IS NULL
		ORDER BY v.published_at DESC, v.id`,
		Subscribed)
	if err != nil {
		return nil, fmt.Errorf("store: subscriptions: %w", err)
	}

	return videos, nil
}

// Following returns the unseen videos from followed channels that were
// published within FollowWindow, newest first.
func (s *Store) Following(ctx context.Context) ([]Video, error) {
	videos, err := s.videos(ctx, `
		WHERE c.tier = ? AND v.seen_at IS NULL AND v.published_at >= ?
		ORDER BY v.published_at DESC, v.id`,
		Followed, time.Now().Add(-FollowWindow).UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("store: following: %w", err)
	}

	return videos, nil
}

// ChannelVideos returns the stored videos of the channel with the given ID,
// seen or not, newest first. They are the videos the channel's latest
// successful fetch listed and any older ones that Cleanup hasn't deleted. If
// the store has no such channel, ChannelVideos returns no videos and no error.
func (s *Store) ChannelVideos(ctx context.Context, id string) ([]Video, error) {
	videos, err := s.videos(ctx, "WHERE v.channel_id = ? ORDER BY v.published_at DESC, v.id", id)
	if err != nil {
		return nil, fmt.Errorf("store: channel %s videos: %w", id, err)
	}

	return videos, nil
}

// RecentlySeen returns the videos marked seen by MarkSeen or Dismiss, most
// recently seen first. It omits videos that the store marked seen itself.
func (s *Store) RecentlySeen(ctx context.Context) ([]Video, error) {
	videos, err := s.videos(ctx, "WHERE v.seen_by = ? ORDER BY v.seen_at DESC, v.id", seenByUser)
	if err != nil {
		return nil, fmt.Errorf("store: recently seen: %w", err)
	}

	return videos, nil
}

// MarkSeen sets the seen time of the video with the given ID to now, even if
// it was already seen. The video leaves the home page and appears in
// RecentlySeen. If the store marked the video seen itself, MarkSeen changes
// nothing and returns nil, so the video stays out of RecentlySeen and can't be
// marked unseen.
func (s *Store) MarkSeen(ctx context.Context, id string) error {
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		_, seenBy, err := videoState(ctx, tx, id)
		if err != nil || seenBy.V == seenByApp {
			return err
		}

		_, err = tx.ExecContext(ctx, "UPDATE video SET seen_at = ?, seen_by = ? WHERE id = ?", time.Now().UnixMilli(), seenByUser, id)

		return err
	})
	if err != nil {
		return fmt.Errorf("store: mark %s seen: %w", id, err)
	}

	return nil
}

// Dismiss marks the unseen video with the given ID seen, as MarkSeen does, if
// its channel is subscribed. If the video was already marked seen by MarkSeen
// or Dismiss, Dismiss changes nothing and returns nil.
//
// Dismiss returns an error wrapping ErrNotAllowed if the video's channel is
// followed or the store marked the video seen itself, and an error wrapping
// ErrNotFound if the store doesn't have the video.
func (s *Store) Dismiss(ctx context.Context, id string) error {
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		tier, seenBy, err := videoState(ctx, tx, id)
		switch {
		case err != nil:
			return err
		case tier != Subscribed || seenBy.V == seenByApp:
			return ErrNotAllowed
		case seenBy.Valid:
			return nil
		}

		_, err = tx.ExecContext(ctx, "UPDATE video SET seen_at = ?, seen_by = ? WHERE id = ?", time.Now().UnixMilli(), seenByUser, id)

		return err
	})
	if err != nil {
		return fmt.Errorf("store: dismiss %s: %w", id, err)
	}

	return nil
}

// MarkUnseen clears the seen time of the video with the given ID if it was
// marked seen by MarkSeen or Dismiss. The video returns to the home page if
// its channel's tier would still show it. If the video is already unseen,
// MarkUnseen changes nothing and returns nil.
//
// MarkUnseen returns an error wrapping ErrNotAllowed if the store marked the
// video seen itself, and an error wrapping ErrNotFound if the store doesn't
// have the video.
func (s *Store) MarkUnseen(ctx context.Context, id string) error {
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		_, seenBy, err := videoState(ctx, tx, id)
		switch {
		case err != nil:
			return err
		case seenBy.V == seenByApp:
			return ErrNotAllowed
		case !seenBy.Valid:
			return nil
		}

		_, err = tx.ExecContext(ctx, "UPDATE video SET seen_at = NULL, seen_by = NULL WHERE id = ?", id)

		return err
	})
	if err != nil {
		return fmt.Errorf("store: mark %s unseen: %w", id, err)
	}

	return nil
}

func videoState(ctx context.Context, q querier, id string) (Tier, sql.Null[string], error) {
	var (
		tier   Tier
		seenBy sql.Null[string]
	)

	err := q.QueryRowContext(ctx,
		"SELECT c.tier, v.seen_by FROM video v JOIN channel c ON c.id = v.channel_id WHERE v.id = ?",
		id).Scan(&tier, &seenBy)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}

	return tier, seenBy, err
}

// Cleanup deletes each video that its channel's latest successful fetch
// didn't list, if the video was seen more than 48 hours ago or its channel is
// followed and it was published more than FollowWindow ago. Cleanup returns
// the number of videos it deleted.
func (s *Store) Cleanup(ctx context.Context) (int64, error) {
	now := time.Now()

	res, err := s.db.ExecContext(ctx, `
		DELETE FROM video
		WHERE in_feed = 0 AND (
			seen_at < ?
			OR (published_at < ? AND channel_id IN (SELECT id FROM channel WHERE tier = ?))
		)`,
		now.Add(-seenRetention).UnixMilli(), now.Add(-FollowWindow).UnixMilli(), Followed)
	if err != nil {
		return 0, fmt.Errorf("store: cleanup: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: cleanup: %w", err)
	}

	return n, nil
}

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := fn(tx); err != nil {
		return err
	}

	return tx.Commit()
}

func execOne(ctx context.Context, q querier, query string, args ...any) error {
	res, err := q.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}

	n, err := res.RowsAffected()
	if err != nil {
		return err
	}

	if n == 0 {
		return ErrNotFound
	}

	return nil
}

const channelColumns = "id, name, tier, last_success_at, last_error, failing_since, picture"

func channel(ctx context.Context, q querier, id string) (Channel, error) {
	c, err := scanChannel(q.QueryRowContext(ctx, "SELECT "+channelColumns+" FROM channel WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Channel{}, ErrNotFound
	}

	return c, err
}

func scanChannel(row interface{ Scan(dest ...any) error }) (Channel, error) {
	var (
		c            Channel
		lastSuccess  int64
		lastError    sql.Null[string]
		failingSince sql.Null[int64]
	)
	if err := row.Scan(&c.ID, &c.Name, &c.Tier, &lastSuccess, &lastError, &failingSince, &c.Picture); err != nil {
		return Channel{}, err
	}

	c.LastSuccess = fromMillis(lastSuccess)

	c.LastError = lastError.V
	if failingSince.Valid {
		c.FailingSince = fromMillis(failingSince.V)
	}

	return c, nil
}

func putVideos(ctx context.Context, tx *sql.Tx, channelID string, videos []feed.Video, seenAt sql.Null[int64]) error {
	seenBy := sql.Null[string]{V: seenByApp, Valid: seenAt.Valid}

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO video (id, channel_id, title, published_at, in_feed, seen_at, seen_by)
		VALUES (?, ?, ?, ?, 1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET title = excluded.title, in_feed = 1`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, v := range videos {
		if _, err := stmt.ExecContext(ctx, v.ID, channelID, v.Title, v.Published.UnixMilli(), seenAt, seenBy); err != nil {
			return fmt.Errorf("video %s: %w", v.ID, err)
		}
	}

	return nil
}

func (s *Store) videos(ctx context.Context, clause string, args ...any) ([]Video, error) {
	//nolint:gosec // every caller passes literal SQL and puts values in args
	rows, err := s.db.QueryContext(ctx, `
		SELECT v.id, v.title, v.channel_id, c.name, c.picture, v.published_at, v.length_seconds, v.seen_at, v.seen_by IS ?
		FROM video v JOIN channel c ON c.id = v.channel_id
		`+clause, append([]any{seenByApp}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var videos []Video

	for rows.Next() {
		var (
			v         Video
			published int64
			length    sql.Null[int64]
			seenAt    sql.Null[int64]
		)
		if err := rows.Scan(&v.ID, &v.Title, &v.ChannelID, &v.ChannelName, &v.ChannelPicture, &published, &length, &seenAt, &v.SeenByStore); err != nil {
			return nil, err
		}

		v.Published = fromMillis(published)
		v.Length = time.Duration(length.V) * time.Second

		if seenAt.Valid {
			v.SeenAt = fromMillis(seenAt.V)
		}

		videos = append(videos, v)
	}

	return videos, rows.Err()
}

func fromMillis(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}
