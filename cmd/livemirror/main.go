// Command livemirror is the LiveMirror daemon ("serve") and its admin CLI.
package main

import (
	"bytes"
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
  mirror add  -id ID -domain D[,D2] -origin URL -root DIR [mirror flags]
  mirror set  <id> [-domain ..] [-origin ..] [-root ..] [mirror flags] [-enable | -disable]
  mirror rm   <id>              remove the mirror (files on disk are kept)
  mirror cert <id> [issue]      show / issue a Let's Encrypt certificate (enables HTTPS)
  mirror ip [<id> | -none]      the mirror that opens on http://SERVER-IP/

  mirror flags:
    -concurrency N              parallel downloads (default 2)
    -max-size SIZE              largest file to store (e.g. 5G, 0 = unlimited)
    -revalidate DUR             re-check stored files after DUR (default 24h, 0 = never)
    -quota SIZE                 max stored bytes; LRU files are evicted beyond it
    -bandwidth SIZE             max background download speed per second
    -rule PATTERN:nostore       never store matching paths (always proxy)
    -rule PATTERN:DUR           revalidate matching paths after DUR
                                (repeatable, replaces the list; -clear-rules removes all)
                                PATTERN: *.txt (file name) | /a/*/b.tgz (full path) | /latest/ (prefix)
    -tls-cert FILE -tls-key FILE

Check rules (how often certain files are compared with the origin, for all mirrors):
  rules [list]
  rules add -every DUR [rule flags] PATTERN...
  rules set <id> [-every DUR] [rule flags] [PATTERN...]   change what is given
  rules rm <id>...

  rule flags:
    -name TEXT                  what the rule is for
    -mirror ID[,ID] | all       only these mirrors (default: all, also future ones)
    -except ID[,ID]             every mirror but these
    -override                   also win over rules of the mirrors themselves
    -position N                 place in the list; the first matching rule decides
    -enable | -disable
                                PATTERN: repomd.xml | *.db (file name) | repodata/*.xml (end of
                                the path) | repodata/ (below such a directory) | /a/ | /a/*/b.tgz

Queue:
  prefetch [-force] <id> <path>...   queue files without waiting for a miss
  jobs [-status S] [-mirror ID] [-q TEXT] [-limit N] [-offset N]
  jobs retry <job-id>
  jobs cancel <job-id>
  jobs rm <job-id>              remove a failed job from the list
  active                        downloads in progress
  stats

Files and storage:
  files [-mirror ID] [-q TEXT] [-locked] [-sort recent|lru|size|hits|check|path] [-limit N]
  files rm <id> <path>...       delete stored files (next request fetches them again)
  files refresh [-check] <id> <path>...   download again (or only re-check) now
  files lock|unlock <id> <path>...   keep files as they are: only "files refresh" replaces them
  files reconcile <id>          index files already on disk / forget vanished ones
  disk                          usage, quotas and free space
  traffic [-mirror ID] [-days N]   daily hits / misses

nginx:
  nginx apply [-force]          regenerate and reload the mirror server blocks
  nginx preview <id>            print the generated server block

Web panel:
  panel status                  panel URL, admin account, 2FA, sessions
  panel passwd [-user NAME] [-stdin]   set the admin username/password
  panel totp-disable            turn off two-factor login (lost phone)
  panel logout-all              sign out every panel session
  panel allow                   addresses that may open the panel (none listed = everyone)
  panel allow [-note TEXT] IP|CIDR...   allow addresses; all others are refused from then on
  panel allow rm IP|CIDR...     take addresses off the list
  panel allow clear             open the panel to everyone again
  panel domain [DOMAIN [-force] | -remove]   serve the panel on https://DOMAIN/ (Let's Encrypt)

Monitoring and alerts:
  health [check]                origin probes and certificate expiry (check = run now)
  alerts [list] [-status firing|resolved|event|all] [-limit N]
  alerts history                all alerts, newest first
  alerts channels               configured notification channels
  alerts deliveries [-channel ID] [-limit N]   sent notifications
  alerts test <channel-id>      send a test message
  alerts mute <duration>        silence notifications (e.g. 1h, 6h, 2d)
  alerts unmute
  alerts config get             print the alert config (secrets masked)
  alerts config set FILE|-      replace it (masked secrets keep their stored value)

Nodes (further servers with a copy of this one; add them in the panel):
  node [status]                 what this server is a node of, or its own nodes
  node list                     nodes of this server
  node leave [-yes]             on a node: become an independent server

Operations:
  doctor                        check the whole installation (run as root)
  backup [list]                 write a database backup now / list backups
  restore [-yes] FILE           replace the database with a backup (root; restarts livemirror)
  requests import               load earlier requests from the nginx logs once (root)
  config check                  validate the config file (-config FILE) without the daemon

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
	case "restore":
		err = cmdRestore(g, args[1:])
	case "requests":
		err = cmdRequests(g, args[1:])
	case "version":
		fmt.Println(version)
	case "config":
		if len(args) == 3 && args[1] == "merge" && args[2] == "-" {
			err = cmdConfigMerge(g)
		} else if len(args) != 2 || args[1] != "check" {
			err = errors.New("usage: livemirror [-config FILE] config check")
		} else if _, err = config.Load(g.configPath); err == nil {
			fmt.Printf("%s is valid\n", g.configPath)
		}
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

// unmarshalStrict refuses unknown fields.
func unmarshalStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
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
