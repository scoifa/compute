package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/scoifa/compute/internal/api"
	"github.com/scoifa/compute/internal/store"
	"github.com/scoifa/compute/internal/worker"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("coordinator stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("listen", "127.0.0.1:8443", "HTTPS address")
	dbPath := flag.String("db", "compute.db", "SQLite file in a private directory")
	admin := flag.String("admin-token", "", "administrator credential file")
	cert := flag.String("cert", "", "TLS certificate chain")
	key := flag.String("key", "", "TLS private key file")
	lease := flag.Duration("lease", 10*time.Second, "lease duration, 2–30s")
	android := flag.Bool("experimental-android-arm64", false, "allow single-slot native Android ARM64 workers in a disposable prototype")
	flag.Parse()
	if flag.NArg() != 0 || *admin == "" || *cert == "" || *key == "" {
		return fmt.Errorf("--admin-token, --cert and --key are required")
	}
	token, err := api.Token(*admin)
	if err != nil {
		return err
	}
	worker.RestrictUmask()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var options []store.Option
	if *android {
		options = append(options, store.WithExperimentalAndroidARM64())
	}
	db, err := store.Open(ctx, *dbPath, *lease, options...)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Expire(ctx); err != nil {
		return err
	}
	srv := &http.Server{Addr: *addr, Handler: api.Serve(db, token, slog.Default()),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 8 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 8192,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}, ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug)}
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	bounded := api.Limit(listener, 48)
	defer bounded.Close()
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(bounded, *cert, *key) }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	slog.Info("coordinator listening with TLS", "address", *addr)
	for {
		select {
		case err := <-done:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		case <-ticker.C:
			call, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := db.Expire(call)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("lease sweep failed")
			}
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := srv.Shutdown(shutdown)
			cancel()
			if err != nil {
				_ = srv.Close()
			}
			return err
		}
	}
}
