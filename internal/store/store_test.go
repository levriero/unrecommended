package store_test

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	_ "modernc.org/sqlite"

	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/youtube"
)

const (
	chanA = "UCaaaaaaaaaaaaaaaaaaaaaa"
	chanB = "UCbbbbbbbbbbbbbbbbbbbbbb"
	day   = 24 * time.Hour
)

func openStore(t *testing.T) *store.Store {
	t.Helper()

	s, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})

	return s
}

func newFeed(channelID, name string, videos ...youtube.Video) *youtube.Feed {
	return &youtube.Feed{ChannelID: channelID, ChannelName: name, Videos: videos}
}

func video(id string, age time.Duration) youtube.Video {
	return youtube.Video{ID: id, Title: "Title " + id, Published: time.Now().Add(-age)}
}

func ids(videos []store.Video) []string {
	out := make([]string, 0, len(videos))
	for _, v := range videos {
		out = append(out, v.ID)
	}

	return out
}

func addChannel(t *testing.T, s *store.Store, f *youtube.Feed, tier store.Tier) {
	t.Helper()

	if _, err := s.AddChannel(t.Context(), f, tier, 0); err != nil {
		t.Fatalf("AddChannel(%s) error = %v", f.ChannelID, err)
	}
}

func recordFetch(t *testing.T, s *store.Store, f *youtube.Feed) {
	t.Helper()

	if err := s.RecordFetch(t.Context(), f); err != nil {
		t.Fatalf("RecordFetch(%s) error = %v", f.ChannelID, err)
	}
}

func markSeen(t *testing.T, s *store.Store, id string) {
	t.Helper()

	if err := s.MarkSeen(t.Context(), id); err != nil {
		t.Fatalf("MarkSeen(%s) error = %v", id, err)
	}
}

func setTier(t *testing.T, s *store.Store, channelID string, tier store.Tier) {
	t.Helper()

	if err := s.SetTier(t.Context(), channelID, tier); err != nil {
		t.Fatalf("SetTier(%s, %s) error = %v", channelID, tier, err)
	}
}

func checkVideos(t *testing.T, name string, list func(after string, size int) (store.Page, error), want ...string) {
	t.Helper()

	p, err := list("", 100)
	if err != nil {
		t.Fatalf("%s() error = %v", name, err)
	}

	if got := ids(p.Videos); !slices.Equal(got, want) || p.Next != "" {
		t.Errorf("%s() = %q with Next %q, want %q on one page", name, got, p.Next, want)
	}
}

func checkUnseen(t *testing.T, s *store.Store, tier store.Tier, want ...string) {
	t.Helper()
	checkVideos(t, string(tier)+" Unseen", func(after string, size int) (store.Page, error) {
		return s.Unseen(t.Context(), tier, after, size)
	}, want...)
}

func checkHistory(t *testing.T, s *store.Store, want ...string) {
	t.Helper()
	checkVideos(t, "History", func(after string, size int) (store.Page, error) {
		return s.History(t.Context(), after, size)
	}, want...)
}

func checkChannel(t *testing.T, name string, got, want store.Channel) {
	t.Helper()

	if got.ID != want.ID || got.Name != want.Name || got.Tier != want.Tier || got.LastError != want.LastError ||
		!got.LastSuccess.Equal(want.LastSuccess) || !got.FailingSince.Equal(want.FailingSince) {
		t.Errorf("%s() = %+v, want %+v", name, got, want)
	}
}

func TestOpenReopensExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	s, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	if _, err := s.AddChannel(t.Context(), newFeed(chanA, "A"), store.Subscribed, 0); err != nil {
		t.Fatalf("AddChannel() error = %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	s, err = store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("second Open() error = %v", err)
	}

	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	if _, err := s.Channel(t.Context(), chanA); err != nil {
		t.Errorf("Channel() after reopening error = %v", err)
	}
}

func createDatabase(t *testing.T, script string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "test.db")

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.ExecContext(t.Context(), script); err != nil {
		t.Fatal(err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestOpenRejectsNewerSchema(t *testing.T) {
	path := createDatabase(t, "PRAGMA user_version = 1000")

	if s, err := store.Open(t.Context(), path); err == nil {
		if err := s.Close(); err != nil {
			t.Error(err)
		}

		t.Error("Open() of a database with a newer schema succeeded, want error")
	}
}

func TestOpenUpgradesReleasedSchemas(t *testing.T) {
	fresh := filepath.Join(t.TempDir(), "fresh.db")
	openAndClose(t, fresh)
	want, initial := describe(t, fresh)

	fixtures, err := filepath.Glob(filepath.Join("testdata", "schema", "*.sql"))
	if err != nil || len(fixtures) == 0 {
		t.Fatalf("no schema fixtures: %v", err)
	}

	for _, fixture := range fixtures {
		t.Run(filepath.Base(fixture), func(t *testing.T) {
			script, err := os.ReadFile(fixture)
			if err != nil {
				t.Fatal(err)
			}

			path := createDatabase(t, string(script))
			_, before := describe(t, path)
			openAndClose(t, path)
			got, after := describe(t, path)

			if !slices.Equal(got, want) {
				t.Errorf("upgraded schema =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}

			wantRows := maps.Clone(initial)
			maps.Copy(wantRows, before)
			if !maps.Equal(after, wantRows) {
				t.Errorf("row counts after upgrade = %v, want %v", after, wantRows)
			}
		})
	}
}

func TestOpenMarksExpiredFollowedVideosSeen(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("testdata", "schema", "2.sql"))
	if err != nil {
		t.Fatal(err)
	}

	path := createDatabase(t, string(script)+`
		INSERT INTO video (id, channel_id, title, published_at, in_feed, seen_at, seen_by) VALUES
			('expired', 'UCbbbbbbbbbbbbbbbbbbbbbb', 'Expired', unixepoch('now', '-16 days') * 1000, 1, NULL, NULL),
			('watched', 'UCbbbbbbbbbbbbbbbbbbbbbb', 'Watched', unixepoch('now', '-16 days') * 1000, 1, unixepoch('now', '-1 day') * 1000, 'user'),
			('recent', 'UCbbbbbbbbbbbbbbbbbbbbbb', 'Recent', unixepoch('now', '-14 days') * 1000, 1, NULL, NULL);`)

	s, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	checkUnseen(t, s, store.Followed, "recent")
	checkUnseen(t, s, store.Subscribed, "aaaaaaaaaa1")
	checkHistory(t, s, "watched", "aaaaaaaaaa2")

	v, err := s.Video(t.Context(), "expired")
	if err != nil {
		t.Fatal(err)
	}

	if time.Since(v.SeenAt).Abs() > time.Minute {
		t.Errorf("Video(expired).SeenAt = %v, want the time of the upgrade", v.SeenAt)
	}
}

func openAndClose(t *testing.T, path string) {
	t.Helper()

	s, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func describe(t *testing.T, path string) (schema []string, rows map[string]int) {
	t.Helper()

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()

	var version int
	if err := db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}

	schema = []string{fmt.Sprintf("user_version %d", version)}

	objects, err := db.QueryContext(t.Context(),
		"SELECT type, name, coalesce(sql, '') FROM sqlite_schema ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer objects.Close()

	var tables []string

	for objects.Next() {
		var typ, name, text string
		if err := objects.Scan(&typ, &name, &text); err != nil {
			t.Fatal(err)
		}

		schema = append(schema, typ+" "+name+": "+strings.Join(strings.Fields(text), " "))
		if typ == "table" {
			tables = append(tables, name)
		}
	}

	if err := objects.Err(); err != nil {
		t.Fatal(err)
	}

	rows = make(map[string]int, len(tables))
	for _, table := range tables {
		var n int
		if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil {
			t.Fatal(err)
		}

		rows[table] = n
	}

	return schema, rows
}

func TestOpenRejectsPath(t *testing.T) {
	for _, path := range []string{
		filepath.Join(t.TempDir(), "what?.db"),
		"",
	} {
		if s, err := store.Open(t.Context(), path); err == nil {
			if err := s.Close(); err != nil {
				t.Error(err)
			}

			t.Errorf("Open(%q) succeeded, want error", path)
		}
	}
}

func TestAddChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)

		got, err := s.AddChannel(t.Context(), newFeed(chanA, "Channel A", video("a1", day), video("a2", 2*day)), store.Subscribed, 0)
		if err != nil {
			t.Fatalf("AddChannel() error = %v", err)
		}

		want := store.Channel{ID: chanA, Name: "Channel A", Tier: store.Subscribed, LastSuccess: time.Now()}
		checkChannel(t, "AddChannel", got, want)

		got, err = s.Channel(t.Context(), chanA)
		if err != nil {
			t.Fatalf("Channel() error = %v", err)
		}

		checkChannel(t, "Channel", got, want)

		checkUnseen(t, s, store.Subscribed)
		checkHistory(t, s)

		v, err := s.Video(t.Context(), "a1")
		if err != nil {
			t.Fatalf("Video() error = %v", err)
		}

		if !v.SeenAt.Equal(time.Now()) {
			t.Errorf("Video().SeenAt = %v, want %v", v.SeenAt, time.Now())
		}
	})
}

func TestAddChannelLeavesNewestUnseen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)

		_, err := s.AddChannel(t.Context(), newFeed(chanA, "A",
			video("a3", 30*day), video("a1", day), video("a4", 40*day), video("a2", 20*day)), store.Followed, 3)
		if err != nil {
			t.Fatalf("AddChannel() error = %v", err)
		}

		checkUnseen(t, s, store.Followed, "a1", "a2", "a3")
		checkHistory(t, s)

		v, err := s.Video(t.Context(), "a4")
		if err != nil {
			t.Fatalf("Video() error = %v", err)
		}

		if !v.Seen() {
			t.Errorf("Video(a4).Seen() = false, want true")
		}
	})
}

func TestAddChannelAllUnseen(t *testing.T) {
	s := openStore(t)

	f := newFeed(chanA, "A", video("a1", day), video("a2", 2*day))
	if _, err := s.AddChannel(t.Context(), f, store.Subscribed, len(f.Videos)); err != nil {
		t.Fatalf("AddChannel() error = %v", err)
	}

	checkUnseen(t, s, store.Subscribed, "a1", "a2")
	checkHistory(t, s)
}

func TestAddChannelDuplicate(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "Channel A"), store.Followed)

	_, err := s.AddChannel(t.Context(), newFeed(chanA, "Renamed"), store.Subscribed, 0)

	var dup *store.DuplicateChannelError
	if !errors.As(err, &dup) {
		t.Fatalf("AddChannel() of an existing channel error = %v, want a *DuplicateChannelError", err)
	}

	if dup.Channel.Name != "Channel A" || dup.Channel.Tier != store.Followed {
		t.Errorf("DuplicateChannelError.Channel = %+v, want the existing channel", dup.Channel)
	}
}

func TestAddChannelInvalidTier(t *testing.T) {
	s := openStore(t)
	if _, err := s.AddChannel(t.Context(), newFeed(chanA, "A"), "favourite", 0); err == nil {
		t.Error("AddChannel() with an invalid tier succeeded, want error")
	}
}

func TestChannels(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanB, "beta"), store.Subscribed)
	addChannel(t, s, newFeed(chanA, "Alpha"), store.Followed)

	got, err := s.Channels(t.Context())
	if err != nil {
		t.Fatalf("Channels() error = %v", err)
	}

	names := make([]string, 0, len(got))
	for _, c := range got {
		names = append(names, c.Name)
	}

	if want := []string{"Alpha", "beta"}; !slices.Equal(names, want) {
		t.Errorf("Channels() names = %q, want %q", names, want)
	}
}

func TestNotFound(t *testing.T) {
	s := openStore(t)
	ctx := t.Context()

	for name, call := range map[string]func() error{
		"Channel":     func() error { _, err := s.Channel(ctx, chanA); return err },
		"Video":       func() error { _, err := s.Video(ctx, "nope"); return err },
		"SetTier":     func() error { return s.SetTier(ctx, chanA, store.Followed) },
		"Remove":      func() error { return s.RemoveChannel(ctx, chanA) },
		"Removed":     func() error { _, err := s.RemovedChannel(ctx, chanA); return err },
		"Restore":     func() error { return s.RestoreChannel(ctx, chanA) },
		"RecordFetch": func() error { return s.RecordFetch(ctx, newFeed(chanA, "A")) },
		"SetPicture":  func() error { return s.SetPicture(ctx, chanA, "https://example.com/a") },
		"SetLength":   func() error { return s.SetLength(ctx, "nope", time.Minute) },
		"RecordFetchError": func() error {
			return s.RecordFetchError(ctx, chanA, errors.New("boom"))
		},
		"MarkSeen":   func() error { return s.MarkSeen(ctx, "nope") },
		"MarkUnseen": func() error { return s.MarkUnseen(ctx, "nope") },
		"Unseen":     func() error { _, err := s.Unseen(ctx, store.Followed, "nope", 1); return err },
	} {
		if err := call(); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s() error = %v, want ErrNotFound", name, err)
		}
	}
}

func TestRecordFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A", video("old", 3*day)), store.Subscribed)
		addChannel(t, s, newFeed(chanB, "B"), store.Subscribed)

		time.Sleep(time.Hour)

		renamed := video("old", 3*day)
		renamed.Title = "New title"
		recordFetch(t, s, newFeed(chanA, "A", video("a2", 2*time.Hour), video("a1", day), renamed))
		recordFetch(t, s, newFeed(chanB, "B", video("b1", 3*time.Hour)))

		checkUnseen(t, s, store.Subscribed, "a2", "b1", "a1")

		v, err := s.Video(t.Context(), "old")
		if err != nil {
			t.Fatalf("Video() error = %v", err)
		}

		if v.Title != "New title" || v.SeenAt.IsZero() {
			t.Errorf("Video(old) = %+v, want new title and still seen", v)
		}

		c, err := s.Channel(t.Context(), chanA)
		if err != nil {
			t.Fatal(err)
		}

		if !c.LastSuccess.Equal(time.Now()) {
			t.Errorf("LastSuccess = %v, want %v", c.LastSuccess, time.Now())
		}
	})
}

func TestRecordFetchKeepsReturningVideosSeen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		backlog := video("backlog", 4*day)
		later := video("later", 3*day)
		between := video("between", 2*day)
		latest := video("latest", day)

		addChannel(t, s, newFeed(chanA, "A", backlog), store.Subscribed)
		recordFetch(t, s, newFeed(chanA, "A", latest, later))
		time.Sleep(3 * day)

		if _, err := s.Cleanup(t.Context()); err != nil {
			t.Fatal(err)
		}

		if _, err := s.Video(t.Context(), "backlog"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("after Cleanup(), Video(backlog) error = %v, want ErrNotFound", err)
		}

		recordFetch(t, s, newFeed(chanA, "A", latest, between, later, backlog))
		checkUnseen(t, s, store.Subscribed, "latest", "between", "later")
		checkHistory(t, s)
	})
}

func TestRecordFetchError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A"), store.Subscribed)

		added := time.Now()

		time.Sleep(time.Hour)

		firstFailure := time.Now()

		if err := s.RecordFetchError(t.Context(), chanA, errors.New("first")); err != nil {
			t.Fatalf("RecordFetchError() error = %v", err)
		}

		time.Sleep(time.Hour)

		if err := s.RecordFetchError(t.Context(), chanA, errors.New("second")); err != nil {
			t.Fatalf("RecordFetchError() error = %v", err)
		}

		c, err := s.Channel(t.Context(), chanA)
		if err != nil {
			t.Fatal(err)
		}

		if c.LastError != "second" || !c.FailingSince.Equal(firstFailure) || !c.LastSuccess.Equal(added) {
			t.Errorf("after two failures, Channel() = %+v, want LastError %q, FailingSince %v, LastSuccess %v",
				c, "second", firstFailure, added)
		}

		recordFetch(t, s, newFeed(chanA, "A"))

		c, err = s.Channel(t.Context(), chanA)
		if err != nil {
			t.Fatal(err)
		}

		if c.LastError != "" || !c.FailingSince.IsZero() {
			t.Errorf("after a success, Channel() = %+v, want no error", c)
		}
	})
}

func TestUnseen(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A"), store.Followed)
	addChannel(t, s, newFeed(chanB, "B"), store.Subscribed)
	recordFetch(t, s, newFeed(chanA, "A", video("old", 100*day), video("new", day)))
	recordFetch(t, s, newFeed(chanB, "B", video("sub", day)))

	checkUnseen(t, s, store.Followed, "new", "old")
	checkUnseen(t, s, store.Subscribed, "sub")
}

func TestUnseenCounts(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("backlog", 3*day)), store.Followed)
	addChannel(t, s, newFeed(chanB, "B"), store.Subscribed)
	recordFetch(t, s, newFeed(chanA, "A", video("a1", day), video("a2", 2*day)))
	recordFetch(t, s, newFeed(chanB, "B", video("b1", day)))

	if n, err := s.UnseenCounts(t.Context()); err != nil || n != (store.UnseenCounts{Subscribed: 1, Followed: 2}) {
		t.Errorf("UnseenCounts() = %+v, %v, want 1 subscribed and 2 followed", n, err)
	}

	if c, err := s.Channel(t.Context(), chanA); err != nil || c.Unseen != 2 {
		t.Errorf("Channel().Unseen = %d, %v, want 2", c.Unseen, err)
	}
}

func TestPagesDoNotSkipOrRepeatVideos(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A"), store.Subscribed)
		recordFetch(t, s, newFeed(chanA, "A",
			video("v1", day), video("v2", 2*day), video("v3", 2*day), video("v4", 2*day), video("v5", 3*day)))

		unseen := func(after string) (store.Page, error) {
			return s.Unseen(t.Context(), store.Subscribed, after, 2)
		}
		history := func(after string) (store.Page, error) { return s.History(t.Context(), after, 2) }
		check := func(list func(string) (store.Page, error), after string, want ...string) string {
			t.Helper()

			p, err := list(after)
			if err != nil {
				t.Fatal(err)
			}

			if got := ids(p.Videos); !slices.Equal(got, want) {
				t.Errorf("page after %q lists %q, want %q", after, got, want)
			}

			return p.Next
		}

		next := check(unseen, "", "v1", "v4")

		for _, id := range []string{"v5", "v4", "v1"} {
			markSeen(t, s, id)
			time.Sleep(time.Minute)
		}

		if next := check(unseen, next, "v3", "v2"); next != "" {
			t.Errorf("last page of Unseen has Next %q, want none", next)
		}

		next = check(history, "", "v1", "v4")

		if err := s.MarkUnseen(t.Context(), "v4"); err != nil {
			t.Fatal(err)
		}

		markSeen(t, s, "v3")

		if next := check(history, next, "v5"); next != "" {
			t.Errorf("last page of History has Next %q, want none", next)
		}
	})
}

func TestPreviousPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A"), store.Subscribed)
		recordFetch(t, s, newFeed(chanA, "A",
			video("v1", day), video("v4", 2*day), video("v3", 2*day), video("v2", 2*day), video("v5", 3*day), video("v6", 4*day)))

		check := func(after string, hasPrevious bool, want ...string) store.Page {
			t.Helper()

			p, err := s.Unseen(t.Context(), store.Subscribed, after, 2)
			if err != nil {
				t.Fatal(err)
			}

			if got := ids(p.Videos); !slices.Equal(got, want) || p.HasPrevious != hasPrevious {
				t.Errorf("page after %q lists %q with HasPrevious %t, want %q with %t", after, got, p.HasPrevious, want, hasPrevious)
			}

			return p
		}

		second := check("", false, "v1", "v4").Next
		third := check(second, true, "v3", "v2").Next

		check(check(third, true, "v5", "v6").Previous, true, "v3", "v2")

		markSeen(t, s, "v3")
		check(check(third, true, "v5", "v6").Previous, true, "v4", "v2")

		markSeen(t, s, "v5")
		markSeen(t, s, "v6")
		check(check(third, true).Previous, true, "v4", "v2")

		markSeen(t, s, "v1")

		if p := check(third, true); p.Previous != "" {
			t.Errorf("with one page of earlier videos left, Previous = %q, want the first page", p.Previous)
		}

		markSeen(t, s, "v2")
		markSeen(t, s, "v4")
		check(third, false)
	})
}

func TestMarkSeenAndUnseen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A"), store.Subscribed)
		recordFetch(t, s, newFeed(chanA, "A", video("v1", day), video("v2", 2*day), video("v3", 3*day)))

		markSeen(t, s, "v2")
		time.Sleep(time.Minute)
		markSeen(t, s, "v1")
		checkUnseen(t, s, store.Subscribed, "v3")
		checkHistory(t, s, "v1", "v2")

		if err := s.MarkUnseen(t.Context(), "v2"); err != nil {
			t.Fatalf("MarkUnseen() error = %v", err)
		}

		checkUnseen(t, s, store.Subscribed, "v2", "v3")
		checkHistory(t, s, "v1")
	})
}

func TestBacklogEntersHistoryWhenMarkedSeen(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("watched", day), video("wanted", 2*day)), store.Subscribed)

	markSeen(t, s, "watched")
	checkHistory(t, s, "watched")

	if err := s.MarkUnseen(t.Context(), "wanted"); err != nil {
		t.Fatalf("MarkUnseen(wanted) error = %v", err)
	}

	checkUnseen(t, s, store.Subscribed, "wanted")
}

func TestChannelVideos(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("backlog", 3*day)), store.Followed)
	recordFetch(t, s, newFeed(chanA, "A", video("new", day), video("opened", 2*day), video("old", 30*day)))
	addChannel(t, s, newFeed(chanB, "B"), store.Subscribed)
	recordFetch(t, s, newFeed(chanB, "B", video("other", day)))
	markSeen(t, s, "opened")

	list := func(id string) func(string, int) (store.Page, error) {
		return func(after string, size int) (store.Page, error) {
			return s.ChannelVideos(t.Context(), id, after, size)
		}
	}
	checkVideos(t, "ChannelVideos", list(chanA), "new", "opened", "backlog", "old")
	checkVideos(t, "ChannelVideos of an unknown channel", list("UCnope"))
}

func TestSetPicture(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("v1", day)), store.Subscribed)

	const picture = "https://example.com/a"
	if err := s.SetPicture(t.Context(), chanA, picture); err != nil {
		t.Fatal(err)
	}

	c, err := s.Channel(t.Context(), chanA)
	if err != nil {
		t.Fatal(err)
	}

	v, err := s.Video(t.Context(), "v1")
	if err != nil {
		t.Fatal(err)
	}

	if c.Picture != picture || v.ChannelPicture != picture {
		t.Errorf("channel has picture %q and its video %q, want %q for both", c.Picture, v.ChannelPicture, picture)
	}
}

func TestVideosWithoutLength(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("gone", 3*day), video("old", 2*day)), store.Subscribed)
	addChannel(t, s, newFeed(chanB, "B", video("other", day)), store.Subscribed)
	recordFetch(t, s, newFeed(chanA, "A", video("old", 2*day), video("known", day), video("new", time.Hour)))

	if err := s.SetLength(t.Context(), "known", 90*time.Second); err != nil {
		t.Fatal(err)
	}

	videos, err := s.VideosWithoutLength(t.Context(), chanA)
	if err != nil {
		t.Fatal(err)
	}

	if len(videos) != 2 || videos[0].ID != "new" || videos[1].ID != "old" {
		t.Errorf("VideosWithoutLength() = %+v, want new and old", videos)
	}

	v, err := s.Video(t.Context(), "known")
	if err != nil {
		t.Fatal(err)
	}

	if v.Length != 90*time.Second {
		t.Errorf("Length = %v, want 1m30s", v.Length)
	}
}

func TestSetTier(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A"), store.Followed)
	recordFetch(t, s, newFeed(chanA, "A", video("new", day), video("old", 30*day)))

	setTier(t, s, chanA, store.Subscribed)
	checkUnseen(t, s, store.Followed)
	checkUnseen(t, s, store.Subscribed, "new", "old")

	setTier(t, s, chanA, store.Followed)
	checkUnseen(t, s, store.Subscribed)
	checkUnseen(t, s, store.Followed, "new", "old")

	if err := s.SetTier(t.Context(), chanA, "favourite"); err == nil {
		t.Error("SetTier() with an invalid tier succeeded, want error")
	}

	removeChannel(t, s, chanA)

	if err := s.SetTier(t.Context(), chanA, store.Subscribed); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SetTier() of a removed channel error = %v, want ErrNotFound", err)
	}
}

func TestRemoveAndRestoreChannel(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A"), store.Followed)
	addChannel(t, s, newFeed(chanB, "B"), store.Followed)
	recordFetch(t, s, newFeed(chanA, "A", video("a1", day), video("a2", 2*day)))
	recordFetch(t, s, newFeed(chanB, "B", video("b1", 3*day)))
	markSeen(t, s, "a2")
	removeChannel(t, s, chanA)

	if _, err := s.Channel(t.Context(), chanA); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Channel() of a removed channel error = %v, want ErrNotFound", err)
	}

	if _, err := s.Video(t.Context(), "a1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Video() of a removed channel's video error = %v, want ErrNotFound", err)
	}

	if channels, err := s.Channels(t.Context()); err != nil || len(channels) != 1 || channels[0].ID != chanB {
		t.Errorf("Channels() after removing A = %+v, %v, want only B", channels, err)
	}

	if n, err := s.UnseenCounts(t.Context()); err != nil || n.Followed != 1 {
		t.Errorf("UnseenCounts() after removing A = %+v, %v, want 1 followed", n, err)
	}

	checkUnseen(t, s, store.Followed, "b1")
	checkHistory(t, s)

	if c, err := s.RemovedChannel(t.Context(), chanA); err != nil || c.Name != "A" {
		t.Errorf("RemovedChannel() = %+v, %v, want A", c, err)
	}

	if err := s.RestoreChannel(t.Context(), chanA); err != nil {
		t.Fatalf("RestoreChannel() error = %v", err)
	}

	checkUnseen(t, s, store.Followed, "a1", "b1")
	checkHistory(t, s, "a2")

	if _, err := s.RemovedChannel(t.Context(), chanA); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RemovedChannel() of a restored channel error = %v, want ErrNotFound", err)
	}
}

func removeChannel(t *testing.T, s *store.Store, id string) {
	t.Helper()

	if err := s.RemoveChannel(t.Context(), id); err != nil {
		t.Fatalf("RemoveChannel(%s) error = %v", id, err)
	}
}

func TestAddRemovedChannelStartsAgain(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("a1", day), video("a2", 2*day)), store.Subscribed)
	markSeen(t, s, "a1")
	removeChannel(t, s, chanA)

	if _, err := s.AddChannel(t.Context(), newFeed(chanA, "A", video("a1", day)), store.Followed, 1); err != nil {
		t.Fatalf("AddChannel() of a removed channel error = %v", err)
	}

	checkUnseen(t, s, store.Followed, "a1")
	checkHistory(t, s)

	if _, err := s.Video(t.Context(), "a2"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Video() from before the channel was removed error = %v, want ErrNotFound", err)
	}
}

func TestCleanupDeletesRemovedChannels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A", video("a1", day)), store.Subscribed)
		removeChannel(t, s, chanA)

		time.Sleep(day)
		removeChannel(t, s, chanA)

		cleanup := func() {
			t.Helper()

			if _, err := s.Cleanup(t.Context()); err != nil {
				t.Fatalf("Cleanup() error = %v", err)
			}
		}

		time.Sleep(day)
		cleanup()

		if _, err := s.RemovedChannel(t.Context(), chanA); err != nil {
			t.Fatalf("RemovedChannel() after 48 hours error = %v", err)
		}

		time.Sleep(time.Second)
		cleanup()

		if err := s.RestoreChannel(t.Context(), chanA); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RestoreChannel() after Cleanup() error = %v, want ErrNotFound", err)
		}
	})
}

func TestCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A", video("backlog-listed", 3*day), video("backlog-gone", 4*day)), store.Followed)
		recordFetch(t, s, newFeed(chanA, "A",
			video("watched-gone", day),
			video("unseen-gone", 2*day),
			video("backlog-listed", 3*day),
			video("backlog-gone", 4*day),
		))
		markSeen(t, s, "watched-gone")
		recordFetch(t, s, newFeed(chanA, "A", video("backlog-listed", 3*day)))

		cleanup := func(want int64) {
			t.Helper()

			if n, err := s.Cleanup(t.Context()); err != nil || n != want {
				t.Errorf("Cleanup() = %d, %v, want %d", n, err, want)
			}
		}

		time.Sleep(2 * day)
		cleanup(0)
		time.Sleep(time.Second)
		cleanup(1)

		checkVideos(t, "ChannelVideos", func(after string, size int) (store.Page, error) {
			return s.ChannelVideos(t.Context(), chanA, after, size)
		}, "watched-gone", "unseen-gone", "backlog-listed")
	})
}
