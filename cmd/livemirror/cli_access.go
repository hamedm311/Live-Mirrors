package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"livemirror/internal/client"
)

type allowInfo struct {
	Entries []struct {
		IP      string    `json:"ip"`
		Note    string    `json:"note"`
		AddedAt time.Time `json:"added_at"`
	} `json:"entries"`
	Config []string `json:"config"`
	Active bool     `json:"active"`
}

const allowUsage = "usage: panel allow [list] | [add] [-note TEXT] IP... | rm IP... | clear"

// cmdPanelAllow lists or changes the addresses that may open the panel.
func cmdPanelAllow(g globals, c *client.Client, args []string) error {
	const path = "/api/v1/panel/allow"
	var res allowInfo
	change := func(body map[string]any) error {
		return c.Do(ctx(), http.MethodPost, path, body, &res, nil)
	}
	sub := "add"
	if len(args) == 0 {
		sub = "list"
	} else if a := args[0]; a == "list" || a == "ls" || a == "add" || a == "rm" || a == "remove" || a == "clear" {
		sub, args = a, args[1:]
	}
	var err error
	switch sub {
	case "list", "ls":
		err = c.Do(ctx(), http.MethodGet, path, nil, &res, nil)
	case "add":
		fs := flag.NewFlagSet("panel allow", flag.ContinueOnError)
		note := fs.String("note", "", "who or what the address is")
		// The note is accepted before or after the addresses.
		var ips []string
		for rest := args; len(rest) > 0; {
			if err := fs.Parse(rest); err != nil {
				return err
			}
			if rest = fs.Args(); len(rest) > 0 {
				ips, rest = append(ips, rest[0]), rest[1:]
			}
		}
		if len(ips) == 0 {
			return errors.New(allowUsage)
		}
		add := make([]map[string]string, len(ips))
		for i, ip := range ips {
			add[i] = map[string]string{"ip": ip, "note": *note}
		}
		err = change(map[string]any{"add": add})
	case "rm", "remove":
		if len(args) == 0 {
			return errors.New(allowUsage)
		}
		err = change(map[string]any{"remove": args})
	case "clear":
		if err = c.Do(ctx(), http.MethodGet, path, nil, &res, nil); err != nil || len(res.Entries) == 0 {
			break
		}
		ips := make([]string, len(res.Entries))
		for i, e := range res.Entries {
			ips[i] = e.IP
		}
		err = change(map[string]any{"remove": ips})
	}
	if err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, res)
		return nil
	}
	if !res.Active {
		fmt.Println("the panel is open to every address; restrict it with: livemirror panel allow IP")
		return nil
	}
	fmt.Println("only these addresses can open the panel:")
	w := table()
	fmt.Fprintln(w, "ADDRESS\tADDED\tNOTE")
	for _, e := range res.Entries {
		fmt.Fprintf(w, "%s\t%s\t%s\n", e.IP, e.AddedAt.Local().Format("2006-01-02 15:04"), e.Note)
	}
	for _, ip := range res.Config {
		fmt.Fprintf(w, "%s\t-\tpanel.allow in the config file\n", ip)
	}
	return w.Flush()
}

// cmdMirrorIP shows or chooses the mirror that answers on the server's IP.
func cmdMirrorIP(g globals, c *client.Client, args []string) error {
	var res struct {
		Mirror string `json:"mirror"`
		Active bool   `json:"active"`
		HTTPS  bool   `json:"https"`
	}
	var err error
	switch {
	case len(args) == 0:
		err = c.Do(ctx(), http.MethodGet, "/api/v1/ip-mirror", nil, &res, nil)
	case len(args) == 1 && !strings.HasPrefix(args[0], "-") || len(args) == 1 && args[0] == "-none":
		id := args[0]
		if id == "none" || id == "-none" {
			id = ""
		}
		err = c.Do(ctx(), http.MethodPut, "/api/v1/ip-mirror", map[string]string{"mirror": id}, &res, nil)
	default:
		return errors.New("usage: mirror ip [<id> | -none]")
	}
	if err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, res)
		return nil
	}
	switch {
	case res.Mirror == "":
		fmt.Println("no mirror is chosen for the server's IP; nginx picks a site by itself")
	case !res.Active:
		fmt.Printf("http://IP/ belongs to mirror %s, but that mirror is disabled\n", res.Mirror)
	case res.HTTPS:
		fmt.Printf("http://IP/ and https://IP/ open mirror %s (over HTTPS with a certificate warning)\n", res.Mirror)
	default:
		fmt.Printf("http://IP/ opens mirror %s (it has no certificate, so not over HTTPS)\n", res.Mirror)
	}
	return nil
}
