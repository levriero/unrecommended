package main

import (
	"slices"
	"testing"
)

func TestLoadConfigAllowedHosts(t *testing.T) {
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
		cfg, err := loadConfig(false, func(name string) string {
			return map[string]string{"UNRECOMMENDED_ALLOWED_HOSTS": tt.env}[name]
		})
		if (err != nil) != tt.wantErr || !slices.Equal(cfg.allowedHosts, tt.want) {
			t.Errorf("with allowed hosts %q, loadConfig() = %q, %v, want %q, error %t", tt.env, cfg.allowedHosts, err, tt.want, tt.wantErr)
		}
	}
}

func TestLoadConfigDevKeepsInstancesApart(t *testing.T) {
	none := func(string) string { return "" }

	normal, err := loadConfig(false, none)
	if err != nil {
		t.Fatal(err)
	}

	dev, err := loadConfig(true, none)
	if err != nil {
		t.Fatal(err)
	}

	if dev.addr == normal.addr || dev.dbPath == normal.dbPath {
		t.Errorf("development config %+v shares an address or database with %+v", dev, normal)
	}

	if got, want := normal.healthURL(), "http://127.0.0.1:8080/healthz"; got != want {
		t.Errorf("healthURL() = %q, want %q", got, want)
	}
}
