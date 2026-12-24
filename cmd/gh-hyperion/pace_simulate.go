package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/ciledger"
	"github.com/tidefox/gh-hyperion/internal/journal"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const paceSimulateUsage = `  gh-hyperion pace simulate [--pool p] [--since 7d] [--to PCT] [--window weekly|short] [--json]
      Replays the journal's claims, lane costs and quota readings through the gate under each
      pacing mode (gradual, race at a target, off) and prints, per pool and mode, the claims it
      would have allowed or refused, when and why, and the quota curve that follows: each
      reading as it was and as it would have been had the refused claims never run. It never
      adds a claim, so it cannot say what the operator would have done instead. --since is a
      duration (7d, 48h), a date or a timestamp (default 7d). --to is the target of gradual and
      race, as a percent of the period's quota (default: the pool's own); --window the period
      the modes govern (default: the pool's own). The pool defaults to every pool in pools.toml
      that has claims in the period. --json prints the same as one JSON object, for the
      terminal UI's pacing panel. It reads the journals and the pool snapshots only and writes
      nothing. Exit 1 on a failure, 2 on bad usage. (A pool named simulate is reached by
      'hyp pace -- simulate MODE'.)`

func paceSimulateCmd(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("pace simulate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	pool := flags.String("pool", "", "the pool to replay (default: every pool with claims)")
	since := flags.String("since", "7d", "how far back to replay: a duration, a date or a timestamp")
	to := flags.Float64("to", 0, "target of gradual and race, as a percent of the period's quota")
	window := flags.String("window", "", "the period the modes govern: weekly or short")
	asJSON := flags.Bool("json", false, "print one JSON object")
	bad := func(msg string) int {
		fmt.Fprintln(stderr, "pace simulate: "+msg)
		fmt.Fprintln(stderr, "usage:\n"+paceSimulateUsage)
		return 2
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		return bad("takes no positional arguments")
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["to"] && !(*to > 0 && *to <= 100) {
		return bad(fmt.Sprintf("--to %v must be a percent above 0 and at most 100", *to))
	}
	if set["window"] && *window != quota.WindowWeekly && *window != quota.WindowShort {
		return bad(fmt.Sprintf("--window %q must be weekly or short", *window))
	}
	now := paceNow().UTC()
	from, err := ciledger.ParseSince(*since, now)
	if err != nil {
		return bad(err.Error())
	}
	root, err := journal.DefaultRoot()
	if err != nil {
		fmt.Fprintln(stderr, "pace simulate:", err)
		return 1
	}
	cfgDir, err := quota.DefaultConfigDir()
	if err != nil {
		fmt.Fprintln(stderr, "pace simulate:", err)
		return 1
	}
	cfg, err := quota.LoadConfig(cfgDir)
	if err != nil {
		fmt.Fprintln(stderr, "pace simulate:", err)
		return 1
	}
	rep, err := quota.SimulateHost(root, cfg, *pool, quota.SimOptions{
		Since: from, Until: now, Window: *window, Target: *to / 100,
	})
	if err != nil {
		fmt.Fprintln(stderr, "pace simulate:", err)
		return 1
	}
	if *asJSON {
		if rep.Pools == nil {
			rep.Pools = []quota.SimPool{}
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintln(stderr, "pace simulate:", err)
			return 1
		}
		return 0
	}
	printPaceSimulation(stdout, rep, len(cfg.Pools) == 0)
	return 0
}

func printPaceSimulation(w io.Writer, rep quota.SimReport, noPools bool) {
	fmt.Fprintf(w, "pace simulate: %s to %s\n", rep.Since.Format(time.RFC3339), rep.Until.Format(time.RFC3339))
	if noPools {
		fmt.Fprintln(w, "no pool in pools.toml: claims run unpaced, so there is nothing to replay")
	} else if len(rep.Pools) == 0 {
		fmt.Fprintln(w, "no claims in the period")
	}
	for _, p := range rep.Pools {
		fmt.Fprintf(w, "\npool %s (%s), governed window %s: %d claims\n", p.Pool, p.Harness, p.Window, p.Claims)
		for _, m := range p.Modes {
			title := m.Mode
			if m.Mode != quota.ModeOff {
				title += fmt.Sprintf(" at %.0f%%", m.Target*100)
			}
			fmt.Fprintf(w, "  mode %s: %d allowed, %d refused", title, m.Allowed, m.Refused)
			if m.Refused > 0 {
				fmt.Fprintf(w, ", %.1f%% of the quota not spent", m.Avoided*100)
			}
			fmt.Fprintln(w)
			for _, d := range m.Decisions {
				fmt.Fprintf(w, "    %s  %-7s %s/%s  used %.1f%% + cost %.1f%% vs %.1f%%, %d running\n",
					d.Time.Format(time.RFC3339), d.Verdict, d.Project, d.Item, d.Used*100, d.Cost*100, d.Limit*100, d.Running)
				if d.Reason != "" {
					fmt.Fprintf(w, "      %s\n", d.Reason)
				}
			}
			if len(m.Curve) > 0 {
				fmt.Fprintf(w, "    curve (%s, as read / as it would have been):\n", p.Window)
				for _, c := range m.Curve {
					fmt.Fprintf(w, "      %s  %5.1f%%  %5.1f%%\n", c.Time.Format(time.RFC3339), c.Actual*100, c.Simulated*100)
				}
			}
		}
	}
	if len(rep.Skipped) > 0 {
		fmt.Fprintln(w, "\nnot replayed:")
		for _, s := range rep.Skipped {
			fmt.Fprintf(w, "  %s  %s/%s  %s\n", s.Time.Format(time.RFC3339), s.Project, s.Item, strings.TrimSpace(s.Reason))
		}
	}
}
