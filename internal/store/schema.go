package store

import (
	"context"
	"database/sql"
	"fmt"
)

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

	`ALTER TABLE channel ADD COLUMN picture TEXT NOT NULL DEFAULT '';
	ALTER TABLE video ADD COLUMN length_seconds INTEGER;
	ALTER TABLE video ADD COLUMN no_length_at INTEGER;`,

	`UPDATE video SET seen_at = unixepoch() * 1000, seen_by = 'app'
	WHERE seen_at IS NULL
		AND published_at < (unixepoch() - 15 * 24 * 60 * 60) * 1000
		AND channel_id IN (SELECT id FROM channel WHERE tier = 'followed');`,

	`ALTER TABLE channel ADD COLUMN removed_at INTEGER;`,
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
