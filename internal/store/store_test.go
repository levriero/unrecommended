package store_test

import (
	"context"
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

	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/store"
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

func newFeed(channelID, name string, videos ...feed.Video) *feed.Feed {
	return &feed.Feed{ChannelID: channelID, ChannelName: name, Videos: videos}
}

func video(id string, age time.Duration) feed.Video {
	return feed.Video{ID: id, Title: "Title " + id, Published: time.Now().Add(-age)}
}

func ids(videos []store.Video) []string {
	out := make([]string, 0, len(videos))
	for _, v := range videos {
		out = append(out, v.ID)
	}

	return out
}

func addChannel(t *testing.T, s *store.Store, f *feed.Feed, tier store.Tier) {
	t.Helper()

	if _, err := s.AddChannel(t.Context(), f, tier, 0); err != nil {
		t.Fatalf("AddChannel(%s) error = %v", f.ChannelID, err)
	}
}

func recordFetch(t *testing.T, s *store.Store, f *feed.Feed) {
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

func checkPage(t *testing.T, name string, list func() (store.Page, error), want ...string) store.Page {
	t.Helper()

	got, err := list()
	if err != nil {
		t.Fatalf("%s() error = %v", name, err)
	}

	if want == nil {
		want = []string{}
	}

	if !slices.Equal(ids(got.Videos), want) {
		t.Errorf("%s() = %q, want %q", name, ids(got.Videos), want)
	}

	return got
}

func checkUnseen(t *testing.T, s *store.Store, tier store.Tier, want ...string) {
	t.Helper()
	checkPage(t, "Unseen "+string(tier), func() (store.Page, error) { return s.Unseen(t.Context(), tier, time.Now(), 1, 100) }, want...)

	n, err := s.UnseenCount(t.Context(), tier)
	if err != nil {
		t.Fatalf("UnseenCount(%s) error = %v", tier, err)
	}

	if n != len(want) {
		t.Errorf("UnseenCount(%s) = %d, want %d", tier, n, len(want))
	}
}

func checkSubscribed(t *testing.T, s *store.Store, want ...string) {
	t.Helper()
	checkUnseen(t, s, store.Subscribed, want...)
}

func checkFollowed(t *testing.T, s *store.Store, want ...string) {
	t.Helper()
	checkUnseen(t, s, store.Followed, want...)
}

func checkHistory(t *testing.T, s *store.Store, want ...string) {
	t.Helper()
	checkPage(t, "History", func() (store.Page, error) { return s.History(t.Context(), 1, 100) }, want...)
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

func TestOpenRejectsNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := db.ExecContext(t.Context(), "PRAGMA user_version = 1000"); err != nil {
		t.Fatal(err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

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
	want, _ := describe(t, fresh)

	fixtures, err := filepath.Glob(filepath.Join("testdata", "schema", "*.sql"))
	if err != nil || len(fixtures) == 0 {
		t.Fatalf("no schema fixtures: %v", err)
	}

	for _, fixture := range fixtures {
		t.Run(filepath.Base(fixture), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "test.db")

			script, err := os.ReadFile(fixture)
			if err != nil {
				t.Fatal(err)
			}

			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := db.ExecContext(t.Context(), string(script)); err != nil {
				t.Fatal(err)
			}

			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			_, before := describe(t, path)
			openAndClose(t, path)
			got, after := describe(t, path)

			if !slices.Equal(got, want) {
				t.Errorf("upgraded schema =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}

			if !maps.Equal(after, before) {
				t.Errorf("row counts after upgrade = %v, want %v", after, before)
			}
		})
	}
}

func TestUpgradeMarksExpiredFollowedVideosSeen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	script, err := os.ReadFile(filepath.Join("testdata", "schema", "1.sql"))
	if err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}

	recent := time.Now().Add(-14 * day).UnixMilli()

	_, err = db.ExecContext(t.Context(), string(script)+`
		INSERT INTO video VALUES
			('expired', 'UCbbbbbbbbbbbbbbbbbbbbbb', 'Expired', 1763600000000, 1, NULL, NULL),
			('recent', 'UCbbbbbbbbbbbbbbbbbbbbbb', 'Recent', ?, 1, NULL, NULL);`, recent)
	if err != nil {
		t.Fatal(err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})

	checkFollowed(t, s, "recent")
	checkSubscribed(t, s, "aaaaaaaaaa1")
	checkHistory(t, s, "aaaaaaaaaa2")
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

		checkSubscribed(t, s)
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
			video("a3", 3*day), video("a1", day), video("a4", 4*day), video("a2", 2*day)), store.Subscribed, 3)
		if err != nil {
			t.Fatalf("AddChannel() error = %v", err)
		}

		checkSubscribed(t, s, "a1", "a2", "a3")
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

	checkSubscribed(t, s, "a1", "a2")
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
		"Channel":        func() error { _, err := s.Channel(ctx, chanA); return err },
		"Video":          func() error { _, err := s.Video(ctx, "nope"); return err },
		"SetTier":        func() error { return s.SetTier(ctx, chanA, store.Followed) },
		"Remove":         func() error { return s.RemoveChannel(ctx, chanA) },
		"RecordFetch":    func() error { return s.RecordFetch(ctx, newFeed(chanA, "A")) },
		"Restore":        func() error { return s.RestoreChannel(ctx, chanA) },
		"RemovedChannel": func() error { _, err := s.RemovedChannel(ctx, chanA); return err },
		"NeedsDetails":   func() error { _, err := s.NeedsDetails(ctx, chanA); return err },
		"RecordDetails":  func() error { return s.RecordDetails(ctx, &feed.Details{ChannelID: chanA}) },
		"RecordFetchError": func() error {
			return s.RecordFetchError(ctx, chanA, errors.New("boom"))
		},
		"MarkSeen":   func() error { return s.MarkSeen(ctx, "nope") },
		"MarkUnseen": func() error { return s.MarkUnseen(ctx, "nope") },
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

		checkSubscribed(t, s, "a2", "b1", "a1")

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
		checkSubscribed(t, s, "latest", "between", "later")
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

func TestUnseenKeepsOldFollowedVideos(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A"), store.Followed)
		addChannel(t, s, newFeed(chanB, "B"), store.Subscribed)
		recordFetch(t, s, newFeed(chanA, "A", video("new", day), video("old", 100*day)))
		recordFetch(t, s, newFeed(chanB, "B", video("sub", day)))
		time.Sleep(100 * day)

		if _, err := s.Cleanup(t.Context()); err != nil {
			t.Fatal(err)
		}

		checkFollowed(t, s, "new", "old")
		checkSubscribed(t, s, "sub")
	})
}

func TestUnseenPages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A"), store.Subscribed)
		recordFetch(t, s, newFeed(chanA, "A",
			video("v1", 1*day), video("v2", 2*day), video("v3", 3*day), video("v4", 4*day), video("v5", 5*day)))

		opened := time.Now()
		list := func(since time.Time, n int) func() (store.Page, error) {
			return func() (store.Page, error) { return s.Unseen(t.Context(), store.Subscribed, since, n, 2) }
		}

		checkPage(t, "Unseen page 1", list(opened, 1), "v1", "v2")
		time.Sleep(time.Minute)
		markSeen(t, s, "v1")
		markSeen(t, s, "v4")

		p := checkPage(t, "Unseen page 2 after seeing a video on page 1", list(opened, 2), "v3")
		if p.Number != 2 || p.Pages != 3 || p.Total != 5 {
			t.Errorf("Unseen page 2 has Number %d, Pages %d, Total %d, want 2, 3, 5", p.Number, p.Pages, p.Total)
		}

		p = checkPage(t, "Unseen opened again", list(time.Now(), 1), "v2", "v3")
		if p.Pages != 2 || p.Total != 3 {
			t.Errorf("Unseen opened again has Pages %d, Total %d, want 2, 3", p.Pages, p.Total)
		}

		if p := checkPage(t, "Unseen past the last page", list(time.Now(), 9), "v5"); p.Number != 2 {
			t.Errorf("Unseen past the last page has Number %d, want 2", p.Number)
		}

		if p := checkPage(t, "Unseen before the first page", list(time.Now(), -1), "v2", "v3"); p.Number != 1 {
			t.Errorf("Unseen before the first page has Number %d, want 1", p.Number)
		}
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
		checkSubscribed(t, s, "v3")
		checkHistory(t, s, "v1", "v2")

		if err := s.MarkUnseen(t.Context(), "v2"); err != nil {
			t.Fatalf("MarkUnseen() error = %v", err)
		}

		checkSubscribed(t, s, "v2", "v3")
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

	checkSubscribed(t, s, "wanted")
}

func TestChannelVideos(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("backlog", 3*day)), store.Followed)
	recordFetch(t, s, newFeed(chanA, "A", video("new", day), video("opened", 2*day), video("old", 30*day)))
	addChannel(t, s, newFeed(chanB, "B"), store.Subscribed)
	recordFetch(t, s, newFeed(chanB, "B", video("other", day)))
	markSeen(t, s, "opened")

	list := func(id string, n int) func() (store.Page, error) {
		return func() (store.Page, error) { return s.ChannelVideos(t.Context(), id, n, 3) }
	}
	checkPage(t, "ChannelVideos", list(chanA, 1), "new", "opened", "backlog")
	checkPage(t, "ChannelVideos page 2", list(chanA, 2), "old")
	checkPage(t, "ChannelVideos of an unknown channel", list("UCnope", 1))
}

func TestDetails(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("v1", day)), store.Subscribed)

	checkNeeds := func(when string, want bool) {
		t.Helper()

		got, err := s.NeedsDetails(t.Context(), chanA)
		if err != nil {
			t.Fatalf("NeedsDetails() %s error = %v", when, err)
		}

		if got != want {
			t.Errorf("NeedsDetails() %s = %t, want %t", when, got, want)
		}
	}
	record := func(d *feed.Details) {
		t.Helper()

		if err := s.RecordDetails(t.Context(), d); err != nil {
			t.Fatalf("RecordDetails() error = %v", err)
		}
	}

	checkNeeds("for a new channel", true)
	record(&feed.Details{ChannelID: chanA, Picture: "https://example.com/a.jpg", Lengths: map[string]time.Duration{
		"v1": 90 * time.Second, "unknown": time.Hour,
	}})
	checkNeeds("after RecordDetails", false)

	v, err := s.Video(t.Context(), "v1")
	if err != nil {
		t.Fatal(err)
	}

	if v.Length != 90*time.Second || v.ChannelPicture != "https://example.com/a.jpg" {
		t.Errorf("Video() = %+v, want the recorded length and picture", v)
	}

	recordFetch(t, s, newFeed(chanA, "A", video("v2", time.Hour), video("v1", day)))
	checkNeeds("after a new video", true)
	record(&feed.Details{ChannelID: chanA, Lengths: map[string]time.Duration{"v2": time.Minute}})
	checkNeeds("after its length is recorded", false)

	c, err := s.Channel(t.Context(), chanA)
	if err != nil {
		t.Fatal(err)
	}

	if c.Picture != "https://example.com/a.jpg" || c.Unseen != 1 {
		t.Errorf("Channel() = %+v, want the first picture and 1 unseen video", c)
	}
}

func TestSetTier(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A"), store.Followed)
	recordFetch(t, s, newFeed(chanA, "A", video("new", day), video("old", 30*day)))

	setTier(t, s, chanA, store.Subscribed)
	checkFollowed(t, s)
	checkSubscribed(t, s, "new", "old")

	setTier(t, s, chanA, store.Followed)
	checkSubscribed(t, s)
	checkFollowed(t, s, "new", "old")

	if err := s.SetTier(t.Context(), chanA, "favourite"); err == nil {
		t.Error("SetTier() with an invalid tier succeeded, want error")
	}
}

func removeChannel(t *testing.T, s *store.Store, id string) {
	t.Helper()

	if err := s.RemoveChannel(t.Context(), id); err != nil {
		t.Fatalf("RemoveChannel(%s) error = %v", id, err)
	}
}

func TestRemoveChannel(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("a1", day)), store.Subscribed)
	addChannel(t, s, newFeed(chanB, "B", video("b1", day)), store.Subscribed)
	markSeen(t, s, "a1")
	removeChannel(t, s, chanA)

	if _, err := s.Channel(t.Context(), chanA); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Channel() of a removed channel error = %v, want ErrNotFound", err)
	}

	if _, err := s.Video(t.Context(), "a1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Video() of a removed channel's video error = %v, want ErrNotFound", err)
	}

	if err := s.RecordFetch(t.Context(), newFeed(chanA, "A")); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("RecordFetch() of a removed channel error = %v, want ErrNotFound", err)
	}

	for name, mark := range map[string]func(context.Context, string) error{"MarkSeen": s.MarkSeen, "MarkUnseen": s.MarkUnseen} {
		if err := mark(t.Context(), "a1"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s() of a removed channel's video error = %v, want ErrNotFound", name, err)
		}
	}

	channels, err := s.Channels(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(channels) != 1 || channels[0].ID != chanB {
		t.Errorf("Channels() = %+v, want only B", channels)
	}

	checkHistory(t, s)

	addChannel(t, s, newFeed(chanA, "A"), store.Subscribed)

	if _, err := s.Video(t.Context(), "a1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("after adding the channel again, Video() of its old video error = %v, want ErrNotFound", err)
	}
}

func TestRestoreChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A"), store.Followed)
		recordFetch(t, s, newFeed(chanA, "A", video("seen", day), video("unseen", 2*day)))
		markSeen(t, s, "seen")
		removeChannel(t, s, chanA)
		time.Sleep(day)

		if _, err := s.Cleanup(t.Context()); err != nil {
			t.Fatal(err)
		}

		if c, err := s.RemovedChannel(t.Context(), chanA); err != nil || c.Name != "A" {
			t.Errorf("RemovedChannel() = %+v, %v, want A", c, err)
		}

		if err := s.RestoreChannel(t.Context(), chanA); err != nil {
			t.Fatalf("RestoreChannel() error = %v", err)
		}

		checkFollowed(t, s, "unseen")
		checkHistory(t, s, "seen")

		removeChannel(t, s, chanA)
		time.Sleep(3 * day)

		if _, err := s.Cleanup(t.Context()); err != nil {
			t.Fatal(err)
		}

		if err := s.RestoreChannel(t.Context(), chanA); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("RestoreChannel() after Cleanup() error = %v, want ErrNotFound", err)
		}
	})
}

func TestCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A", video("backlog-gone", day), video("backlog-listed", day)), store.Followed)
		recordFetch(t, s, newFeed(chanA, "A", video("backlog-listed", day), video("watched-gone", day), video("unseen-gone", day)))
		markSeen(t, s, "watched-gone")
		recordFetch(t, s, newFeed(chanA, "A", video("backlog-listed", day)))
		time.Sleep(2 * day)

		if n, err := s.Cleanup(t.Context()); err != nil || n != 0 {
			t.Errorf("Cleanup() after 48 hours = %d, %v, want nothing deleted yet", n, err)
		}

		time.Sleep(time.Second)

		if n, err := s.Cleanup(t.Context()); err != nil || n != 1 {
			t.Errorf("Cleanup() after more than 48 hours = %d, %v, want 1", n, err)
		}

		checkPage(t, "ChannelVideos", func() (store.Page, error) { return s.ChannelVideos(t.Context(), chanA, 1, 100) },
			"backlog-listed", "unseen-gone", "watched-gone")
	})
}
