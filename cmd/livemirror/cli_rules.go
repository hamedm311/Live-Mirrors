package main

import (
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"

	"livemirror/internal/api"
	"livemirror/internal/client"
	"livemirror/internal/model"
)

const rulesPath = "/api/v1/check-rules"

// cmdRules edits the check rules: how often certain files are compared with
// the origin, for all mirrors at once.
func cmdRules(g globals, c *client.Client, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	var cur api.CheckRules
	if err := c.Do(ctx(), http.MethodGet, rulesPath, nil, &cur, nil); err != nil {
		return err
	}
	find := func(id string) (int, error) {
		i := slices.IndexFunc(cur.Rules, func(r model.CheckRule) bool { return r.ID == id })
		if i < 0 {
			return 0, fmt.Errorf("no check rule %q (see livemirror rules list)", id)
		}
		return i, nil
	}
	cmd, args := args[0], args[1:]
	switch cmd {
	case "list", "ls":
		return printRules(g, c, cur)

	case "add", "set":
		r, at := model.CheckRule{Enabled: true}, len(cur.Rules)
		if cmd == "set" {
			if len(args) == 0 {
				return errors.New("usage: livemirror rules set <id> [flags] [PATTERN...]")
			}
			i, err := find(args[0])
			if err != nil {
				return err
			}
			r, at, args = cur.Rules[i], i, args[1:]
		}
		every, pos, err := ruleArgs(&r, "rules "+cmd, args)
		if err != nil {
			return err
		}
		if cmd == "add" && (!every || len(r.Match) == 0) {
			return errors.New("usage: livemirror rules add -every DUR [flags] PATTERN...")
		}
		if cmd == "set" {
			cur.Rules = slices.Delete(cur.Rules, at, at+1)
		}
		if pos > 0 {
			at = min(pos-1, len(cur.Rules))
		}
		cur.Rules = slices.Insert(cur.Rules, at, r)

	case "rm", "remove", "delete":
		if len(args) == 0 {
			return errors.New("usage: livemirror rules rm <id>...")
		}
		for _, id := range args {
			i, err := find(id)
			if err != nil {
				return err
			}
			cur.Rules = slices.Delete(cur.Rules, i, i+1)
		}

	default:
		return fmt.Errorf("unknown rules command %q (list, add, set, rm)", cmd)
	}
	if err := c.Do(ctx(), http.MethodPut, rulesPath, cur, &cur, nil); err != nil {
		return err
	}
	return printRules(g, c, cur)
}

// ruleArgs applies flags and patterns to r. It reports whether -every was
// given and the wanted position (0 = not given).
func ruleArgs(r *model.CheckRule, name string, args []string) (every bool, pos int, err error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fEvery := fs.String("every", "", "compare with the origin this often (e.g. 1h, 7d, 0 = never)")
	fName := fs.String("name", "", "what the rule is for")
	fMirror := fs.String("mirror", "", "only these mirrors (comma separated; \"all\" = every mirror)")
	fExcept := fs.String("except", "", "every mirror but these (comma separated)")
	fOverride := fs.Bool("override", false, "also win over rules of the mirrors themselves (-override=false to undo)")
	fPos := fs.Int("position", 0, "place in the list, 1 = first (the first matching rule decides)")
	fEnable := fs.Bool("enable", false, "enable the rule")
	fDisable := fs.Bool("disable", false, "keep the rule without using it")
	if err := fs.Parse(args); err != nil {
		return false, 0, err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	switch {
	case set["enable"] && set["disable"]:
		return false, 0, errors.New("-enable and -disable are mutually exclusive")
	case set["mirror"] && set["except"]:
		return false, 0, errors.New("-mirror and -except are mutually exclusive")
	case set["position"] && *fPos < 1:
		return false, 0, errors.New("-position starts at 1")
	}
	if set["every"] {
		if strings.TrimSpace(*fEvery) == "" {
			return false, 0, errors.New("-every needs a duration (e.g. 1h, 0 = never)")
		}
		if r.Every, err = model.ParseDuration(*fEvery); err != nil {
			return false, 0, err
		}
	}
	if set["name"] {
		r.Name = *fName
	}
	if set["mirror"] {
		if r.Mirrors, r.Except = splitList(*fMirror), nil; len(r.Mirrors) == 0 {
			return false, 0, errors.New("-mirror needs a mirror id or \"all\"")
		}
		if slices.Contains(r.Mirrors, "all") {
			r.Mirrors = nil
		}
	}
	if set["except"] {
		r.Mirrors, r.Except = nil, splitList(*fExcept)
	}
	if set["override"] {
		r.Override = *fOverride
	}
	if set["enable"] {
		r.Enabled = *fEnable
	}
	if set["disable"] {
		r.Enabled = !*fDisable
	}
	if fs.NArg() > 0 {
		r.Match = fs.Args()
	}
	return set["every"], *fPos, nil
}

func printRules(g globals, c *client.Client, cur api.CheckRules) error {
	if g.json {
		printJSON(os.Stdout, cur)
		return nil
	}
	if len(cur.Rules) == 0 {
		fmt.Println("no check rules: every mirror follows its own settings")
		return nil
	}
	var pv struct {
		Rules []api.RulePreview `json:"rules"`
	}
	if err := c.Do(ctx(), http.MethodPost, rulesPath+"/preview", api.CheckRules{Rules: cur.Rules}, &pv, nil); err != nil {
		return err
	}
	w := table()
	fmt.Fprintln(w, "ID\tENABLED\tEVERY\tMIRRORS\tOVERRIDE\tFILES\tPATTERNS\tNAME")
	for i, r := range cur.Rules {
		scope := "all"
		if len(r.Mirrors) > 0 {
			scope = strings.Join(r.Mirrors, ",")
		} else if len(r.Except) > 0 {
			scope = "all but " + strings.Join(r.Except, ",")
		}
		fmt.Fprintf(w, "%s\t%v\t%s\t%s\t%v\t%d\t%s\t%s\n", r.ID, r.Enabled, revalText(r.Every), scope, r.Override,
			pv.Rules[i].Files, strings.Join(r.Match, " "), r.Name)
	}
	return w.Flush()
}
