package main

import (
	"bytes"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/levriero/unrecommended/internal/store"
)

func TestCheckHealth(t *testing.T) {
	for _, tt := range []struct {
		name    string
		status  int
		wantErr bool
	}{
		{"ok", http.StatusOK, false},
		{"server error", http.StatusInternalServerError, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()

			if err := checkHealth(srv.URL); (err != nil) != tt.wantErr {
				t.Errorf("checkHealth() with status %d error = %v, want error %t", tt.status, err, tt.wantErr)
			}
		})
	}
}

func TestCheckHealthFailsWithNothingListening(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()

	if err := checkHealth(url); err == nil {
		t.Error("checkHealth() with nothing listening error = nil, want an error")
	}
}

func TestResetPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")

	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	})

	code, err := st.NewSetupCode(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if err := st.SetPassword(t.Context(), code, "old"); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := resetPassword(t.Context(), &out, path); err != nil {
		t.Fatalf("resetPassword() error = %v", err)
	}

	printed := regexp.MustCompile(`[A-Z2-7]{4}-[A-Z2-7]{4}`).FindString(out.String())
	if err := st.SetPassword(t.Context(), printed, "new"); err != nil {
		t.Errorf("setting a password with the code from %q: %v", &out, err)
	}
}

func TestResetPasswordNeedsDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")

	if err := resetPassword(t.Context(), &bytes.Buffer{}, path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("resetPassword() without a database error = %v, want fs.ErrNotExist", err)
	}

	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("resetPassword() created a database: %v", err)
	}
}
