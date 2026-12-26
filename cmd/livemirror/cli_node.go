package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"livemirror/internal/client"
	"livemirror/internal/config"
	"livemirror/internal/node"
	"livemirror/internal/units"
)

func cmdNode(g globals, c *client.Client, args []string) error {
	if len(args) == 0 {
		args = []string{"status"}
	}
	switch args[0] {
	case "status":
		var m node.Membership
		if err := c.Do(ctx(), http.MethodGet, "/api/v1/node", nil, &m, nil); err != nil {
			return err
		}
		if !m.Managed {
			return nodeList(g, c)
		}
		if g.json {
			printJSON(os.Stdout, m)
			return nil
		}
		fmt.Printf("this server is a node: %s (%s)\n", m.Name, m.ID)
		fmt.Printf("primary:     %s (%s) %s\n", m.Primary, m.PrimaryIP, m.PanelURL)
		fmt.Printf("channel:     TLS on port %d, certificate until %s\n", m.Port, m.NotAfter.Format("2006-01-02"))
		if m.AppliedAt.IsZero() {
			fmt.Println("config:      not received yet")
		} else {
			fmt.Printf("config:      received %s\n", m.AppliedAt.Local().Format(time.DateTime))
		}
		return nil
	case "list", "ls":
		return nodeList(g, c)
	case "leave":
		fs := flag.NewFlagSet("node leave", flag.ContinueOnError)
		yes := fs.Bool("yes", false, "do not ask")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if !*yes {
			fmt.Print("Certificates and configuration will no longer come from the primary server. Continue? (y/N) ")
			var a string
			fmt.Scanln(&a)
			if !strings.EqualFold(a, "y") {
				return errors.New("cancelled")
			}
		}
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/node/leave", nil, nil, nil); err != nil {
			return err
		}
		fmt.Println("this server is independent now; remove it from the panel of the primary server too")
		return nil

	// The rest is run by the primary server while it installs a node.
	case "primary":
		var m node.Membership
		if err := c.Do(ctx(), http.MethodGet, "/api/v1/node", nil, &m, nil); err != nil {
			return err
		}
		fmt.Println(m.Primary)
		return nil
	case "csr":
		var out struct{ CSR string }
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/node/csr", nil, &out, nil); err != nil {
			return err
		}
		fmt.Print(out.CSR)
		return nil
	case "join":
		if len(args) != 2 || args[1] != "-" {
			return errors.New("usage: livemirror node join - (run by the primary server)")
		}
		var in node.JoinRequest
		if err := readJSON(&in); err != nil {
			return err
		}
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/node/join", in, nil, nil); err != nil {
			return err
		}
		fmt.Println("joined")
		return nil
	}
	return errors.New("usage: livemirror node [status | list | leave [-yes]]")
}

func nodeList(g globals, c *client.Client) error {
	var out struct {
		Nodes []node.View `json:"nodes"`
	}
	if err := c.Do(ctx(), http.MethodGet, "/api/v1/nodes", nil, &out, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, out.Nodes)
		return nil
	}
	if len(out.Nodes) == 0 {
		fmt.Println("no nodes (add one in the panel: Nodes)")
		return nil
	}
	w := table()
	fmt.Fprintln(w, "ID\tNAME\tIP\tSTATE\tVERSION\tIN SYNC\tFILES\tLAST SEEN")
	for _, n := range out.Nodes {
		version, files := "-", "-"
		if n.Status != nil {
			var size int64
			count := 0
			for _, m := range n.Status.Mirrors {
				size, count = size+m.Bytes, count+m.Files
			}
			version, files = n.Status.Version, fmt.Sprintf("%d (%s)", count, units.FormatBytes(size))
		}
		seen := "-"
		if !n.LastSeenAt.IsZero() {
			seen = n.LastSeenAt.Local().Format(time.DateTime)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%v\t%s\t%s\n", n.ID, n.Name, n.IP, n.State, version, n.InSync, files, seen)
	}
	return w.Flush()
}

func readJSON(v any) error {
	b, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	if err != nil {
		return err
	}
	return unmarshalStrict(b, v)
}

// cmdConfigMerge takes over settings of the primary server on a new node and
// restarts the daemon when they differ.
func cmdConfigMerge(g globals) error {
	in, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	if err != nil {
		return err
	}
	old, err := os.ReadFile(g.configPath)
	if err != nil {
		return err
	}
	changed, err := config.Merge(g.configPath, in)
	if err != nil || !changed {
		return err
	}
	if err := restartDaemon(g); err != nil {
		// Rewriting keeps the owner and mode of the file.
		if werr := os.WriteFile(g.configPath, old, 0o640); werr != nil {
			return errors.Join(err, werr)
		}
		return errors.Join(fmt.Errorf("the previous configuration was restored: %w", err), restartDaemon(g))
	}
	fmt.Println("settings taken over")
	return nil
}

func restartDaemon(g globals) error {
	if out, err := exec.Command("systemctl", "restart", "livemirror").CombinedOutput(); err != nil {
		return fmt.Errorf("restart livemirror: %w %s", err, strings.TrimSpace(string(out)))
	}
	c := client.New(g.socketPath())
	var err error
	for range 30 {
		time.Sleep(500 * time.Millisecond)
		if err = c.Do(ctx(), http.MethodGet, "/api/v1/health", nil, nil, nil); err == nil {
			return nil
		}
	}
	return err
}
