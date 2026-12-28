package store_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/levriero/unrecommended/internal/store"
)

func newSetupCode(t *testing.T, s *store.Store) string {
	t.Helper()

	code, err := s.NewSetupCode(t.Context())
	if err != nil || code == "" {
		t.Fatalf("NewSetupCode() = %q, %v, want a code", code, err)
	}

	return code
}

func setPassword(t *testing.T, s *store.Store, hash string) {
	t.Helper()

	if err := s.SetPassword(t.Context(), newSetupCode(t, s), hash); err != nil {
		t.Fatalf("SetPassword() error = %v", err)
	}
}

func createSession(t *testing.T, s *store.Store, hash string) string {
	t.Helper()

	token, err := s.CreateSession(t.Context(), hash)
	if err != nil || token == "" {
		t.Fatalf("CreateSession() = %q, %v, want a token", token, err)
	}

	return token
}

func checkSession(t *testing.T, s *store.Store, when, token string, want bool) {
	t.Helper()

	if got, err := s.UseSession(t.Context(), token); err != nil || got != want {
		t.Errorf("%s, UseSession() = %t, %v, want %t", when, got, err, want)
	}
}

func TestSetPassword(t *testing.T) {
	s := openStore(t)

	if _, err := s.PasswordHash(t.Context()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("PasswordHash() without a password error = %v, want ErrNotFound", err)
	}

	if err := s.SetPassword(t.Context(), "", "hash"); !errors.Is(err, store.ErrSetupCode) {
		t.Errorf("SetPassword() before there is a code error = %v, want ErrSetupCode", err)
	}

	replaced, code := newSetupCode(t, s), newSetupCode(t, s)
	for _, wrong := range []string{"", "ABCDEFGH", replaced} {
		if err := s.CheckSetupCode(t.Context(), wrong); !errors.Is(err, store.ErrSetupCode) {
			t.Errorf("CheckSetupCode(%q) error = %v, want ErrSetupCode", wrong, err)
		}

		if err := s.SetPassword(t.Context(), wrong, "hash"); !errors.Is(err, store.ErrSetupCode) {
			t.Errorf("SetPassword() with code %q error = %v, want ErrSetupCode", wrong, err)
		}
	}

	typed := " " + strings.ToLower(code[:4]) + "-" + code[4:] + "\n"
	if err := s.CheckSetupCode(t.Context(), typed); err != nil {
		t.Errorf("CheckSetupCode(%q) error = %v", typed, err)
	}

	if err := s.SetPassword(t.Context(), typed, "hash"); err != nil {
		t.Fatalf("SetPassword() with code %q error = %v", typed, err)
	}

	if err := s.SetPassword(t.Context(), code, "other"); !errors.Is(err, store.ErrSetupCode) {
		t.Errorf("SetPassword() with a used code error = %v, want ErrSetupCode", err)
	}

	if code, err := s.NewSetupCode(t.Context()); err != nil || code != "" {
		t.Errorf("NewSetupCode() with a password = %q, %v, want no code", code, err)
	}

	if hash, err := s.PasswordHash(t.Context()); err != nil || hash != "hash" {
		t.Errorf("PasswordHash() = %q, %v, want the first hash", hash, err)
	}
}

func TestResetPassword(t *testing.T) {
	s := openStore(t)
	setPassword(t, s, "old")
	token := createSession(t, s, "old")

	code, err := s.ResetPassword(t.Context())
	if err != nil {
		t.Fatalf("ResetPassword() error = %v", err)
	}

	checkSession(t, s, "after a reset", token, false)

	if _, err := s.PasswordHash(t.Context()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("PasswordHash() after a reset error = %v, want ErrNotFound", err)
	}

	if _, err := s.CreateSession(t.Context(), "old"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CreateSession() with the old password after a reset error = %v, want ErrNotFound", err)
	}

	if err := s.SetPassword(t.Context(), code, "new"); err != nil {
		t.Fatalf("SetPassword() with the code from a reset error = %v", err)
	}

	if _, err := s.CreateSession(t.Context(), "old"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("CreateSession() with the old password after setting a new one error = %v, want ErrNotFound", err)
	}

	checkSession(t, s, "with the new password", createSession(t, s, "new"), true)
}

func TestSessionsAreSeparate(t *testing.T) {
	s := openStore(t)
	setPassword(t, s, "hash")

	first, second := createSession(t, s, "hash"), createSession(t, s, "hash")

	checkSession(t, s, "with an unknown token", "nope", false)
	checkSession(t, s, "with an empty token", "", false)

	for range 2 {
		if err := s.DeleteSession(t.Context(), first); err != nil {
			t.Fatalf("DeleteSession() error = %v", err)
		}
	}

	checkSession(t, s, "after sign-out", first, false)
	checkSession(t, s, "after another session's sign-out", second, true)
}

func TestSessionExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		setPassword(t, s, "hash")
		used, unused := createSession(t, s, "hash"), createSession(t, s, "hash")

		time.Sleep(89 * day)
		checkSession(t, s, "after 89 days", used, true)
		time.Sleep(day)
		checkSession(t, s, "after 90 unused days", unused, false)
		checkSession(t, s, "a day after its last use", used, true)
		time.Sleep(90 * day)
		checkSession(t, s, "90 days after its last use", used, false)
	})
}

func TestSessionRecordsUseDaily(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := openStore(t)
		setPassword(t, s, "hash")
		sameDay, nextDay := createSession(t, s, "hash"), createSession(t, s, "hash")

		time.Sleep(23 * time.Hour)
		checkSession(t, s, "after 23 hours", sameDay, true)
		time.Sleep(time.Hour)
		checkSession(t, s, "after a day", nextDay, true)
		time.Sleep(89 * day)
		checkSession(t, s, "90 days after sign-in, with a use on the first day", sameDay, false)
		checkSession(t, s, "89 days after a recorded use", nextDay, true)
	})
}

func TestCleanupDeletesExpiredSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "test.db")

		s, err := store.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}

		setPassword(t, s, "hash")
		createSession(t, s, "hash")
		time.Sleep(day)

		current := createSession(t, s, "hash")

		time.Sleep(89 * day)

		if _, err := s.Cleanup(t.Context()); err != nil {
			t.Fatal(err)
		}

		checkSession(t, s, "after Cleanup()", current, true)

		if err := s.Close(); err != nil {
			t.Fatal(err)
		}

		if _, rows := describe(t, path); rows["session"] != 1 {
			t.Errorf("after Cleanup(), the database has %d sessions, want 1", rows["session"])
		}
	})
}

func TestInstanceID(t *testing.T) {
	id := func(path string) string {
		t.Helper()

		s, err := store.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}

		defer func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		}()

		id, err := s.InstanceID(t.Context())
		if err != nil || id == "" {
			t.Fatalf("InstanceID() = %q, %v, want an ID", id, err)
		}

		return id
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "a.db")
	first := id(path)
	if again := id(path); first != again {
		t.Errorf("InstanceID() changed from %q to %q after reopening the database", first, again)
	}

	if first == id(filepath.Join(dir, "b.db")) {
		t.Error("InstanceID() is the same for two databases")
	}
}
