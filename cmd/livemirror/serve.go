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

	"livemirror/internal/alerts"
	"livemirror/internal/api"
	"livemirror/internal/backup"
	"livemirror/internal/config"
	"livemirror/internal/fetcher"
	"livemirror/internal/logring"
	"livemirror/internal/metrics"
	"livemirror/internal/model"
	"livemirror/internal/monitor"
	"livemirror/internal/nginxconf"
	"livemirror/internal/node"
	"livemirror/internal/notify"
	"livemirror/internal/originauth"
	"livemirror/internal/panel"
	"livemirror/internal/queue"
	"livemirror/internal/reqlog"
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
	ring := logring.New(3000)
	log := slog.New(logring.NewHandler(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}), ring, slog.LevelInfo))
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
		UserAgent:         cfg.Download.UserAgent,
		Disk: queue.DiskConfig{
			MinFree:        int64(cfg.Disk.MinFree),
			MinFreePercent: cfg.Disk.MinFreePercent,
			MaxReserve:     int64(cfg.Disk.MaxReserve),
			CheckInterval:  cfg.Disk.CheckInterval.Duration,
			EvictMinAge:    cfg.Disk.EvictMinAge.Duration,
		},
	}, st, f, log)

	host, _ := os.Hostname()
	// Set below; the hooks of the queue run before that.
	var nodes *node.Manager

	// Origin authentication (opt-in, per mirror): a token manager keeps each
	// token fresh; the queue reloads the providers whenever mirrors change.
	var tokens *originauth.Manager
	if cfg.OriginAuth.ProxySocket != "" {
		stateDir := cfg.OriginAuth.StateDir
		if stateDir == "" {
			stateDir = filepath.Join(filepath.Dir(cfg.DBPath), "auth")
		}
		tokens = originauth.New(originauth.Config{StateDir: stateDir, Timeout: cfg.OriginAuth.Timeout.Duration}, log)
		defer tokens.Close()
		q.SetTokenProvider(tokens)
	}
	// On a node another server decides about mirrors, certificates and tokens.
	// Known before the mirrors are loaded: a node must not ask for tokens.
	agent, err := node.NewAgent(ctx, node.AgentDeps{Store: st, Queue: q, Tokens: tokens, Certs: cfg.Certs.Helper, Version: version, Log: log})
	if err != nil {
		return err
	}
	q.OnReload = func(list []model.Mirror) {
		if tokens != nil {
			ids := map[string]bool{}
			for _, mir := range list {
				ids[mir.ID] = true
				tokens.Set(mir.ID, mir.OriginAuth, mir.OriginAuthSecret)
			}
			tokens.Keep(ids)
		}
		if nodes != nil {
			nodes.Changed()
		}
	}
	// The request log is a convenience: a broken file must not stop the mirrors.
	var requests *reqlog.Log
	if cfg.RequestLog.Retention.Duration > 0 {
		requests, err = reqlog.Open(ctx, cfg.RequestLogPath(), cfg.RequestLog.Retention.Duration, cfg.RequestLog.MaxRows, log)
		if err != nil {
			log.Error("request log disabled", "file", cfg.RequestLogPath(), "err", err)
			requests = nil
		} else {
			q.OnRequest = requests.Add
			// Outlives ctx: requests served during the shutdown are kept too.
			rctx, stopLog := context.WithCancel(context.WithoutCancel(ctx))
			flushed := make(chan struct{})
			go func() { requests.Run(rctx); close(flushed) }()
			defer func() { stopLog(); <-flushed; requests.Close() }()
		}
	}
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
		PanelSocket:  cfg.Panel.ProxySocket,
		ProxySocket:  cfg.OriginAuth.ProxySocket,
		AcmeUpstream: agent.PrimaryIP,
	}
	applier := nginxconf.NewApplier(ngx)

	eng, err := alerts.New(ctx, st, log, host)
	if err != nil {
		return fmt.Errorf("alerts: %w", err)
	}
	applier.OnFailure = func(stage, output string) {
		if len(output) > 1500 {
			output = output[:1500] + "…"
		}
		eng.Event(context.WithoutCancel(ctx), alerts.RuleNginxFailed, "", "اعمال پیکربندی nginx ناموفق بود",
			fmt.Sprintf("مرحله‌ی %s ناموفق بود و پیکربندی قبلی بازگردانده شد. سایت‌ها با پیکربندی قبلی کار می‌کنند.\n\n%s", stage, output))
	}
	mon := monitor.New(st, q, eng, cfg.Certs.Helper, log)

	// The notify socket must exist before nginx serves misses.
	nl, err := notify.Listen(cfg.NotifySocket, cfg.NotifySocketGroup, log)
	if err != nil {
		return fmt.Errorf("notify socket: %w", err)
	}
	go nl.Serve(ctx, q.HandleNotify)

	// Bring nginx in line with the database (no-op when already identical).
	if mirrors, err := st.ListMirrors(ctx); err != nil {
		log.Error("list mirrors", "err", err)
	} else if site, err := st.PanelSite(ctx); err != nil {
		log.Error("read panel domain", "err", err)
	} else if ipMirror, err := st.IPMirror(ctx); err != nil {
		log.Error("read the mirror of the server's IP", "err", err)
	} else if files, err := nginxconf.RenderAll(ngx, mirrors, site, ipMirror); err != nil {
		log.Error("render nginx config", "err", err)
	} else if res, err := applier.Apply(ctx, files, false); err != nil {
		log.Error("startup nginx sync failed", "err", err)
	} else if res.Changed {
		log.Info("nginx config synced at startup", "files", res.Files)
	}

	bk := backup.New(st, cfg.Backup.Dir, cfg.Backup.Interval.Duration, cfg.Backup.Keep, log)
	bk.OnError = func(err error) {
		eng.Event(context.WithoutCancel(ctx), alerts.RuleBackupFailed, "", "پشتیبان‌گیری از دیتابیس ناموفق بود",
			fmt.Sprintf("پشتیبان خودکار در %s نوشته نشد: %v\nفضای دیسک و دسترسی پوشه را بررسی کنید یا دستی اجرا کنید: livemirror backup", cfg.Backup.Dir, err))
	}

	var pnl *panel.Server
	panelURL := func() string {
		if urls := pnl.URLs(); len(urls) > 0 {
			return urls[0]
		}
		return ""
	}
	mgr := node.NewManager(node.ManagerDeps{Store: st, Queue: q, Tokens: tokens, Alerts: eng, Nginx: ngx, Certs: cfg.Certs.Helper,
		Version: version, Releases: node.Releases{Version: version, Dir: "/opt/livemirror/current", EnvFile: "/etc/livemirror/install.env"},
		Settings: config.Shared(cfg), PanelURL: panelURL, Log: log, Hostname: host})
	nodes = mgr
	agent.Alerts, agent.Nginx, agent.PanelURL = eng, ngx, panelURL

	apiDeps := api.Deps{Store: st, Nodes: mgr, Agent: agent, Queue: q, Applier: applier, Nginx: ngx, Version: version, Log: log,
		CertHelper: cfg.Certs.Helper, CertEmail: cfg.Certs.Email, SELinuxHelper: cfg.SELinuxHelper, Alerts: eng, Monitor: mon, Backups: bk, Requests: requests}
	if tokens != nil {
		apiDeps.OriginAuthDir = cfg.OriginAuth.HelperDir
		apiDeps.TokenStatus = tokens.Status
	}
	srv := api.New(apiDeps)
	agent.Host = srv
	pnl, err = panel.New(panel.Config{
		Listen:      cfg.Panel.Listen,
		TLS:         cfg.Panel.TLS,
		TLSCert:     cfg.Panel.TLSCert,
		TLSKey:      cfg.Panel.TLSKey,
		Allow:       cfg.Panel.Allow,
		SessionTTL:  cfg.Panel.SessionTTL.Duration,
		IdleTimeout: cfg.Panel.IdleTimeout.Duration,
		StateDir:    filepath.Join(filepath.Dir(cfg.DBPath), "panel-tls"),
		Info: map[string]any{
			"config_path":    g.configPath,
			"db_path":        cfg.DBPath,
			"workers":        cfg.Queue.Workers,
			"max_attempts":   cfg.Queue.MaxAttempts,
			"negative_ttl":   cfg.Queue.NegativeTTL.String(),
			"max_bandwidth":  int64(cfg.Download.MaxBandwidth),
			"disk_min_free":  int64(cfg.Disk.MinFree),
			"disk_min_pct":   cfg.Disk.MinFreePercent,
			"disk_max_rsv":   int64(cfg.Disk.MaxReserve),
			"evict_min_age":  cfg.Disk.EvictMinAge.String(),
			"nginx_sites":    cfg.Nginx.SitesDir,
			"notify_socket":  cfg.NotifySocket,
			"session_ttl":    cfg.Panel.SessionTTL.String(),
			"idle_timeout":   cfg.Panel.IdleTimeout.String(),
			"revalidate_wks": cfg.Queue.RevalidateWorkers,
			"metrics_listen": cfg.Metrics.Listen,
		},
		Alerts: eng,
	}, st, srv, q, ring, log, version)
	if err != nil {
		return err
	}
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
	adminMux := http.NewServeMux()
	srv.Register(adminMux)
	srv.RegisterLocal(adminMux)
	pnl.RegisterAdmin(adminMux)
	hs := &http.Server{Handler: srv.Middleware(adminMux), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("admin api", "err", err)
		}
	}()

	eng.PanelURL = panelURL
	go eng.Run(ctx)
	go mon.Run(ctx)
	go bk.Run(ctx)
	// Not worth stopping the mirrors for: both only log.
	if err := agent.Start(ctx); err != nil {
		log.Error("node channel", "err", err)
	}
	if err := mgr.Start(ctx); err != nil {
		log.Error("nodes", "err", err)
	}

	var ms *http.Server
	if cfg.Metrics.Listen != "" {
		h, err := metrics.Handler(metrics.Source{Version: version, Started: time.Now(), Store: st, Queue: q, Backups: bk,
			Monitor: mon, Alerts: eng}, metrics.Config{Token: cfg.Metrics.Token, Allow: cfg.Metrics.Allow}, log)
		if err != nil {
			return err
		}
		mln, err := net.Listen("tcp", cfg.Metrics.Listen)
		if err != nil {
			return fmt.Errorf("metrics listener: %w", err)
		}
		ms = &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := ms.Serve(mln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("metrics server", "err", err)
			}
		}()
		log.Info("prometheus metrics listening", "addr", cfg.Metrics.Listen, "token", cfg.Metrics.Token != "")
	}

	if cfg.Panel.Listen != "" {
		go func() {
			if err := pnl.ListenAndServe(ctx); err != nil {
				log.Error("web panel stopped", "err", err)
			}
		}()
	}
	if cfg.Panel.ProxySocket != "" {
		go func() {
			if err := pnl.ServeProxy(ctx, cfg.Panel.ProxySocket, cfg.NotifySocketGroup); err != nil {
				log.Error("panel proxy socket stopped: the panel domain is unavailable", "err", err)
			}
		}()
	}
	if tokens != nil {
		go func() {
			if err := q.ServeProxy(ctx, cfg.OriginAuth.ProxySocket, cfg.NotifySocketGroup); err != nil {
				log.Error("origin-auth proxy socket stopped: token mirrors are unavailable", "err", err)
			}
		}()
	}

	log.Info("livemirror started", "version", version, "workers", cfg.Queue.Workers,
		"notify_socket", cfg.NotifySocket, "notify_socket_systemd", nl.Activated(), "admin_socket", cfg.AdminSocket)
	if mirrors, err := st.ListMirrors(ctx); err == nil {
		eng.Event(ctx, alerts.RuleDaemonStart, "", "سرویس LiveMirror راه‌اندازی شد",
			fmt.Sprintf("نسخه‌ی %s روی %s با %d میرور اجرا شد. اگر این راه‌اندازی برنامه‌ریزی‌نشده است، "+
				"لاگ را بررسی کنید: journalctl -u livemirror", version, host, len(mirrors)))
	}
	q.Run(ctx) // blocks until SIGINT/SIGTERM

	shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = hs.Shutdown(shCtx)
	if ms != nil {
		_ = ms.Shutdown(shCtx)
	}
	os.Remove(cfg.AdminSocket)
	log.Info("livemirror stopped")
	return nil
}
