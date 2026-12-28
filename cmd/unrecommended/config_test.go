package main

import (
	"slices"
	"strings"
	"testing"
)

func TestLoadConfigAllowedHosts(t *testing.T) {
	t.Setenv("UNRECOMMENDED_ADDR", "")

	for _, tt := range []struct {
		env     string
		want    []string
		wantErr bool
	}{
		{"", nil, false},
		{"unrecommended.lan", []string{"unrecommended.lan"}, false},
		{" unrecommended.lan, ,tv.lan,", []string{"unrecommended.lan", "tv.lan"}, false},
		{"192.168.1.10,::1,[::1],fe80::1%eth0", []string{"192.168.1.10", "::1", "[::1]", "fe80::1%eth0"}, false},
		{"[::1]:8080", nil, true},
		{"unrecommended.lan/app", nil, true},
		{"tv.lan,unrecommended.lan:8080", nil, true},
		{"https://unrecommended.lan", nil, true},
		{"*.lan", nil, true},
	} {
		t.Setenv("UNRECOMMENDED_ALLOWED_HOSTS", tt.env)
		cfg, err := loadConfig()
		if (err != nil) != tt.wantErr || !slices.Equal(cfg.allowedHosts, tt.want) {
			t.Errorf("with allowed hosts %q, loadConfig() = %q, %v, want %q, error %t", tt.env, cfg.allowedHosts, err, tt.want, tt.wantErr)
		}
	}
}

func TestLoadConfigAddrAndDB(t *testing.T) {
	t.Setenv("UNRECOMMENDED_ALLOWED_HOSTS", "")

	for _, tt := range []struct{ addr, db, wantAddr, wantDB, wantHealth string }{
		{"", "", "127.0.0.1:8080", "unrecommended.db", "http://127.0.0.1:8080/healthz"},
		{":8081", "/data/other.db", ":8081", "/data/other.db", "http://127.0.0.1:8081/healthz"},
	} {
		t.Setenv("UNRECOMMENDED_ADDR", tt.addr)
		t.Setenv("UNRECOMMENDED_DB", tt.db)

		cfg, err := loadConfig()
		if err != nil || cfg.addr != tt.wantAddr || cfg.dbPath != tt.wantDB || cfg.healthURL != tt.wantHealth {
			t.Errorf("loadConfig() = %+v, %v, want %q, %q, %q", cfg, err, tt.wantAddr, tt.wantDB, tt.wantHealth)
		}
	}
}

func TestHealthCheckURL(t *testing.T) {
	for _, tt := range []struct{ addr, want string }{
		{"0.0.0.0:80", "http://127.0.0.1:80/healthz"},
		{"[::]:8080", "http://127.0.0.1:8080/healthz"},
		{"[::1]:8080", "http://[::1]:8080/healthz"},
		{"192.168.1.10:8080", "http://192.168.1.10:8080/healthz"},
		{"[fe80::1%eth0]:8080", "http://[fe80::1%25eth0]:8080/healthz"},
		{"localhost:8080", "http://localhost:8080/healthz"},
	} {
		if got, err := healthCheckURL(tt.addr); err != nil || got != tt.want {
			t.Errorf("healthCheckURL(%q) = %q, %v, want %q", tt.addr, got, err, tt.want)
		}
	}
}

func TestLoadConfigRejectsInvalidAddr(t *testing.T) {
	t.Setenv("UNRECOMMENDED_ALLOWED_HOSTS", "")

	for _, tt := range []struct{ addr, want string }{
		{"8080", "missing port"},
		{"http://localhost:8080", "too many colons"},
		{"unrecommended.lan:8080", "IP address or localhost"},
		{"localhost:", "1 to 65535"},
		{":http", "1 to 65535"},
		{":0", "1 to 65535"},
		{":65536", "1 to 65535"},
	} {
		t.Setenv("UNRECOMMENDED_ADDR", tt.addr)
		if _, err := loadConfig(); err == nil || !strings.HasPrefix(err.Error(), "UNRECOMMENDED_ADDR: ") || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("loadConfig() with %q: got %v, want UNRECOMMENDED_ADDR error containing %q", tt.addr, err, tt.want)
		}
	}
}
