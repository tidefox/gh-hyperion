package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/settings"
	"github.com/tidefox/gh-hyperion/internal/tui"
)

// What the UI's Settings view shows (tui.Options.Settings): the rows of hyp settings, each with
// what it does and what keeps a change from taking effect, and the project's policy.

// uiSettings reads them for the project at dir, anew on every call.
func uiSettings(dir string) func() (tui.SettingsData, error) {
	return func() (tui.SettingsData, error) {
		var data tui.SettingsData
		root, name, jr, err := foremanProject(dir)
		if err != nil {
			return data, err
		}
		list, err := listSettings(root, name, jr, clock())
		if err != nil {
			return data, err
		}
		a, path, err := loadProject(root)
		if err != nil {
			return data, err
		}
		run, held, err := foreman.ReadRun(jr, name)
		if err != nil {
			return data, err
		}
		width := 0 // the running foreman's --max-lanes, 0 when it had none
		known := false
		if held {
			width, known = runWidthFlag(filepath.Join(jr.Root, name, "foreman.log"), run.Since)
		}
		for _, s := range list {
			row := tui.Setting{Key: s.Key, Value: s.Value, Source: s.Source, About: settingAbout(s.Key), Choices: settings.Choices(s.Key)}
			if filepath.IsAbs(s.Source) {
				row.Path, row.Source = s.Source, filepath.Base(s.Source)
			}
			var notes []string
			if v, ok := strings.CutPrefix(s.Source, sourceEnv); ok {
				notes = append(notes, v+" is set here, and wins over the setting")
			}
			if until, ok := strings.CutPrefix(s.Source, "override until "); ok {
				pool := strings.TrimPrefix(s.Key[:strings.LastIndex(s.Key, ".")], "pools.")
				row.Source = "pace override"
				notes = append(notes, "a pace override wins until "+until+"; `hyp pace "+pool+" --clear` ends it")
			}
			if held {
				switch s.Key {
				case settings.Model:
					notes = append(notes, nextStartNote(s.Value, run.Model))
				case settings.Effort:
					notes = append(notes, nextStartNote(s.Value, run.Effort))
				case settings.Lanes:
					switch {
					case width > 0:
						notes = append(notes, "the running foreman was given --max-lanes "+strconv.Itoa(width)+": a change waits for its next start")
					case !known && run.MaxLanes > 0 && strconv.Itoa(run.MaxLanes) != s.Value:
						notes = append(notes, "the running foreman started "+strconv.Itoa(run.MaxLanes)+" wide; a --max-lanes flag would keep that until its next start")
					}
				}
			}
			row.Note = strings.Join(notes, "; ")
			data.Host = append(data.Host, row)
		}
		data.Policy, err = policySettings(a, path)
		return data, err
	}
}

// nextStartNote is what a running foreman does with its model or effort: it read them when it
// started.
func nextStartNote(value, running string) string {
	if running != value {
		return "the running foreman uses " + orElseDefault(running) + " until its next start"
	}
	return "a change takes effect at the next foreman start"
}

func orElseDefault(v string) string {
	if v == "" {
		return "the harness's default"
	}
	return v
}

var startWidth = regexp.MustCompile(`, max (\d+) lanes`)

// runWidthFlag is the --max-lanes of the run that started at since, as its start line names it,
// 0 when it had none; known is false when the log has no start line of that run.
func runWidthFlag(log string, since time.Time) (width int, known bool) {
	for _, msg := range runLog(log, since) {
		if !strings.HasPrefix(msg, "started: ") {
			continue
		}
		if m := startWidth.FindStringSubmatch(msg); m != nil {
			width, _ = strconv.Atoi(m[1])
		}
		return width, true
	}
	return 0, false
}

// settingAbout says in a few words what a host setting does.
func settingAbout(key string) string {
	switch key {
	case settings.Model:
		return "the model of every claim; auto picks one by item"
	case settings.Effort:
		return "the effort level of the lanes it claims"
	case settings.Lanes:
		return "how many lanes this host runs at once"
	case settings.HarnessOrder:
		return "which harness claims use; the first available wins"
	}
	pool, field := key[:max(0, strings.LastIndex(key, "."))], key[strings.LastIndex(key, ".")+1:]
	pool = strings.TrimPrefix(pool, "pools.")
	switch field {
	case "mode":
		return "how pool " + pool + " paces claims"
	case "target":
		return "the share of its quota pool " + pool + " may use (a fraction)"
	case "shadow":
		return "when true, pool " + pool + " journals its decision and admits every claim"
	}
	return ""
}

// policySettings are the keys of the adapter that say what a lane may do and what reaches the
// base branch. They are shown only: a change is a pull request (ADR 0019). Nothing secret is
// among them.
func policySettings(a *adapter.Adapter, path string) ([]tui.Setting, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return nil, err
	}
	raw := map[string]map[string]any{} // which keys the file itself holds: the rest are defaults
	for k, v := range doc {
		if t, ok := v.(map[string]any); ok {
			raw[k] = t
		}
	}
	list := func(v []string) string {
		if len(v) == 0 {
			return "none"
		}
		return strings.Join(v, ", ")
	}
	var out []tui.Setting
	for _, p := range []struct{ key, value, about string }{
		{"project.board", a.Project.Board, "the GitHub Project the items are on"},
		{"project.base", a.Project.Base, "what a lane's branch starts from"},
		{"project.max_lanes", strconv.Itoa(a.Project.MaxLanes), "the most lanes on all hosts together"},
		{"commands.verify", a.Commands.Verify, "what must pass before a lane's turn ends as done"},
		{"commands.pre_pr", a.Commands.PrePR, "what runs before a push"},
		{"gates.human", list(a.Gates.Human), "labels the foreman never advances by itself"},
		{"merge.auto", orOff(a.Merge.Auto), "the method hyp may arm auto-merge with"},
		{"rebase.auto", strconv.FormatBool(a.Rebase.Auto), "whether the foreman rebases out-of-date pull requests"},
		{"review.reviewers", list(a.Review.Reviewers), "who is asked to review a lane's pull request"},
		{"review.reviewer", a.Review.Reviewer, "the model that reads a head commit before the push"},
		{"deadlines.ci_minutes", strconv.Itoa(a.Deadlines.CIMinutes), "the longest wait for CI"},
		{"deadlines.lane_turn_minutes", strconv.Itoa(a.Deadlines.LaneTurnMinutes), "the longest one lane turn"},
		{"attribution.enabled", strconv.FormatBool(a.Attribution.Enabled), "whether AI-assisted commits carry a trailer"},
		{"lab.conversation", strconv.FormatBool(a.Lab.Conversation), "the conductor and lane notes in the UI"},
	} {
		s := tui.Setting{Key: p.key, Value: p.value, About: p.about, Source: "default"}
		table, key, _ := strings.Cut(p.key, ".")
		if _, ok := raw[table][key]; ok {
			s.Source, s.Path = adapter.FileName, path
		}
		out = append(out, s)
	}
	return out, nil
}

func orOff(v string) string {
	if v == "" {
		return "off"
	}
	return v
}
