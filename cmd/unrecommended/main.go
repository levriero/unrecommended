// Command unrecommended serves new videos from selected YouTube channels at
// http://localhost:8080. It stores subscriptions and viewing history in
// unrecommended.db in the working directory.
//
// With -dev, the server uses port 8081 and a separate database.
// With -healthcheck, the command exits with status 1 unless the local
// server returns HTTP 200 for /healthz.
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

	"github.com/levriero/unrecommended/internal/channels"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/web"
	"github.com/levriero/unrecommended/internal/youtube"
)

func main() {
	dev := flag.Bool("dev", false,
		"run a development instance on :8081 with unrecommended-dev.db, adding channels with all their videos unseen")
	healthcheck := flag.Bool("healthcheck", false, "check that the running instance can read its database, and exit")

	flag.Parse()

	var err error
	if *healthcheck {
		url := "http://127.0.0.1:8080/healthz"
		if *dev {
			url = "http://127.0.0.1:8081/healthz"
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

	manager := &channels.Manager{Store: st, YouTube: &youtube.Client{}, AllUnseen: dev}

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

	wg.Go(func() { manager.Run(ctx) })

	srv := &http.Server{
		Handler: (&web.Server{
			Store:        st,
			Channels:     manager,
			AllowedHosts: allowedHosts,
		}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	wg.Go(func() {
		<-ctx.Done()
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
