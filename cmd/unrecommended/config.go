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
	dbPath       string
	allowedHosts []string
}

func loadConfig() (config, error) {
	const (
		addr  = "UNRECOMMENDED_ADDR"
		hosts = "UNRECOMMENDED_ALLOWED_HOSTS"
	)

	cfg := config{
		addr:   cmp.Or(os.Getenv(addr), ":8080"),
		dbPath: cmp.Or(os.Getenv("UNRECOMMENDED_DB"), "unrecommended.db"),
	}

	if err := checkAddr(cfg.addr); err != nil {
		return config{}, fmt.Errorf("%s: %w", addr, err)
	}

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

func checkAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}

	if host != "" && host != "localhost" && !isAddr(host) {
		return fmt.Errorf("%q isn't an IP address or localhost", host)
	}

	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return errors.New("the port must be a number from 1 to 65535")
	}

	return nil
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

func (c config) healthURL() (string, error) {
	host, port, err := net.SplitHostPort(c.addr)
	if err != nil {
		return "", err
	}

	if ip, err := netip.ParseAddr(host); host == "" || err == nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}

	u := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: "/healthz"}

	return u.String(), nil
}
