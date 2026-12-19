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
	"path/filepath"
	"syscall"
	"time"

	"livemirror/internal/api"
	"livemirror/internal/config"
	"livemirror/internal/fetcher"
	"livemirror/internal/nginxconf"
	"livemirror/internal/notify"
	"livemirror/internal/queue"
	"livemirror/internal/store"
)

func cmdServe(g globals, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	fs.Parse(args)

	cfg, err := config.Load(g.configPath)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "config %s not found, using defaults\n", g.configPath)
	} else if err != nil {
		return err
	}

	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.LogLevel)); err != nil {
		level = slog.LevelInfo
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	for _, d := range []string{filepath.Dir(cfg.DBPath), filepath.Dir(cfg.AdminSocket), filepath.Dir(cfg.NotifySocket)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()

	f := fetcher.New(fetcher.Config{
		UserAgent:      cfg.Download.UserAgent,
		ConnectTimeout: cfg.Download.ConnectTimeout.Duration,
		HeaderTimeout:  cfg.Download.HeaderTimeout.Duration,
		StallTimeout:   cfg.Download.StallTimeout.Duration,
	})
	q := queue.New(queue.Config{
		Workers:           cfg.Queue.Workers,
		MaxAttempts:       cfg.Queue.MaxAttempts,
		NegativeTTL:       cfg.Queue.NegativeTTL.Duration,
		RevalidateWorkers: cfg.Queue.RevalidateWorkers,
		MaxBandwidth:      int64(cfg.Download.MaxBandwidth),
		Disk: queue.DiskConfig{
			MinFree:        int64(cfg.Disk.MinFree),
			MinFreePercent: cfg.Disk.MinFreePercent,
			CheckInterval:  cfg.Disk.CheckInterval.Duration,
			EvictMinAge:    cfg.Disk.EvictMinAge.Duration,
		},
	}, st, f, log)
	if err := q.ReloadMirrors(ctx); err != nil {
		return err
	}

	ngx := nginxconf.Settings{
		SitesDir:     cfg.Nginx.SitesDir,
		BackupDir:    cfg.Nginx.BackupDir,
		KeepBackups:  cfg.Nginx.KeepBackups,
		TestCmd:      cfg.Nginx.TestCmd,
		ReloadCmd:    cfg.Nginx.ReloadCmd,
		Resolver:     cfg.Nginx.Resolver,
		TrustedCA:    cfg.Nginx.TrustedCA,
		LogDir:       cfg.Nginx.LogDir,
		AcmeRoot:     cfg.Nginx.AcmeRoot,
		ListenHTTP:   cfg.Nginx.ListenHTTP,
		ListenHTTPS:  cfg.Nginx.ListenHTTPS,
		NotifySocket: cfg.NotifySocket,
	}
	applier := nginxconf.NewApplier(ngx)

	// The notify socket must exist before nginx serves misses.
	nl, err := notify.Listen(cfg.NotifySocket, cfg.NotifySocketGroup, log)
	if err != nil {
		return fmt.Errorf("notify socket: %w", err)
	}
	go nl.Serve(ctx, q.HandleNotify)

	// Bring nginx in line with the database (no-op when already identical).
	if mirrors, err := st.ListMirrors(ctx); err != nil {
		log.Error("list mirrors", "err", err)
	} else if files, err := nginxconf.RenderAll(ngx, mirrors); err != nil {
		log.Error("render nginx config", "err", err)
	} else if res, err := applier.Apply(ctx, files, false); err != nil {
		log.Error("startup nginx sync failed", "err", err)
	} else if res.Changed {
		log.Info("nginx config synced at startup", "files", res.Files)
	}

	srv := api.New(api.Deps{Store: st, Queue: q, Applier: applier, Nginx: ngx, Version: version, Log: log})
	if st, err := os.Lstat(cfg.AdminSocket); err == nil && st.Mode()&os.ModeSocket != 0 {
		os.Remove(cfg.AdminSocket)
	}
	ln, err := net.Listen("unix", cfg.AdminSocket)
	if err != nil {
		return fmt.Errorf("admin socket: %w", err)
	}
	if err := notify.ShareSocket(cfg.AdminSocket, cfg.AdminSocketGroup, log); err != nil {
		return err
	}
	if fi, err := os.Stat(cfg.AdminSocket); err == nil && fi.Mode().Perm() == 0o666 {
		os.Chmod(cfg.AdminSocket, 0o600) // never leave the admin socket world-writable
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("admin api", "err", err)
		}
	}()

	log.Info("livemirror started", "version", version, "workers", cfg.Queue.Workers,
		"notify_socket", cfg.NotifySocket, "admin_socket", cfg.AdminSocket)
	q.Run(ctx) // blocks until SIGINT/SIGTERM

	shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = hs.Shutdown(shCtx)
	os.Remove(cfg.AdminSocket)
	log.Info("livemirror stopped")
	return nil
}
