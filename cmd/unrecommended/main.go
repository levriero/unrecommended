// Command unrecommended serves new videos from selected YouTube channels.
// UNRECOMMENDED_ADDR defaults to 127.0.0.1:8080 and UNRECOMMENDED_DB to unrecommended.db.
//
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
	"sync"
	"syscall"
	"time"

	"github.com/levriero/unrecommended/internal/channels"
	"github.com/levriero/unrecommended/internal/store"
	"github.com/levriero/unrecommended/internal/web"
	"github.com/levriero/unrecommended/internal/youtube"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "check that the running instance can read its database, and exit")

	flag.Parse()

	cfg, err := loadConfig()
	if err == nil {
		if *healthcheck {
			err = checkHealth(cfg.healthURL)
		} else {
			err = run(cfg)
		}
	}

	if err != nil {
		slog.Error("exiting", "err", err)
		os.Exit(1)
	}
}

func checkHealth(url string) error {
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}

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

func run(cfg config) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.dbPath)
	if err != nil {
		return err
	}
	defer func() {
		if err := st.Close(); err != nil {
			slog.Error("closing store", "err", err)
		}
	}()

	manager := &channels.Manager{Store: st, YouTube: &youtube.Client{}}

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.addr)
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
			AllowedHosts: cfg.allowedHosts,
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
	slog.Info("listening", "addr", ln.Addr().String(), "db", cfg.dbPath, "allowed_hosts", cfg.allowedHosts)

	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		stop()
		return err
	}

	return nil
}
