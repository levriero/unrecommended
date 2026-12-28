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
	ALTER TABLE video ADD COLUMN length_seconds INTEGER NOT NULL DEFAULT 0;`,

	`UPDATE video SET seen_at = unixepoch() * 1000, seen_by = 'app'
	WHERE seen_at IS NULL
		AND published_at < unixepoch('now', '-15 days') * 1000
		AND channel_id IN (SELECT id FROM channel WHERE tier = 'followed');`,

	`ALTER TABLE channel ADD COLUMN removed_at INTEGER;`,

	`CREATE TABLE sign_in (
		id              INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
		instance_id     TEXT NOT NULL,
		password_hash   TEXT,
		setup_code_hash BLOB
	) STRICT;

	INSERT INTO sign_in (id, instance_id) VALUES (1, lower(hex(randomblob(4))));

	CREATE TABLE session (
		token_hash BLOB NOT NULL PRIMARY KEY,
		expires_at INTEGER NOT NULL
	) STRICT;`,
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
