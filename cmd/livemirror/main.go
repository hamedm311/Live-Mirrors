// Command livemirror is the LiveMirror daemon ("serve") and its admin CLI.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"livemirror/internal/config"
)

var version = "dev"

type globals struct {
	configPath string
	socket     string
	json       bool
}

const usage = `LiveMirror - lazy pull-through mirror manager

Usage:
  livemirror [global flags] <command> [args]

Daemon:
  serve                         run the daemon (normally started by systemd)

Mirrors:
  mirror list
  mirror show <id>
  mirror add  -id ID -domain D[,D2] -origin URL -root DIR [-concurrency N] [-max-size SIZE]
              [-tls-cert FILE -tls-key FILE] [-disabled]
  mirror set  <id> [-domain ..] [-origin ..] [-root ..] [-concurrency N] [-max-size SIZE]
              [-tls-cert FILE -tls-key FILE] [-enable | -disable]
  mirror rm   <id>              remove the mirror (files on disk are kept)

Queue:
  prefetch <id> <path>...       queue files for download without waiting for a miss
  jobs [-status S] [-mirror ID] [-q TEXT] [-limit N] [-offset N]
  jobs retry <job-id>
  active                        downloads in progress
  stats

nginx:
  nginx apply [-force]          regenerate and reload the mirror server blocks
  nginx preview <id>            print the generated server block

Other:
  version

Global flags:
  -config FILE   daemon config (default /etc/livemirror/config.json)
  -socket FILE   admin socket (default: from the config file)
  -json          print raw JSON instead of tables
`

func main() {
	g := globals{}
	fs := flag.NewFlagSet("livemirror", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	fs.StringVar(&g.configPath, "config", config.DefaultPath, "config file")
	fs.StringVar(&g.socket, "socket", "", "admin socket path")
	fs.BoolVar(&g.json, "json", false, "JSON output")
	fs.Parse(os.Args[1:])
	args := fs.Args()
	if len(args) == 0 {
		fs.Usage()
		os.Exit(2)
	}

	var err error
	switch args[0] {
	case "serve":
		err = cmdServe(g, args[1:])
	case "version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		err = runCLI(g, args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func (g globals) socketPath() string {
	if g.socket != "" {
		return g.socket
	}
	cfg, err := config.Load(g.configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Unreadable config (e.g. not root): fall back to the default socket.
		return config.Default().AdminSocket
	}
	return cfg.AdminSocket
}

func printJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func ctx() context.Context { return context.Background() }

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
