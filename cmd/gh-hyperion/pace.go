package main

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	quota "github.com/tidefox/gh-hyperion/internal/usage"
)

const paceUsage = `  gh-hyperion pace POOL MODE [--to PCT] [--window weekly|short] [--for D]
  gh-hyperion pace POOL --clear
      Sets a timed override of a pool's pacing mode (gradual, race or off; ADR 0026), or
      removes it. The pool must be one in pools.toml. The override lives in the state
      directory, where the gate reads it at every claim, and replaces the pool's configured
      mode until it lapses; then pools.toml applies again. --to PCT sets the target for the
      override, as a percent of the period's quota (above 0, at most 100; not with off);
      --window names the period it governs. --for D is how long it lasts, a duration of at
      most 24h (default 1h): there is no open-ended override. Setting and clearing are each
      journaled in the host journal. 'hyp usage show --pool p' prints the mode in force and
      whether it comes from the override or from pools.toml. Exit 1 on a failure, 2 on bad usage.
` + paceSimulateUsage

// paceNow is the clock for hyp pace; tests replace it.
var paceNow = time.Now

func paceCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "simulate" {
		return paceSimulateCmd(args[1:], stdout, stderr)
	}
	flags := flag.NewFlagSet("pace", flag.ContinueOnError)
	flags.SetOutput(stderr)
	to := flags.Float64("to", 0, "target for the override, as a percent of the period's quota")
	window := flags.String("window", "", "the period the override governs: weekly or short")
	dur := flags.String("for", "", "how long the override lasts (at most 24h; default 1h)")
	clear := flags.Bool("clear", false, "remove the pool's override")
	// Flags may come before, between or after the two positional words.
	var pos []string
	rest := args
	for {
		if err := flags.Parse(rest); err != nil {
			return 2
		}
		if flags.NArg() == 0 {
			break
		}
		pos = append(pos, flags.Arg(0))
		rest = flags.Args()[1:]
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	bad := func(msg string) int {
		fmt.Fprintln(stderr, "pace: "+msg)
		fmt.Fprintln(stderr, "usage:\n"+paceUsage)
		return 2
	}
	if *clear {
		if len(pos) != 1 || len(set) != 1 {
			return bad("--clear takes a pool and nothing else")
		}
	} else if len(pos) != 2 {
		return bad("want a pool and a mode")
	}
	pool := pos[0]
	root, err := journal.DefaultRoot()
	if err != nil {
		fmt.Fprintln(stderr, "pace:", err)
		return 1
	}
	now := paceNow()
	if *clear {
		cleared, err := quota.ClearOverride(root, pool, now)
		switch {
		case err != nil:
			fmt.Fprintln(stderr, "pace:", err)
			return 1
		case cleared:
			fmt.Fprintf(stdout, "pool %s: override cleared; the mode is from pools.toml\n", pool)
		default:
			fmt.Fprintf(stdout, "pool %s: no override to clear\n", pool)
		}
		return 0
	}

	o := quota.Override{Pool: pool, Mode: strings.ToLower(pos[1]), Window: *window, SetAt: now.UTC()}
	length := quota.DefaultOverride
	if set["for"] {
		d, err := time.ParseDuration(strings.TrimSpace(*dur))
		if err != nil || d <= 0 || d > quota.MaxOverride {
			return bad(fmt.Sprintf("--for %q must be a duration above 0 and at most %s (e.g. 2h)", *dur, quota.MaxOverride))
		}
		length = d
	}
	o.Until = o.SetAt.Add(length)
	if set["to"] {
		if !(*to > 0 && *to <= 100) {
			return bad(fmt.Sprintf("--to %v must be a percent above 0 and at most 100", *to))
		}
		if o.Mode == quota.ModeOff {
			return bad("--to has no meaning for mode off")
		}
		o.Target = *to / 100
	}
	if err := o.Validate(); err != nil {
		return bad(err.Error())
	}
	cfgDir, err := quota.DefaultConfigDir()
	if err != nil {
		fmt.Fprintln(stderr, "pace:", err)
		return 1
	}
	cfg, err := quota.LoadConfig(cfgDir)
	if err != nil {
		fmt.Fprintln(stderr, "pace:", err)
		return 1
	}
	if _, ok := cfg.Pools[pool]; !ok {
		fmt.Fprintf(stderr, "pace: pool %q is not in pools.toml (pools: %s)\n", pool, strings.Join(cfg.Names(), ", "))
		return 1
	}
	if err := quota.SetOverride(root, o); err != nil {
		fmt.Fprintln(stderr, "pace:", err)
		return 1
	}
	fmt.Fprintf(stdout, "pool %s: mode %s until %s (in %s)\n", pool, o.Mode, o.Until.Format(time.RFC3339), ago(length))
	return 0
}

// paceModeLine is the line `hyp usage show` prints for pool: the mode in force and its source.
func paceModeLine(root, cfgDir, pool string, now time.Time) string {
	cfg, err := quota.LoadConfig(cfgDir)
	if err != nil {
		return fmt.Sprintf("mode: unknown (%v)", err)
	}
	p, ok := cfg.Pools[pool]
	if !ok {
		return "mode: none (not a pool in pools.toml; claims are unpaced)"
	}
	inForce, source, o, err := quota.PoolInForce(root, p, now)
	if err != nil {
		return fmt.Sprintf("mode: unknown (%v; claims are refused)", err)
	}
	inForce = quota.WithDefaults(inForce)
	line := fmt.Sprintf("mode: %s, target %.0f%% of the %s window, source %s", inForce.Mode, inForce.Target*100, inForce.Window, source)
	if o != nil {
		line += fmt.Sprintf(" until %s (in %s); pools.toml has %s", o.Until.Format(time.RFC3339), ago(o.Until.Sub(now)), quota.WithDefaults(p).Mode)
	}
	if inForce.Shadow {
		line += " (shadow)"
	}
	return line
}
