// Package store keeps channels, videos and sign-in details in SQLite. It returns
// times in UTC with millisecond precision. Failed operations leave the database
// unchanged.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver with database/sql

	"github.com/levriero/unrecommended/internal/youtube"
)

const (
	retention = 48 * time.Hour

	seenByUser = "user"
	seenByApp  = "app"
)

// ErrNotFound indicates a missing record. Check it with [errors.Is].
var ErrNotFound = errors.New("not found")

// A Tier decides which list shows a channel's unseen videos.
type Tier string

// The tiers a channel can have.
const (
	Subscribed Tier = "subscribed"
	Followed   Tier = "followed"
)

// Valid reports whether t is Subscribed or Followed.
func (t Tier) Valid() bool { return t == Subscribed || t == Followed }

// A Channel is a YouTube channel the app reads videos from.
type Channel struct {
	ID   string
	Name string
	Tier Tier

	// Picture is the channel image URL, or empty if unknown.
	Picture string

	// Unseen is how many of the channel's videos are unseen.
	Unseen int

	// LastSuccess includes the initial fetch when adding a channel.
	LastSuccess time.Time

	// LastError is the error from the latest fetch, or empty if that fetch
	// succeeded.
	LastError string

	// FailingSince marks the first consecutive failure, or is zero after
	// a successful fetch.
	FailingSince time.Time
}

// A Video is a video from a channel's feed.
type Video struct {
	ID             string
	Title          string
	ChannelID      string
	ChannelName    string
	ChannelPicture string
	Published      time.Time

	// Length is zero if unknown.
	Length time.Duration

	// SeenAt is when the video was marked seen, or the zero time if it is
	// unseen.
	SeenAt time.Time
}

// Seen reports whether the video was marked seen.
func (v Video) Seen() bool { return !v.SeenAt.IsZero() }

// A Page is one page of a list of videos.
type Page struct {
	Videos []Video

	// Next starts the following page after the last video on this page,
	// even if the list changes. It is empty on the last page.
	Next string

	HasPrevious bool
	// Previous is empty if the previous page is the first.
	Previous string
}

// UnseenCounts holds how many unseen videos the channels in each tier have.
type UnseenCounts struct {
	Subscribed, Followed int
}

// A DuplicateChannelError reports an attempt to add a channel that the store
// already has. Its Channel field holds the stored channel.
type DuplicateChannelError struct {
	Channel Channel
}

func (e *DuplicateChannelError) Error() string {
	return fmt.Sprintf("channel already added as %q", e.Channel.Name)
}

// A Store is safe for concurrent use. Create one with [Open].
type Store struct {
	db *sql.DB
}

// Open creates or upgrades the database at path. The parent directory must
// exist and be writable for SQLite’s -wal and -shm files.
//
// Open rejects empty paths, paths containing “?” and databases with a newer
// schema than it supports.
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

// AddChannel records f as the first successful fetch. The unseen argument
// sets how many of the newest videos to leave unseen. The rest are marked
// seen, as are all videos if unseen <= 0. Re-adding a removed channel
// discards its previous data.
//
// AddChannel rejects invalid tiers and wraps a [DuplicateChannelError] for an
// existing channel.
func (s *Store) AddChannel(ctx context.Context, f *youtube.Feed, tier Tier, unseen int) (Channel, error) {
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

		if _, err := tx.ExecContext(ctx, "DELETE FROM channel WHERE id = ?", f.ChannelID); err != nil {
			return err
		}

		_, err = tx.ExecContext(ctx,
			"INSERT INTO channel (id, name, tier, last_success_at) VALUES (?, ?, ?, ?)",
			f.ChannelID, f.ChannelName, tier, now.UnixMilli())
		if err != nil {
			return err
		}

		videos := slices.SortedStableFunc(slices.Values(f.Videos), func(a, b youtube.Video) int {
			return b.Published.Compare(a.Published)
		})
		unseen = min(max(unseen, 0), len(videos))

		if err := putVideos(ctx, tx, f.ChannelID, videos[:unseen], sql.Null[int64]{}); err != nil {
			return err
		}

		return putVideos(ctx, tx, f.ChannelID, videos[unseen:], sql.Null[int64]{V: now.UnixMilli(), Valid: true})
	})
	if err != nil {
		return Channel{}, fmt.Errorf("store: add channel %s: %w", f.ChannelID, err)
	}

	return Channel{ID: f.ChannelID, Name: f.ChannelName, Tier: tier, Unseen: unseen, LastSuccess: fromMillis(now.UnixMilli())}, nil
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
		"SELECT "+channelColumns+" FROM channel WHERE removed_at IS NULL ORDER BY name COLLATE NOCASE, id")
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

// SetTier rejects invalid tiers and wraps [ErrNotFound] for a missing or
// removed channel.
func (s *Store) SetTier(ctx context.Context, id string, tier Tier) error {
	if !tier.Valid() {
		return fmt.Errorf("store: set tier of %s: invalid tier %q", id, tier)
	}

	if err := execOne(ctx, s.db, "UPDATE channel SET tier = ? WHERE id = ? AND removed_at IS NULL", tier, id); err != nil {
		return fmt.Errorf("store: set tier of %s: %w", id, err)
	}

	return nil
}

// RemoveChannel hides a channel and its videos from lists and counts.
// [Store.RemovedChannel] and [Store.RestoreChannel] remain available until
// [Store.Cleanup] deletes the channel. Removing it again doesn't postpone that.
func (s *Store) RemoveChannel(ctx context.Context, id string) error {
	err := execOne(ctx, s.db, "UPDATE channel SET removed_at = coalesce(removed_at, ?) WHERE id = ?", time.Now().UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("store: remove channel %s: %w", id, err)
	}

	return nil
}

// RemovedChannel returns the channel with the given ID if it was removed and
// RestoreChannel can bring it back.
func (s *Store) RemovedChannel(ctx context.Context, id string) (Channel, error) {
	c, err := scanChannel(s.db.QueryRowContext(ctx,
		"SELECT "+channelColumns+" FROM channel WHERE id = ? AND removed_at IS NOT NULL", id))
	if err != nil {
		return Channel{}, fmt.Errorf("store: removed channel %s: %w", id, err)
	}

	return c, nil
}

// RestoreChannel brings back the channel with the given ID and its videos. It
// does nothing if the channel isn't removed.
func (s *Store) RestoreChannel(ctx context.Context, id string) error {
	if err := execOne(ctx, s.db, "UPDATE channel SET removed_at = NULL WHERE id = ?", id); err != nil {
		return fmt.Errorf("store: restore channel %s: %w", id, err)
	}

	return nil
}

// RecordFetch clears the last fetch error and updates video titles without
// changing the channel name or existing seen times. It wraps [ErrNotFound]
// if the channel is missing.
//
// New videos are unseen unless they predate every video in the previous
// successful feed. This keeps older uploads out of the unseen list when a
// newer video disappears.
func (s *Store) RecordFetch(ctx context.Context, f *youtube.Feed) error {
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

		var newer, older []youtube.Video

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

// RecordFetchError records a non-nil fetchErr without changing videos. The
// first failure after a successful fetch sets FailingSince.
func (s *Store) RecordFetchError(ctx context.Context, id string, fetchErr error) error {
	err := execOne(ctx, s.db,
		"UPDATE channel SET last_error = ?, failing_since = coalesce(failing_since, ?) WHERE id = ?",
		fetchErr.Error(), time.Now().UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("store: record fetch error for %s: %w", id, err)
	}

	return nil
}

// SetPicture stores the address of the picture of the channel with the given
// ID.
func (s *Store) SetPicture(ctx context.Context, id, picture string) error {
	if err := execOne(ctx, s.db, "UPDATE channel SET picture = ? WHERE id = ?", picture, id); err != nil {
		return fmt.Errorf("store: set picture of %s: %w", id, err)
	}

	return nil
}

// VideosWithoutLength lists videos from the latest successful feed with
// unknown lengths, newest first.
func (s *Store) VideosWithoutLength(ctx context.Context, channelID string) ([]Video, error) {
	videos, err := s.videos(ctx, `
		WHERE v.channel_id = ? AND v.in_feed = 1 AND v.length_seconds = 0
		ORDER BY v.published_at DESC, v.id`,
		channelID)
	if err != nil {
		return nil, fmt.Errorf("store: videos of %s without length: %w", channelID, err)
	}

	return videos, nil
}

// SetLength stores the length of the video with the given ID, to the second.
func (s *Store) SetLength(ctx context.Context, id string, length time.Duration) error {
	if err := execOne(ctx, s.db, "UPDATE video SET length_seconds = ? WHERE id = ?", int64(length/time.Second), id); err != nil {
		return fmt.Errorf("store: set length of %s: %w", id, err)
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

// UnseenCounts returns how many videos Unseen lists for each tier.
func (s *Store) UnseenCounts(ctx context.Context) (UnseenCounts, error) {
	var n UnseenCounts

	err := s.db.QueryRowContext(ctx, `
		SELECT count(*) FILTER (WHERE c.tier = ?), count(*) FILTER (WHERE c.tier = ?)
		FROM video v JOIN channel c ON c.id = v.channel_id
		WHERE v.seen_at IS NULL AND c.removed_at IS NULL`,
		Subscribed, Followed).Scan(&n.Subscribed, &n.Followed)
	if err != nil {
		return UnseenCounts{}, fmt.Errorf("store: unseen counts: %w", err)
	}

	return n, nil
}

// Unseen lists unseen videos in tier, newest first, up to size per page. Pass
// an empty after for the first page and [Page.Next] or [Page.Previous] for others.
func (s *Store) Unseen(ctx context.Context, tier Tier, after string, size int) (Page, error) {
	p, err := s.page(ctx, newestFirst, after, size, "c.tier = ? AND v.seen_at IS NULL", tier)
	if err != nil {
		return Page{}, fmt.Errorf("store: unseen %s videos: %w", tier, err)
	}

	return p, nil
}

// ChannelVideos lists all stored videos for a channel, newest first,
// including older videos still awaiting cleanup. A missing channel yields an
// empty page. Pagination follows [Store.Unseen].
func (s *Store) ChannelVideos(ctx context.Context, id, after string, size int) (Page, error) {
	p, err := s.page(ctx, newestFirst, after, size, "v.channel_id = ?", id)
	if err != nil {
		return Page{}, fmt.Errorf("store: channel %s videos: %w", id, err)
	}

	return p, nil
}

// History lists videos marked by [Store.MarkSeen], most recently seen first.
// It excludes videos marked automatically by the store. Pagination follows
// [Store.Unseen].
func (s *Store) History(ctx context.Context, after string, size int) (Page, error) {
	p, err := s.page(ctx, lastSeenFirst, after, size, "v.seen_by = ?", seenByUser)
	if err != nil {
		return Page{}, fmt.Errorf("store: history: %w", err)
	}

	return p, nil
}

// MarkSeen moves the video to the top of History, even if already seen.
func (s *Store) MarkSeen(ctx context.Context, id string) error {
	err := execOne(ctx, s.db, "UPDATE video SET seen_at = ?, seen_by = ? WHERE id = ?",
		time.Now().UnixMilli(), seenByUser, id)
	if err != nil {
		return fmt.Errorf("store: mark %s seen: %w", id, err)
	}

	return nil
}

// MarkUnseen removes the video from History and returns it to Unseen.
func (s *Store) MarkUnseen(ctx context.Context, id string) error {
	if err := execOne(ctx, s.db, "UPDATE video SET seen_at = NULL, seen_by = NULL WHERE id = ?", id); err != nil {
		return fmt.Errorf("store: mark %s unseen: %w", id, err)
	}

	return nil
}

// Cleanup deletes and counts videos absent from the latest successful feed
// that the store automatically marked seen more than 48 hours ago.
// It also deletes expired sessions and channels removed more than 48 hours
// ago, including their videos, without counting them.
func (s *Store) Cleanup(ctx context.Context) (int64, error) {
	cutoff := time.Now().Add(-retention).UnixMilli()

	var n int64

	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM channel WHERE removed_at < ?", cutoff); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, "DELETE FROM session WHERE expires_at <= ?", time.Now().UnixMilli()); err != nil {
			return err
		}

		res, err := tx.ExecContext(ctx, "DELETE FROM video WHERE in_feed = 0 AND seen_by = ? AND seen_at < ?", seenByApp, cutoff)
		if err != nil {
			return err
		}

		n, err = res.RowsAffected()

		return err
	})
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

const channelColumns = "id, name, tier, last_success_at, last_error, failing_since, picture, " +
	"(SELECT count(*) FROM video WHERE channel_id = channel.id AND seen_at IS NULL)"

func channel(ctx context.Context, q querier, id string) (Channel, error) {
	return scanChannel(q.QueryRowContext(ctx, "SELECT "+channelColumns+" FROM channel WHERE id = ? AND removed_at IS NULL", id))
}

func scanChannel(row interface{ Scan(dest ...any) error }) (Channel, error) {
	var (
		c            Channel
		lastSuccess  int64
		lastError    sql.Null[string]
		failingSince sql.Null[int64]
	)

	err := row.Scan(&c.ID, &c.Name, &c.Tier, &lastSuccess, &lastError, &failingSince, &c.Picture, &c.Unseen)
	if errors.Is(err, sql.ErrNoRows) {
		return Channel{}, ErrNotFound
	}

	if err != nil {
		return Channel{}, err
	}

	c.LastSuccess = fromMillis(lastSuccess)

	c.LastError = lastError.V
	if failingSince.Valid {
		c.FailingSince = fromMillis(failingSince.V)
	}

	return c, nil
}

func putVideos(ctx context.Context, tx *sql.Tx, channelID string, videos []youtube.Video, seenAt sql.Null[int64]) error {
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

type order struct {
	column string
	time   func(Video) time.Time
}

var (
	newestFirst   = order{"v.published_at", func(v Video) time.Time { return v.Published }}
	lastSeenFirst = order{"v.seen_at", func(v Video) time.Time { return v.SeenAt }}
)

func (s *Store) page(ctx context.Context, by order, after string, size int, where string, args ...any) (Page, error) {
	at, id, err := parsePosition(after)
	if err != nil {
		return Page{}, err
	}

	args = append(args, at, id, size+1)

	videos, err := s.videos(ctx,
		"WHERE "+where+" AND ("+by.column+", v.id) < (?, ?) ORDER BY "+by.column+" DESC, v.id DESC LIMIT ?", args...)
	if err != nil {
		return Page{}, err
	}

	p := Page{Videos: videos}
	if len(videos) > size {
		p.Videos = videos[:size]
		p.Next = by.position(videos[size-1])
	}

	if after == "" {
		return p, nil
	}

	earlier, err := s.videos(ctx,
		"WHERE "+where+" AND ("+by.column+", v.id) >= (?, ?) ORDER BY "+by.column+", v.id LIMIT ?", args...)
	if err != nil {
		return Page{}, err
	}

	p.HasPrevious = len(earlier) > 0
	if len(earlier) > size {
		p.Previous = by.position(earlier[size])
	}

	return p, nil
}

func (o order) position(v Video) string {
	return fmt.Sprintf("%d.%s", o.time(v).UnixMilli(), v.ID)
}

func parsePosition(position string) (at int64, id string, err error) {
	if position == "" {
		return math.MaxInt64, "", nil
	}

	ms, id, _ := strings.Cut(position, ".")

	at, err = strconv.ParseInt(ms, 10, 64)
	if err != nil {
		return 0, "", ErrNotFound
	}

	return at, id, nil
}

func (s *Store) videos(ctx context.Context, clause string, args ...any) ([]Video, error) {
	//nolint:gosec // every caller passes literal SQL and puts values in args
	rows, err := s.db.QueryContext(ctx, `
		SELECT v.id, v.title, v.channel_id, c.name, c.picture, v.published_at, v.length_seconds, v.seen_at
		FROM video v JOIN channel c ON c.id = v.channel_id AND c.removed_at IS NULL
		`+clause, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var videos []Video

	for rows.Next() {
		var (
			v         Video
			published int64
			seconds   int64
			seenAt    sql.Null[int64]
		)
		if err := rows.Scan(&v.ID, &v.Title, &v.ChannelID, &v.ChannelName, &v.ChannelPicture, &published, &seconds, &seenAt); err != nil {
			return nil, err
		}

		v.Published = fromMillis(published)
		v.Length = time.Duration(seconds) * time.Second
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
