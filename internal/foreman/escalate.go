package foreman

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// Escalation describes a routed lane moving up one model class after repeated failure.
type Escalation struct {
	FromClass string `json:"from_class"`
	ToClass   string `json:"to_class"`
	FromModel string `json:"from_model,omitempty"`
	ToModel   string `json:"to_model"`
	Kind      string `json:"kind"`
	Reason    string `json:"reason"`
}

// EscalateText is the prompt given to a lane restarted on a higher model class. What failed
// is in .hyperion/brief.md, which `hyp brief` rewrites first.
func EscalateText(fromClass, toClass, kind string) string {
	return fmt.Sprintf("Hyperion escalated this lane from %s to %s (%s). .hyperion/brief.md was just rewritten with the history and last failure: read it, fix what failed, commit, and end your turn. Do not wait for CI; the foreman wakes you again.", fromClass, toClass, kind)
}

// currentRoutingState derives the lane's routing flag, current model and current model class
// from its journal (latest claim plus any subsequent escalate entries) overlaid with any
// explicit fields on f. A pinned lane (class "pinned" or routed == false) never escalates.
func currentRoutingState(f Facts) (routed bool, model, class, harness string) {
	if i := LastClaim(f.Entries); i >= 0 {
		c := f.Entries[i]
		if r, ok := c.Fields["routed"].(bool); ok && r {
			routed = true
		}
		model = str(c, "model")
		class = str(c, "model_class")
		harness = str(c, "harness")
		for _, e := range f.Entries[i+1:] {
			if e.Kind != lanerec.KindEscalate {
				continue
			}
			if m := str(e, "to_model"); m != "" {
				model = m
			} else if m := str(e, "model"); m != "" {
				model = m
			}
			if cl := str(e, "to_class"); cl != "" {
				class = cl
			} else if cl := str(e, "model_class"); cl != "" {
				class = cl
			}
		}
	}
	if f.Routed {
		routed = true
	}
	if strings.TrimSpace(f.Model) != "" {
		model = strings.TrimSpace(f.Model)
	}
	if strings.TrimSpace(f.ModelClass) != "" {
		class = strings.TrimSpace(f.ModelClass)
	}
	if strings.TrimSpace(f.Harness) != "" {
		harness = strings.TrimSpace(f.Harness)
	}
	if strings.EqualFold(class, lanerec.ModelClassPinned) {
		routed = false
	}
	return routed, model, class, harness
}

// shouldEscalate reports whether a routed lane should move up one model class for this
// failure rather than taking another wake or going to Needs you:
//   - Pinned lanes (routed == false) never escalate.
//   - Red CI (ci_failed): escalates on the second red run (at least 1 prior ci_failed wake
//     since the latest claim, Needs you, or escalation).
//   - Choked (choked): escalates when out of choke wakes (d.Wakes >= MaxWakes).
//   - No other failure kind triggers escalation, and escalation happens only when
//     [models.<harness>] maps a strictly higher class and different concrete model.
func shouldEscalate(f Facts, kind string, d Decision, reason string) (Escalation, bool) {
	routed, curModel, curClass, harness := currentRoutingState(f)
	if !routed {
		return Escalation{}, false
	}
	var escReason string
	switch kind {
	case watch.KindCIFailed:
		if d.Wakes < 1 {
			return Escalation{}, false
		}
		if d.Wakes == 1 {
			escReason = fmt.Sprintf("red in CI twice on %s: %s", curClass, reason)
		} else {
			escReason = fmt.Sprintf("red in CI %d times on %s: %s", d.Wakes+1, curClass, reason)
		}
	case KindChoked:
		if d.Wakes < MaxWakes {
			return Escalation{}, false
		}
		escReason = fmt.Sprintf("out of choke wakes on %s (%s): %s", curClass, d.Reason, reason)
	default:
		return Escalation{}, false
	}
	nextModel, nextClass, ok := lane.NextModelClass(f.Models, harness, curClass, curModel)
	if !ok {
		return Escalation{}, false
	}
	return Escalation{
		FromClass: curClass,
		ToClass:   nextClass,
		FromModel: curModel,
		ToModel:   nextModel,
		Kind:      kind,
		Reason:    escReason,
	}, true
}

// RecordEscalate updates a routed lane's authoritative record (and worktree copy) to
// toClass/toModel with a fresh launch configuration and appends an "escalate" entry to its
// journal. Pinned lanes are refused. Calling it again for the same escalation is a no-op
// returning recorded=false.
func RecordEscalate(jr *journal.Journal, project, item, toClass, toModel, kind, reason string) (Escalation, bool, error) {
	canonClass, ok := lane.IsModelClass(toClass)
	if !ok {
		return Escalation{}, false, fmt.Errorf("unknown model class %q (use %s)", toClass, strings.Join(lane.ModelClasses, ", "))
	}
	toModel = strings.TrimSpace(toModel)
	if err := lane.CheckModel(toModel); err != nil {
		return Escalation{}, false, err
	}
	if err := ValidKind(kind); err != nil {
		return Escalation{}, false, err
	}
	rec, err := lanerec.ReadState(jr, project, item)
	if err != nil {
		return Escalation{}, false, err
	}
	entries, err := jr.Read(project, item)
	if err != nil {
		return Escalation{}, false, err
	}
	routed := rec.Routed
	if !routed {
		if i := LastClaim(entries); i >= 0 {
			if r, ok := entries[i].Fields["routed"].(bool); ok && r {
				routed = true
			}
		}
	}
	if !routed || strings.EqualFold(rec.ModelClass, lanerec.ModelClassPinned) {
		return Escalation{}, false, errors.New("cannot escalate a pinned lane (escalation applies to routed lanes only)")
	}
	// Repeatable: if the lane already moved to this exact class and model in its latest
	// escalate entry for this kind, do nothing.
	if rec.ModelClass == canonClass && rec.Model == toModel {
		run := Run(entries)
		for i := len(run) - 1; i >= 0; i-- {
			if run[i].Kind == lanerec.KindEscalate {
				if str(run[i], "to_class") == canonClass && str(run[i], "to_model") == toModel && str(run[i], "failure_kind") == kind {
					return Escalation{
						FromClass: str(run[i], "from_class"),
						ToClass:   canonClass,
						FromModel: str(run[i], "from_model"),
						ToModel:   toModel,
						Kind:      kind,
						Reason:    str(run[i], "reason"),
					}, false, nil
				}
				break
			}
		}
	}
	fromClass, validFrom := lane.IsModelClass(rec.ModelClass)
	if !validFrom {
		return Escalation{}, false, fmt.Errorf("lane %s has non-escalatable model class %q", item, rec.ModelClass)
	}
	if slices.Index(lane.ModelClasses, canonClass) <= slices.Index(lane.ModelClasses, fromClass) {
		return Escalation{}, false, fmt.Errorf("escalation target class %q must be higher than current class %q", canonClass, fromClass)
	}

	fromModel := rec.Model
	rec.Model = toModel
	rec.ModelClass = canonClass
	rec.Routed = true
	if rec.Launch.Env == nil {
		rec.Launch.Env = map[string]string{}
	}
	rec.Launch.Env["HYPERION_MODEL"] = toModel
	if rec.Harness == "claude" {
		session, err := lane.NewSession()
		if err != nil {
			return Escalation{}, false, err
		}
		rec.Session = session
		rec.Launch.Argv = updateFlagValue(rec.Launch.Argv, "--session-id", session)
	}
	rec.Launch.Argv = updateFlagValue(rec.Launch.Argv, "--model", toModel)

	if err := lanerec.Save(jr, rec); err != nil {
		return Escalation{}, false, err
	}
	esc := Escalation{
		FromClass: fromClass,
		ToClass:   canonClass,
		FromModel: fromModel,
		ToModel:   toModel,
		Kind:      kind,
		Reason:    strings.TrimSpace(reason),
	}
	fields := map[string]any{
		"from_class":   esc.FromClass,
		"to_class":     esc.ToClass,
		"from_model":   esc.FromModel,
		"to_model":     esc.ToModel,
		"model":        esc.ToModel,
		"model_class":  esc.ToClass,
		"failure_kind": esc.Kind,
		"reason":       esc.Reason,
	}
	if _, err := jr.Append(project, item, lanerec.KindEscalate, fields); err != nil {
		return Escalation{}, false, err
	}
	return esc, true, nil
}

func updateFlagValue(argv []string, flagName, value string) []string {
	out := append([]string(nil), argv...)
	for i := 0; i < len(out)-1; i++ {
		if out[i] == flagName {
			out[i+1] = value
			return out
		}
	}
	return out
}
