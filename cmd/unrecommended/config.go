package main

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
)

type config struct {
	addr         string
	healthURL    string
	dbPath       string
	allowedHosts []string
}

func loadConfig() (config, error) {
	const (
		addr  = "UNRECOMMENDED_ADDR"
		hosts = "UNRECOMMENDED_ALLOWED_HOSTS"
	)

	cfg := config{
		addr:   cmp.Or(os.Getenv(addr), "127.0.0.1:8080"),
		dbPath: cmp.Or(os.Getenv("UNRECOMMENDED_DB"), "unrecommended.db"),
	}

	healthURL, err := healthCheckURL(cfg.addr)
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", addr, err)
	}
	cfg.healthURL = healthURL

	for h := range strings.SplitSeq(os.Getenv(hosts), ",") {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}

		if strings.ContainsAny(h, ":/*") && !isAddr(h) {
			return config{}, fmt.Errorf("%s: %q isn't a host name: leave out any scheme, port, path or wildcard", hosts, h)
		}

		cfg.allowedHosts = append(cfg.allowedHosts, h)
	}

	return cfg, nil
}

func healthCheckURL(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}

	ip, err := netip.ParseAddr(host)
	switch {
	case host == "" || ip.IsUnspecified():
		host = "127.0.0.1"
	case host != "localhost" && err != nil:
		return "", fmt.Errorf("%q isn't an IP address or localhost", host)
	}

	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return "", errors.New("the port must be a number from 1 to 65535")
	}

	u := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: "/healthz"}

	return u.String(), nil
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
