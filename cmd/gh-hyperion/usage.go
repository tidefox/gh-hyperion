package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const usageUsage = `  gh-hyperion usage
      Lists what Claude Code, Codex, Antigravity and OpenCode each have left: a row per pool
      in pools.toml and per model group last read, each window with its use, reset date and
      the age of the reading. What has no reading is unknown, with why. It only reads the
      state directory: it polls nothing and paces nothing. Exit 1 when pools.toml is not valid.
  gh-hyperion usage record --harness claude [--pool p]
      Reads Claude Code's status line JSON on standard input and writes the five-hour and
      seven-day readings in it to the pool's snapshot in the state directory, keeping the
      pool's other windows as last seen. It prints nothing and exits 0 when the input has no
      rate_limits (an API-key plan, or before a session's first response), writing nothing.
      It runs on every status line render, so it does no network and no board work. The
      pool is named after the harness unless --pool says otherwise. Exit 1 on input it
      cannot read or a write that fails, 2 on bad usage. The lanes' Claude settings run it
      as their status line; run it as yours with {"statusLine": {"type": "command",
      "command": "hyp usage record --harness claude"}} to count your own sessions.
  gh-hyperion usage record --harness agy [--model m] [--pool p]
      Runs 'agy usage --json' and writes the snapshot from the model group that holds --model
      (default: $HYPERION_MODEL). A failing or unparseable read writes nothing and exits 1.
      The pool defaults to agy. It also keeps every group's reading for 'hyp usage'.
  gh-hyperion usage show [--pool p]
      Prints the mode in force for the pool and its source (the pools.toml mode, or a timed
      override from 'hyp pace'), then the pool's snapshot: each window's use, reset and age.
      Exit 1 when there is none or it is not valid (a missing reading is never read as plenty), 2 on bad usage.
      The pool defaults to claude.`

// usageNow is the clock for hyp usage; tests replace it.
var usageNow = time.Now

func usageCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return usageList(stdout, stderr)
	}
	if args[0] != "record" && args[0] != "show" {
		fmt.Fprintln(stderr, "usage:\n"+usageUsage)
		return 2
	}
	flags := flag.NewFlagSet("usage "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	pool := flags.String("pool", "", "the quota pool (default: the harness, for record; claude, for show)")
	harness := flags.String("harness", "", "the harness to record usage for (claude, agy)")
	model := flags.String("model", "", "the model whose group to read (for agy; default: $HYPERION_MODEL)")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		fmt.Fprintln(stderr, "usage:\n"+usageUsage)
		return 2
	}
	root, err := journal.DefaultRoot()
	if err != nil {
		fmt.Fprintln(stderr, "usage "+args[0]+":", err)
		return 1
	}
	if args[0] == "show" {
		if *harness != "" || *model != "" {
			fmt.Fprintln(stderr, "usage:\n"+usageUsage)
			return 2
		}
		if *pool == "" {
			*pool = "claude"
		}
		return usageShow(root, *pool, stdout, stderr)
	}
	var windows map[string]quota.Window
	var groups map[string]map[string]quota.Window
	switch *harness {
	case "claude":
		if *model != "" {
			fmt.Fprintln(stderr, "usage:\n"+usageUsage)
			return 2
		}
		windows, err = quota.ParseClaude(stdin, usageNow())
	case "agy":
		m := strings.TrimSpace(*model)
		if m == "" {
			m = strings.TrimSpace(os.Getenv("HYPERION_MODEL"))
		}
		windows, groups, err = quota.PollAgyAll(context.Background(), m, usageNow())
	default:
		fmt.Fprintln(stderr, "usage record: --harness must be claude or agy")
		return 2
	}
	if *pool == "" {
		*pool = *harness
	}
	// The groups are kept even when none holds the model: they are what `hyp usage` lists.
	var gerr error
	if len(groups) > 0 {
		gerr = quota.WriteGroups(root, *harness, groups)
	}
	if err == nil {
		err = quota.Write(root, *pool, windows)
	}
	if err == nil {
		err = gerr
	}
	if err != nil {
		fmt.Fprintln(stderr, "usage record:", err)
		return 1
	}
	return 0
}

// usageList is bare `hyp usage`: every provider's quotas as last read.
func usageList(stdout, stderr io.Writer) int {
	root, err := journal.DefaultRoot()
	if err != nil {
		fmt.Fprintln(stderr, "usage:", err)
		return 1
	}
	cfgDir, err := quota.DefaultConfigDir()
	if err != nil {
		fmt.Fprintln(stderr, "usage:", err)
		return 1
	}
	cfg, err := quota.LoadConfig(cfgDir)
	if err != nil {
		fmt.Fprintln(stderr, "usage:", err)
		return 1
	}
	now := usageNow()
	provider := ""
	for _, r := range quota.Providers(root, cfg) {
		if r.Provider != provider {
			provider = r.Provider
			fmt.Fprintln(stdout, provider)
		}
		head := "not paced"
		if r.Pool != "" {
			head = "pool " + r.Pool
		}
		if r.Account != "" {
			head += ", account " + r.Account
		}
		if r.Group != "" {
			head += ", group " + r.Group
		}
		if len(r.Windows) == 0 {
			fmt.Fprintf(stdout, "  %s: unknown: %s\n", head, r.Reason)
			continue
		}
		fmt.Fprintf(stdout, "  %s\n", head)
		for _, w := range r.Windows {
			if w.Missing {
				fmt.Fprintf(stdout, "    %-10s unknown: %s\n", w.Name, w.Unknown(now))
				continue
			}
			used := fmt.Sprintf("%.1f%% used", w.Used*100)
			reset := "resets " + w.ResetsAt.Format(time.RFC3339)
			age := "read " + ago(w.Age(now)) + " ago"
			if why := w.Unknown(now); why != "" {
				used = "unknown: " + why
				reset = "reset " + w.ResetsAt.Format(time.RFC3339)
			} else if w.Age(now) > r.MaxAge {
				age += " (stale)"
			}
			fmt.Fprintf(stdout, "    %-10s %s, %s, %s\n", w.Name, used, reset, age)
		}
	}
	return 0
}

func usageShow(root, pool string, stdout, stderr io.Writer) int {
	s, err := quota.Read(root, pool)
	if err != nil {
		fmt.Fprintln(stderr, "usage show:", err)
		if errors.Is(err, fs.ErrNotExist) {
			if pool == "agy" {
				fmt.Fprintln(stderr, "usage show: nothing has recorded it yet; run `hyp usage record --harness agy --model <model>`")
			} else {
				fmt.Fprintln(stderr, "usage show: nothing has recorded it yet; run `hyp usage record --harness claude` as a Claude Code status line")
			}
		}
		return 1
	}
	now := usageNow()
	names := make([]string, 0, len(s.Windows))
	newest := time.Time{}
	for n, w := range s.Windows {
		names = append(names, n)
		if w.SeenAt.After(newest) {
			newest = w.SeenAt
		}
	}
	sort.Strings(names)
	fmt.Fprintf(stdout, "pool %s: newest reading %s ago\n", pool, ago(now.Sub(newest)))
	if cfgDir, err := quota.DefaultConfigDir(); err != nil {
		fmt.Fprintf(stdout, "  mode: unknown (%v)\n", err)
	} else {
		fmt.Fprintf(stdout, "  %s\n", paceModeLine(root, cfgDir, pool, now))
	}
	for _, n := range names {
		w := s.Windows[n]
		reset := "resets " + w.ResetsAt.Format(time.RFC3339)
		if d := w.ResetsAt.Sub(now); d > 0 {
			reset += " (in " + ago(d) + ")"
		} else {
			reset += " (passed: a window that has ended)"
		}
		fmt.Fprintf(stdout, "  %-10s %5.1f%% used, %s, seen %s ago, source %s\n", n, w.Used*100, reset, ago(w.Age(now)), w.Source)
	}
	return 0
}

// ago is d as a short length of time: seconds under a minute, else whole minutes.
func ago(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return d.Round(time.Second).String()
	}
	s := d.Round(time.Minute).String()
	return strings.TrimSuffix(s, "0s")
}
