CREATE TABLE channel (
	id              TEXT NOT NULL PRIMARY KEY,
	name            TEXT NOT NULL,
	tier            TEXT NOT NULL CHECK (tier IN ('subscribed', 'followed')),
	last_success_at INTEGER NOT NULL,
	last_error      TEXT,
	failing_since   INTEGER
, picture TEXT NOT NULL DEFAULT '', removed_at INTEGER) STRICT;

CREATE TABLE video (
	id           TEXT NOT NULL PRIMARY KEY,
	channel_id   TEXT NOT NULL REFERENCES channel (id) ON DELETE CASCADE,
	title        TEXT NOT NULL,
	published_at INTEGER NOT NULL,
	in_feed      INTEGER NOT NULL CHECK (in_feed IN (0, 1)),
	seen_at      INTEGER,
	seen_by      TEXT CHECK (seen_by IN ('user', 'app')), length_seconds INTEGER NOT NULL DEFAULT 0,
	CHECK ((seen_at IS NULL) = (seen_by IS NULL))
) STRICT;

CREATE INDEX video_channel_id ON video (channel_id);

INSERT INTO channel VALUES
	('UCaaaaaaaaaaaaaaaaaaaaaa', 'A', 'subscribed', 1763800000000, NULL, NULL, 'https://yt3.googleusercontent.com/a=s176', NULL),
	('UCbbbbbbbbbbbbbbbbbbbbbb', 'B', 'followed', 1763700000000, 'feed: fetch failed', 1763750000000, '', NULL);

INSERT INTO video VALUES
	('aaaaaaaaaa1', 'UCaaaaaaaaaaaaaaaaaaaaaa', 'Unseen', 1763790000000, 1, NULL, NULL, 773),
	('aaaaaaaaaa2', 'UCaaaaaaaaaaaaaaaaaaaaaa', 'Seen by user', 1763780000000, 1, 1763795000000, 'user', 4962),
	('bbbbbbbbbb1', 'UCbbbbbbbbbbbbbbbbbbbbbb', 'Seen by app', 1763600000000, 0, 1763700000000, 'app', 0);

PRAGMA user_version = 4;
