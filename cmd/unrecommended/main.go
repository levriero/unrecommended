// Command unrecommended serves a home page of new videos from chosen YouTube
// channels on port 8080, keeping its state in unrecommended.db in the working
// directory. It refreshes the channels' feeds when it starts and every 30
// minutes after that.
//
// Usage:
//
//	unrecommended [-dev] [-healthcheck]
//
// The -dev flag runs a development instance that can run alongside the normal
// one: it serves on port 8081, keeps its state in unrecommended-dev.db, and
// leaves unseen every video already in a new channel's feed that could appear
// on the home page, so the home page fills straight away.
//
// The -healthcheck flag requests the home page of the instance already running
// on this machine and exits with status 1 if it does not answer 200 OK. The
// container image has no shell or HTTP client, so container health checks run
// this instead.
//
// The app answers requests for IP addresses, "localhost" and names ending in
// ".localhost". To use it through another host name, such as
// "unrecommended.lan", list the name in UNRECOMMENDED_ALLOWED_HOSTS, separated
// by commas from any others. The app replies 400 Bad Request to requests for
// any other host, which blocks DNS rebinding.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/levriero/unrecommended/internal/channelurl"
	"github.com/levriero/unrecommended/internal/feed"
	"github.com/levriero/unrecommended/internal/refresh"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/web"
)

func main() {
	dev := flag.Bool("dev", false,
		"run a development instance on :8081 with unrecommended-dev.db, adding channels with all their videos unseen")
	healthcheck := flag.Bool("healthcheck", false, "check that the running instance answers its home page, and exit")

	flag.Parse()

	var err error
	if *healthcheck {
		url := "http://127.0.0.1:8080/"
		if *dev {
			url = "http://127.0.0.1:8081/"
		}

		err = checkHealth(url)
	} else {
		err = run(*dev)
	}

	if err != nil {
		slog.Error("exiting", "err", err)
		os.Exit(1)
	}
}

func checkHealth(url string) error {
	client := &http.Client{Timeout: 5 * time.Second}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}

	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check: %s", resp.Status)
	}

	return nil
}

func run(dev bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	addr, dbPath := ":8080", "unrecommended.db"
	if dev {
		addr, dbPath = ":8081", "unrecommended-dev.db"
	}

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() {
		if err := st.Close(); err != nil {
			slog.Error("closing store", "err", err)
		}
	}()

	feeds := &feed.Client{}

	var allowedHosts []string

	for h := range strings.SplitSeq(os.Getenv("UNRECOMMENDED_ALLOWED_HOSTS"), ",") {
		if h = strings.TrimSpace(h); h != "" {
			allowedHosts = append(allowedHosts, h)
		}
	}

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}

	var wg sync.WaitGroup
	defer wg.Wait()

	wg.Go(func() { (&refresh.Refresher{Store: st, Feeds: feeds}).Run(ctx) })

	srv := &http.Server{
		Handler: (&web.Server{
			Store:        st,
			Feeds:        feeds,
			Resolver:     &channelurl.Resolver{},
			AllowedHosts: allowedHosts,
			Dev:          dev,
		}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	wg.Go(func() {
		<-ctx.Done()
		// Adding a channel waits for Fetch, which retries a failing feed, so
		// give requests in progress up to a minute to finish.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()

		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("shutting down HTTP server", "err", err)
		}
	})
	slog.Info("listening", "addr", ln.Addr().String(), "db", dbPath, "allowed_hosts", allowedHosts, "dev", dev)

	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		stop()
		return err
	}

	return nil
}
