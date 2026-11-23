package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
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
