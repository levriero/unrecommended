package main

import (
	"fmt"
	"net/netip"
	"strings"
)

type config struct {
	dev          bool
	addr         string
	dbPath       string
	allowedHosts []string
}

func loadConfig(dev bool, getenv func(string) string) (config, error) {
	cfg := config{addr: ":8080", dbPath: "unrecommended.db"}
	if dev {
		cfg = config{dev: true, addr: ":8081", dbPath: "unrecommended-dev.db"}
	}

	const hosts = "UNRECOMMENDED_ALLOWED_HOSTS"

	for h := range strings.SplitSeq(getenv(hosts), ",") {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}

		if !isAddr(h) && strings.ContainsAny(h, ":/*") {
			return config{}, fmt.Errorf("%s: %q isn't a host name: leave out any scheme, port, path or wildcard", hosts, h)
		}

		cfg.allowedHosts = append(cfg.allowedHosts, h)
	}

	return cfg, nil
}

func isAddr(host string) bool {
	if inner, ok := strings.CutPrefix(host, "["); ok {
		host, ok = strings.CutSuffix(inner, "]")
		if !ok {
			return false
		}
	}

	_, err := netip.ParseAddr(host)

	return err == nil
}

func (c config) healthURL() string { return "http://127.0.0.1" + c.addr + "/healthz" }
