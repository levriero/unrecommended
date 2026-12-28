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

	for _, tt := range []struct {
		addr, db             string
		wantAddr, wantDB     string
		wantHealth, wantFail string
	}{
		{"", "", ":8080", "unrecommended.db", "http://127.0.0.1:8080/healthz", ""},
		{":8081", "/data/other.db", ":8081", "/data/other.db", "http://127.0.0.1:8081/healthz", ""},
		{"0.0.0.0:80", "", "0.0.0.0:80", "unrecommended.db", "http://127.0.0.1:80/healthz", ""},
		{"[::]:8080", "", "[::]:8080", "unrecommended.db", "http://127.0.0.1:8080/healthz", ""},
		{"[::1]:8080", "", "[::1]:8080", "unrecommended.db", "http://[::1]:8080/healthz", ""},
		{"192.168.1.10:8080", "", "192.168.1.10:8080", "unrecommended.db", "http://192.168.1.10:8080/healthz", ""},
		{"[fe80::1%eth0]:8080", "", "[fe80::1%eth0]:8080", "unrecommended.db", "http://[fe80::1%25eth0]:8080/healthz", ""},
		{"localhost:8080", "", "localhost:8080", "unrecommended.db", "http://localhost:8080/healthz", ""},
		{addr: "8080", wantFail: "missing port"},
		{addr: "http://localhost:8080", wantFail: "too many colons"},
		{addr: "unrecommended.lan:8080", wantFail: "IP address or localhost"},
		{addr: "localhost:", wantFail: "1 to 65535"},
		{addr: ":http", wantFail: "1 to 65535"},
		{addr: ":0", wantFail: "1 to 65535"},
		{addr: ":65536", wantFail: "1 to 65535"},
	} {
		t.Setenv("UNRECOMMENDED_ADDR", tt.addr)
		t.Setenv("UNRECOMMENDED_DB", tt.db)

		cfg, err := loadConfig()
		if tt.wantFail != "" {
			if err == nil || !strings.Contains(err.Error(), "UNRECOMMENDED_ADDR") || !strings.Contains(err.Error(), tt.wantFail) {
				t.Errorf("with address %q, loadConfig() error = %v, want one naming UNRECOMMENDED_ADDR and %q", tt.addr, err, tt.wantFail)
			}

			continue
		}

		if err != nil || cfg.addr != tt.wantAddr || cfg.dbPath != tt.wantDB {
			t.Errorf("with address %q and database %q, loadConfig() = %+v, %v, want %q and %q", tt.addr, tt.db, cfg, err, tt.wantAddr, tt.wantDB)
			continue
		}

		if got, err := cfg.healthURL(); err != nil || got != tt.wantHealth {
			t.Errorf("with address %q, healthURL() = %q, %v, want %q", tt.addr, got, err, tt.wantHealth)
		}
	}
}
