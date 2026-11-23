package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migrations holds the SQL that brings the schema from each version to the
// next: migrations[i] upgrades version i to i+1. The schema's version is kept
// in SQLite's user_version, which is 0 in a new database. Add new versions to
// the end and never edit one that has been released.
//
// Times are stored as Unix milliseconds. A video's seen_by is 'user' if it was
// marked seen through MarkSeen or Dismiss and 'app' if the store marked it
// seen itself. Its in_feed is 1 if the channel's latest successful fetch
// listed it.
var migrations = []string{
	`CREATE TABLE channel (
		id              TEXT NOT NULL PRIMARY KEY,
		name            TEXT NOT NULL,
		tier            TEXT NOT NULL CHECK (tier IN ('subscribed', 'followed')),
		last_success_at INTEGER NOT NULL,
		last_error      TEXT,
		failing_since   INTEGER
	) STRICT;

	CREATE TABLE video (
		id           TEXT NOT NULL PRIMARY KEY,
		channel_id   TEXT NOT NULL REFERENCES channel (id) ON DELETE CASCADE,
		title        TEXT NOT NULL,
		published_at INTEGER NOT NULL,
		in_feed      INTEGER NOT NULL CHECK (in_feed IN (0, 1)),
		seen_at      INTEGER,
		seen_by      TEXT CHECK (seen_by IN ('user', 'app')),
		CHECK ((seen_at IS NULL) = (seen_by IS NULL))
	) STRICT;

	CREATE INDEX video_channel_id ON video (channel_id);`,
}

func migrate(ctx context.Context, db *sql.DB) error {
	return inTx(ctx, db, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}

		if version > len(migrations) {
			return fmt.Errorf("schema version %d is newer than this program supports (%d)", version, len(migrations))
		}

		if version == len(migrations) {
			return nil
		}

		for i := version; i < len(migrations); i++ {
			if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
				return fmt.Errorf("migrate schema to version %d: %w", i+1, err)
			}
		}
		// PRAGMA statements don't accept bound parameters.
		_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", len(migrations)))

		return err
	})
}
