package main

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"livemirror/internal/config"
	"livemirror/internal/reqlog"
)

// maxImport bounds the memory and time of the one-time history import.
const maxImport = 500000

// cmdRequests runs as root, because only root can read the nginx logs. The
// daemon must have created the database first, so that the file and its WAL
// belong to the service user.
func cmdRequests(g globals, args []string) error {
	if len(args) != 1 || args[0] != "import" {
		return errors.New("usage: livemirror requests import")
	}
	cfg, err := config.Load(g.configPath)
	if err != nil {
		return err
	}
	if cfg.RequestLog.Retention.Duration == 0 {
		fmt.Println("the request log is disabled")
		return nil
	}
	file := cfg.RequestLogPath()
	if _, err := os.Stat(file); err != nil {
		return fmt.Errorf("%w (is the livemirror service running?)", err)
	}
	l, err := reqlog.Open(ctx(), file, cfg.RequestLog.Retention.Duration, cfg.RequestLog.MaxRows,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return err
	}
	defer l.Close()
	n, done, err := l.Import(ctx(), cfg.Nginx.LogDir, maxImport)
	if err != nil {
		return err
	}
	if !done {
		fmt.Println("nginx logs were already imported")
		return nil
	}
	fmt.Printf("%d earlier requests imported from %s\n", n, cfg.Nginx.LogDir)
	return nil
}
