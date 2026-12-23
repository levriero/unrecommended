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

func checkVideos(t *testing.T, name string, list func() ([]store.Video, error), want ...string) {
	t.Helper()

	got, err := list()
	if err != nil {
		t.Fatalf("%s() error = %v", name, err)
	}

	if want == nil {
		want = []string{}
	}

	if !slices.Equal(ids(got), want) {
		t.Errorf("%s() = %q, want %q", name, ids(got), want)
	}
}

func checkSubscriptions(t *testing.T, s *store.Store, want ...string) {
	t.Helper()
	checkVideos(t, "Subscriptions", func() ([]store.Video, error) { return s.Subscriptions(t.Context()) }, want...)
}

func checkFollowing(t *testing.T, s *store.Store, want ...string) {
	t.Helper()
	checkVideos(t, "Following", func() ([]store.Video, error) { return s.Following(t.Context()) }, want...)
}

func checkRecentlySeen(t *testing.T, s *store.Store, want ...string) {
	t.Helper()
	checkVideos(t, "RecentlySeen", func() ([]store.Video, error) { return s.RecentlySeen(t.Context()) }, want...)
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

		checkSubscriptions(t, s)
		checkRecentlySeen(t, s)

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

		checkSubscriptions(t, s, "a1", "a2", "a3")
		checkRecentlySeen(t, s)

		v, err := s.Video(t.Context(), "a4")
		if err != nil {
			t.Fatalf("Video() error = %v", err)
		}

		if !v.SeenByStore {
			t.Errorf("Video(a4).SeenByStore = false, want true")
		}
	})
}

func TestAddChannelFollowedLeavesOnlyRecentUnseen(t *testing.T) {
	s := openStore(t)

	_, err := s.AddChannel(t.Context(), newFeed(chanA, "A",
		video("new", day), video("old", store.FollowWindow+day), video("older", store.FollowWindow+2*day)), store.Followed, 3)
	if err != nil {
		t.Fatalf("AddChannel() error = %v", err)
	}

	checkFollowing(t, s, "new")

	for id, wantSeen := range map[string]bool{"new": false, "old": true, "older": true} {
		v, err := s.Video(t.Context(), id)
		if err != nil {
			t.Fatalf("Video(%s) error = %v", id, err)
		}

		if seen := v.SeenByStore; seen != wantSeen {
			t.Errorf("Video(%s).SeenByStore = %t, want %t", id, seen, wantSeen)
		}
	}
}

func TestAddChannelAllUnseen(t *testing.T) {
	s := openStore(t)

	f := newFeed(chanA, "A", video("a1", day), video("a2", 2*day))
	if _, err := s.AddChannel(t.Context(), f, store.Subscribed, len(f.Videos)); err != nil {
		t.Fatalf("AddChannel() error = %v", err)
	}

	checkSubscriptions(t, s, "a1", "a2")
	checkRecentlySeen(t, s)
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
		"Channel":       func() error { _, err := s.Channel(ctx, chanA); return err },
		"Video":         func() error { _, err := s.Video(ctx, "nope"); return err },
		"SetTier":       func() error { return s.SetTier(ctx, chanA, store.Followed) },
		"Remove":        func() error { return s.RemoveChannel(ctx, chanA) },
		"RecordFetch":   func() error { return s.RecordFetch(ctx, newFeed(chanA, "A")) },
		"NeedsDetails":  func() error { _, err := s.NeedsDetails(ctx, chanA); return err },
		"RecordDetails": func() error { return s.RecordDetails(ctx, &feed.Details{ChannelID: chanA}) },
		"RecordFetchError": func() error {
			return s.RecordFetchError(ctx, chanA, errors.New("boom"))
		},
		"MarkSeen":   func() error { return s.MarkSeen(ctx, "nope") },
		"Dismiss":    func() error { return s.Dismiss(ctx, "nope") },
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

		checkSubscriptions(t, s, "a2", "b1", "a1")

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
		addChannel(t, s, newFeed(chanA, "A"), store.Subscribed)
		watched := video("watched", 4*day)
		later := video("later", 3*day)
		between := video("between", 2*day)
		latest := video("latest", day)

		recordFetch(t, s, newFeed(chanA, "A", watched))
		markSeen(t, s, "watched")
		recordFetch(t, s, newFeed(chanA, "A", latest, later))
		time.Sleep(3 * day)

		if _, err := s.Cleanup(t.Context()); err != nil {
			t.Fatal(err)
		}

		if _, err := s.Video(t.Context(), "watched"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("after Cleanup(), Video(watched) error = %v, want ErrNotFound", err)
		}

		recordFetch(t, s, newFeed(chanA, "A", latest, between, later, watched))
		checkSubscriptions(t, s, "latest", "between", "later")
		checkRecentlySeen(t, s)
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

func TestFollowing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A"), store.Followed)
		addChannel(t, s, newFeed(chanB, "B"), store.Subscribed)
		recordFetch(t, s, newFeed(chanA, "A", video("new", day), video("edge", store.FollowWindow), video("old", store.FollowWindow+time.Second)))
		recordFetch(t, s, newFeed(chanB, "B", video("sub", day)))

		checkFollowing(t, s, "new", "edge")
		checkSubscriptions(t, s, "sub")

		markSeen(t, s, "new")
		checkFollowing(t, s, "edge")

		time.Sleep(store.FollowWindow)
		checkFollowing(t, s)
		checkSubscriptions(t, s, "sub")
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
		checkSubscriptions(t, s, "v3")
		checkRecentlySeen(t, s, "v1", "v2")

		if err := s.MarkUnseen(t.Context(), "v2"); err != nil {
			t.Fatalf("MarkUnseen() error = %v", err)
		}

		checkSubscriptions(t, s, "v2", "v3")
		checkRecentlySeen(t, s, "v1")
	})
}

func TestMarkSeenLeavesBacklogSeenByApp(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("backlog", day)), store.Subscribed)

	markSeen(t, s, "backlog")
	checkRecentlySeen(t, s)

	if err := s.MarkUnseen(t.Context(), "backlog"); !errors.Is(err, store.ErrNotAllowed) {
		t.Errorf("MarkUnseen(backlog) after MarkSeen error = %v, want ErrNotAllowed", err)
	}
}

func TestDismiss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A", video("backlog", 2*day)), store.Subscribed)
		recordFetch(t, s, newFeed(chanA, "A", video("v1", day), video("backlog", 2*day)))
		addChannel(t, s, newFeed(chanB, "B"), store.Followed)
		recordFetch(t, s, newFeed(chanB, "B", video("f1", day)))

		if err := s.Dismiss(t.Context(), "v1"); err != nil {
			t.Fatalf("Dismiss(v1) error = %v", err)
		}

		checkSubscriptions(t, s)
		checkRecentlySeen(t, s, "v1")

		dismissed, err := s.Video(t.Context(), "v1")
		if err != nil {
			t.Fatal(err)
		}

		time.Sleep(time.Minute)

		if err := s.Dismiss(t.Context(), "v1"); err != nil {
			t.Errorf("Dismiss(v1) again error = %v, want nil", err)
		}

		if v, err := s.Video(t.Context(), "v1"); err != nil || !v.SeenAt.Equal(dismissed.SeenAt) {
			t.Errorf("after a second Dismiss, SeenAt = %v, %v, want %v unchanged", v.SeenAt, err, dismissed.SeenAt)
		}

		for _, id := range []string{"backlog", "f1"} {
			if err := s.Dismiss(t.Context(), id); !errors.Is(err, store.ErrNotAllowed) {
				t.Errorf("Dismiss(%s) error = %v, want ErrNotAllowed", id, err)
			}
		}

		checkRecentlySeen(t, s, "v1")
		checkFollowing(t, s, "f1")
	})
}

func TestMarkUnseenOnlyUserSeen(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("backlog", 2*day)), store.Subscribed)
	recordFetch(t, s, newFeed(chanA, "A", video("v1", day), video("backlog", 2*day)))

	if err := s.MarkUnseen(t.Context(), "backlog"); !errors.Is(err, store.ErrNotAllowed) {
		t.Errorf("MarkUnseen(backlog) error = %v, want ErrNotAllowed", err)
	}
	if err := s.MarkUnseen(t.Context(), "v1"); err != nil {
		t.Errorf("MarkUnseen(v1) of an unseen video error = %v, want nil", err)
	}

	checkSubscriptions(t, s, "v1")
}

func TestChannelVideos(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("backlog", 3*day)), store.Followed)
	recordFetch(t, s, newFeed(chanA, "A", video("new", day), video("opened", 2*day), video("old", store.FollowWindow+day)))
	addChannel(t, s, newFeed(chanB, "B"), store.Subscribed)
	recordFetch(t, s, newFeed(chanB, "B", video("other", day)))
	markSeen(t, s, "opened")

	list := func(id string) func() ([]store.Video, error) {
		return func() ([]store.Video, error) { return s.ChannelVideos(t.Context(), id) }
	}
	checkVideos(t, "ChannelVideos", list(chanA), "new", "opened", "backlog", "old")
	checkVideos(t, "ChannelVideos of an unknown channel", list("UCnope"))

	videos, err := s.ChannelVideos(t.Context(), chanA)
	if err != nil {
		t.Fatal(err)
	}

	for _, v := range videos {
		if want := v.ID == "backlog" || v.ID == "old"; v.SeenByStore != want {
			t.Errorf("ChannelVideos() video %s has SeenByStore = %t, want %t", v.ID, v.SeenByStore, want)
		}
	}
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

	if c.Picture != "https://example.com/a.jpg" {
		t.Errorf("Channel() = %+v, want the first picture", c)
	}
}

func TestNeedsDetailsWaitsForVideosWithoutLength(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A", video("short", day)), store.Subscribed)

		record := func() {
			t.Helper()

			if err := s.RecordDetails(t.Context(), &feed.Details{ChannelID: chanA, Picture: "https://example.com/a.jpg"}); err != nil {
				t.Fatal(err)
			}
		}
		check := func(when string, want bool) {
			t.Helper()

			if got, err := s.NeedsDetails(t.Context(), chanA); err != nil || got != want {
				t.Errorf("NeedsDetails() %s = %t, %v, want %t", when, got, err, want)
			}
		}

		record()
		time.Sleep(day - time.Second)
		check("less than 24 hours after finding no length", false)

		recordFetch(t, s, newFeed(chanA, "A", video("new", 30*time.Minute), video("short", day)))
		check("after a new video", true)
		record()
		check("after finding no length for a video from half an hour ago", true)
		time.Sleep(30 * time.Minute)
		record()
		check("after finding no length for that one either", false)

		time.Sleep(day)
		check("24 hours later", true)
	})
}

func TestSetTier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "A"), store.Followed)
		recordFetch(t, s, newFeed(chanA, "A", video("new", day), video("old", store.FollowWindow+day)))
		checkFollowing(t, s, "new")

		setTier(t, s, chanA, store.Subscribed)
		checkFollowing(t, s)
		checkSubscriptions(t, s, "new")
		checkRecentlySeen(t, s)

		time.Sleep(store.FollowWindow)
		setTier(t, s, chanA, store.Subscribed)
		checkSubscriptions(t, s, "new")

		setTier(t, s, chanA, store.Followed)
		checkSubscriptions(t, s)
		checkFollowing(t, s)

		if err := s.SetTier(t.Context(), chanA, "favourite"); err == nil {
			t.Error("SetTier() with an invalid tier succeeded, want error")
		}
	})
}

func TestRemoveChannel(t *testing.T) {
	s := openStore(t)
	addChannel(t, s, newFeed(chanA, "A", video("a1", day)), store.Subscribed)
	addChannel(t, s, newFeed(chanB, "B", video("b1", day)), store.Subscribed)

	if err := s.RemoveChannel(t.Context(), chanA); err != nil {
		t.Fatalf("RemoveChannel() error = %v", err)
	}

	if _, err := s.Channel(t.Context(), chanA); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Channel() of a removed channel error = %v, want ErrNotFound", err)
	}
	addChannel(t, s, newFeed(chanA, "A"), store.Subscribed)

	if _, err := s.Video(t.Context(), "a1"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Video() of a removed channel's video error = %v, want ErrNotFound", err)
	}

	if _, err := s.Video(t.Context(), "b1"); err != nil {
		t.Errorf("Video() of another channel's video error = %v", err)
	}
}

func TestCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		addChannel(t, s, newFeed(chanA, "Sub"), store.Subscribed)
		addChannel(t, s, newFeed(chanB, "Fol"), store.Followed)
		recordFetch(t, s, newFeed(chanA, "Sub",
			video("sub-seen-gone", day),
			video("sub-seen-recently-gone", day),
			video("sub-unseen-gone", store.FollowWindow+day),
			video("sub-seen-listed", day),
		))
		recordFetch(t, s, newFeed(chanB, "Fol",
			video("fol-old-gone", store.FollowWindow-day),
			video("fol-new-gone", day),
			video("fol-old-listed", store.FollowWindow-day),
		))
		markSeen(t, s, "sub-seen-gone")
		markSeen(t, s, "sub-seen-listed")

		time.Sleep(2*day + time.Second)
		markSeen(t, s, "sub-seen-recently-gone")
		recordFetch(t, s, newFeed(chanA, "Sub", video("sub-seen-listed", 3*day)))
		recordFetch(t, s, newFeed(chanB, "Fol", video("fol-old-listed", store.FollowWindow+day)))

		n, err := s.Cleanup(t.Context())
		if err != nil {
			t.Fatalf("Cleanup() error = %v", err)
		}

		if n != 2 {
			t.Errorf("Cleanup() deleted %d videos, want 2", n)
		}

		for id, wantKept := range map[string]bool{
			"sub-seen-gone":          false,
			"sub-seen-recently-gone": true,
			"sub-unseen-gone":        true,
			"sub-seen-listed":        true,
			"fol-old-gone":           false,
			"fol-new-gone":           true,
			"fol-old-listed":         true,
		} {
			_, err := s.Video(t.Context(), id)
			if kept := err == nil; kept != wantKept {
				t.Errorf("after Cleanup(), Video(%s) error = %v, want kept = %t", id, err, wantKept)
			}
		}
	})
}
