package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"livemirror/internal/alerts"
	"livemirror/internal/client"
	"livemirror/internal/monitor"
	"livemirror/internal/store"
)

type alertList struct {
	Total                int           `json:"total"`
	Alerts               []store.Alert `json:"alerts"`
	Firing               int           `json:"firing"`
	MutedUntil           *time.Time    `json:"muted_until"`
	NotificationsEnabled bool          `json:"notifications_enabled"`
	Channels             int           `json:"channels"`
}

func cmdAlerts(g globals, c *client.Client, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list", "ls", "history":
		fs := flag.NewFlagSet("alerts", flag.ContinueOnError)
		status := fs.String("status", "", "firing | resolved | event | all")
		limit := fs.Int("limit", 50, "rows")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *status == "" {
			*status = "firing"
			if args[0] == "history" {
				*status = "all"
			}
		}
		var out alertList
		path := "/api/v1/alerts?status=" + url.QueryEscape(*status) + "&limit=" + strconv.Itoa(*limit)
		if err := c.Do(ctx(), http.MethodGet, path, nil, &out, nil); err != nil {
			return err
		}
		if g.json {
			printJSON(os.Stdout, out)
			return nil
		}
		notif := "on"
		if !out.NotificationsEnabled {
			notif = "OFF"
		}
		fmt.Printf("firing: %d   notifications: %s   channels: %d", out.Firing, notif, out.Channels)
		if out.MutedUntil != nil && out.MutedUntil.After(time.Now()) {
			fmt.Printf("   muted until %s", out.MutedUntil.Local().Format("2006-01-02 15:04"))
		}
		fmt.Println()
		if len(out.Alerts) == 0 {
			fmt.Println("(no alerts)")
			return nil
		}
		w := table()
		fmt.Fprintln(w, "ID\tSTATUS\tSEVERITY\tRULE\tSUBJECT\tSTARTED\tRESOLVED\tSENT\tMESSAGE")
		for _, a := range out.Alerts {
			res := "-"
			if a.ResolvedAt != nil {
				res = a.ResolvedAt.Local().Format("01-02 15:04")
			}
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", a.ID, a.Status, a.Severity, a.Rule, a.Subject,
				a.StartedAt.Local().Format("01-02 15:04"), res, a.Notifications, truncate(a.Message, 70))
		}
		if err := w.Flush(); err != nil {
			return err
		}
		if out.Total > len(out.Alerts) {
			fmt.Printf("(%d of %d shown, use -limit)\n", len(out.Alerts), out.Total)
		}
		return nil

	case "channels":
		var cfg alerts.Config
		if err := c.Do(ctx(), http.MethodGet, "/api/v1/alerts/config", nil, &cfg, nil); err != nil {
			return err
		}
		if g.json {
			printJSON(os.Stdout, cfg.Channels)
			return nil
		}
		w := table()
		fmt.Fprintln(w, "ID\tTYPE\tENABLED\tMIN SEVERITY\tNAME")
		for _, ch := range cfg.Channels {
			fmt.Fprintf(w, "%s\t%s\t%v\t%s\t%s\n", ch.ID, ch.Type, ch.Enabled, ch.MinSeverity, ch.Name)
		}
		return w.Flush()

	case "deliveries":
		fs := flag.NewFlagSet("deliveries", flag.ContinueOnError)
		channel := fs.String("channel", "", "channel id")
		limit := fs.Int("limit", 50, "rows")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var list []store.Delivery
		path := "/api/v1/alerts/deliveries?channel=" + url.QueryEscape(*channel) + "&limit=" + strconv.Itoa(*limit)
		if err := c.Do(ctx(), http.MethodGet, path, nil, &list, nil); err != nil {
			return err
		}
		if g.json {
			printJSON(os.Stdout, list)
			return nil
		}
		w := table()
		fmt.Fprintln(w, "AT\tCHANNEL\tKIND\tOK\tATTEMPTS\tTITLE\tERROR")
		for _, d := range list {
			fmt.Fprintf(w, "%s\t%s\t%s\t%v\t%d\t%s\t%s\n", d.At.Local().Format("01-02 15:04:05"), d.ChannelID, d.Kind,
				d.OK, d.Attempts, truncate(d.Title, 50), truncate(d.Error, 60))
		}
		return w.Flush()

	case "test":
		if len(args) != 2 {
			return errors.New("usage: alerts test <channel-id>")
		}
		var out struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/alerts/test", map[string]string{"channel_id": args[1]}, &out, nil); err != nil {
			return err
		}
		if !out.OK {
			return fmt.Errorf("test message failed: %s", out.Error)
		}
		fmt.Println("test message sent")
		return nil

	case "mute", "unmute":
		d := "0"
		if args[0] == "mute" {
			if len(args) != 2 {
				return errors.New("usage: alerts mute <duration>   (e.g. 1h, 6h, 2d; max 30d)")
			}
			d = args[1]
		}
		var out struct {
			MutedUntil *time.Time `json:"muted_until"`
		}
		if err := c.Do(ctx(), http.MethodPost, "/api/v1/alerts/mute", map[string]string{"duration": d}, &out, nil); err != nil {
			return err
		}
		if out.MutedUntil == nil {
			fmt.Println("notifications unmuted")
		} else {
			fmt.Println("notifications muted until", out.MutedUntil.Local().Format("2006-01-02 15:04 MST"))
		}
		return nil

	case "config":
		if len(args) < 2 {
			return errors.New("usage: alerts config get | alerts config set FILE|-")
		}
		switch args[1] {
		case "get", "show":
			return c.Do(ctx(), http.MethodGet, "/api/v1/alerts/config", nil, nil, os.Stdout)
		case "set":
			if len(args) != 3 {
				return errors.New("usage: alerts config set FILE   (- reads stdin)")
			}
			var rd io.Reader = os.Stdin
			if args[2] != "-" {
				f, err := os.Open(args[2])
				if err != nil {
					return err
				}
				defer f.Close()
				rd = f
			}
			var cfg json.RawMessage
			if err := json.NewDecoder(rd).Decode(&cfg); err != nil {
				return fmt.Errorf("invalid JSON: %w", err)
			}
			var out alerts.Config
			if err := c.Do(ctx(), http.MethodPut, "/api/v1/alerts/config", cfg, &out, nil); err != nil {
				return err
			}
			fmt.Printf("saved: %d channel(s), notifications enabled: %v\n", len(out.Channels), out.Enabled)
			return nil
		}
	}
	return fmt.Errorf("unknown alerts command %q", args[0])
}

func cmdHealth(g globals, c *client.Client, args []string) error {
	method, path := http.MethodGet, "/api/v1/monitor"
	if len(args) > 0 && (args[0] == "check" || args[0] == "-check") {
		method, path = http.MethodPost, "/api/v1/monitor/check"
	}
	var list []monitor.MirrorHealth
	if err := c.Do(ctx(), method, path, nil, &list, nil); err != nil {
		return err
	}
	if g.json {
		printJSON(os.Stdout, list)
		return nil
	}
	w := table()
	fmt.Fprintln(w, "MIRROR\tORIGIN\tLATENCY\tHTTP\tCHECKED\tCERT EXPIRES\tDAYS\tERROR")
	for _, h := range list {
		origin, lat, code, checked := "-", "-", "-", "-"
		var errs string
		if !h.Enabled {
			origin = "disabled"
		}
		if p := h.Probe; p != nil {
			origin = "UP"
			if !p.Up {
				origin = fmt.Sprintf("DOWN x%d", p.Failures)
			}
			lat = fmt.Sprintf("%dms", p.LatencyMS)
			if p.HTTPStatus > 0 {
				code = strconv.Itoa(p.HTTPStatus)
			}
			checked = p.CheckedAt.Local().Format("15:04:05")
			errs = p.Error
		}
		exp, days := "-", "-"
		if ct := h.Cert; ct != nil {
			if ct.Error != "" {
				if errs != "" {
					errs += "; "
				}
				errs += "cert: " + ct.Error
			} else {
				exp = ct.NotAfter.Local().Format("2006-01-02")
				days = strconv.Itoa(ct.DaysLeft)
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", h.ID, origin, lat, code, checked, exp, days, truncate(errs, 60))
	}
	return w.Flush()
}
