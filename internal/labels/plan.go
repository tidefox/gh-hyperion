package labels

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// Build computes the sync plan between desired specs and live remote labels.
// When prune is false, remote labels absent from desired are reported as UNMANAGED.
// When prune is true, they are reported as PRUNE.
func Build(desired []Spec, remote []Label, prune bool) Plan {
	remoteByLower := make(map[string]Label, len(remote))
	for _, r := range remote {
		r.Color = strings.ToLower(strings.TrimPrefix(r.Color, "#"))
		remoteByLower[strings.ToLower(r.Name)] = r
	}

	matched := make(map[string]bool, len(remote))
	steps := make([]Step, 0, len(desired)+len(remote))

	for _, d := range desired {
		dCopy := d
		targetKey := strings.ToLower(d.Name)
		target, hasTarget := remoteByLower[targetKey]

		var src Label
		hasFrom := false
		if d.From != "" {
			src, hasFrom = remoteByLower[strings.ToLower(d.From)]
		}

		switch {
		case hasTarget && hasFrom:
			// Both the rename source and target exist on GitHub: refuse rather than
			// silently dropping issue associations. Mark both matched so neither is
			// listed as UNMANAGED or PRUNE.
			matched[targetKey] = true
			matched[strings.ToLower(src.Name)] = true
			tCopy := target
			steps = append(steps, Step{
				Action:  ActionConflict,
				Name:    d.Name,
				From:    src.Name,
				Current: &tCopy,
				Desired: &dCopy,
				Detail:  "both exist; merge issue associations manually",
			})

		case !hasTarget && hasFrom:
			matched[strings.ToLower(src.Name)] = true
			sCopy := src
			steps = append(steps, Step{
				Action:  ActionRename,
				Name:    d.Name,
				From:    src.Name,
				Current: &sCopy,
				Desired: &dCopy,
				Detail:  diffAttrs(src, d, false),
			})

		case hasTarget:
			matched[targetKey] = true
			tCopy := target
			detail := diffAttrs(target, d, true)
			if detail == "" {
				steps = append(steps, Step{
					Action:  ActionOK,
					Name:    d.Name,
					Current: &tCopy,
					Desired: &dCopy,
				})
			} else {
				steps = append(steps, Step{
					Action:  ActionEdit,
					Name:    d.Name,
					From:    target.Name,
					Current: &tCopy,
					Desired: &dCopy,
					Detail:  detail,
				})
			}

		default:
			steps = append(steps, Step{
				Action:  ActionCreate,
				Name:    d.Name,
				Desired: &dCopy,
			})
		}
	}

	// Remaining remote labels not referenced by any desired entry (or conflict).
	var extra []Label
	for _, r := range remote {
		if !matched[strings.ToLower(r.Name)] {
			r.Color = strings.ToLower(strings.TrimPrefix(r.Color, "#"))
			extra = append(extra, r)
		}
	}
	sort.Slice(extra, func(i, j int) bool {
		li, lj := strings.ToLower(extra[i].Name), strings.ToLower(extra[j].Name)
		if li != lj {
			return li < lj
		}
		return extra[i].Name < extra[j].Name
	})

	extraAction := ActionUnmanaged
	if prune {
		extraAction = ActionPrune
	}
	for _, r := range extra {
		rCopy := r
		steps = append(steps, Step{
			Action:  extraAction,
			Name:    r.Name,
			Current: &rCopy,
		})
	}

	return Plan{Steps: steps}
}

func diffAttrs(cur Label, want Spec, includeName bool) string {
	var parts []string
	if includeName && cur.Name != want.Name {
		parts = append(parts, fmt.Sprintf("name %q -> %q", cur.Name, want.Name))
	}
	curColor := strings.ToLower(strings.TrimPrefix(cur.Color, "#"))
	if curColor != want.Color {
		parts = append(parts, fmt.Sprintf("color #%s -> #%s", curColor, want.Color))
	}
	if cur.Description != want.Description {
		parts = append(parts, fmt.Sprintf("description %q -> %q", cur.Description, want.Description))
	}
	return strings.Join(parts, ", ")
}

// Apply executes every mutating step in plan against store: RENAME, EDIT, CREATE, and
// (only when prune is true) PRUNE. If plan has any CONFLICT it refuses before making any
// write.
func Apply(ctx context.Context, store Store, owner, repo string, plan Plan, prune bool) error {
	if plan.HasConflicts() {
		n := 0
		for _, s := range plan.Steps {
			if s.Action == ActionConflict {
				n++
			}
		}
		return fmt.Errorf("refused: %d conflict(s) must be resolved manually before applying", n)
	}

	var did []string
	fail := func(what string, err error) error {
		done := "nothing"
		if len(did) > 0 {
			done = strings.Join(did, ", ")
		}
		return fmt.Errorf("%s failed (done before it: %s): %w", what, done, err)
	}

	// Execute renames first, then edits, then creates, then prunes.
	for _, s := range plan.Steps {
		if s.Action != ActionRename {
			continue
		}
		l := Label{Name: s.Desired.Name, Color: s.Desired.Color, Description: s.Desired.Description}
		if err := store.UpdateLabel(ctx, owner, repo, s.From, l); err != nil {
			return fail("rename "+s.From+" -> "+s.Name, err)
		}
		did = append(did, "rename "+s.From+" -> "+s.Name)
	}
	for _, s := range plan.Steps {
		if s.Action != ActionEdit {
			continue
		}
		l := Label{Name: s.Desired.Name, Color: s.Desired.Color, Description: s.Desired.Description}
		curName := s.From
		if curName == "" {
			curName = s.Name
		}
		if err := store.UpdateLabel(ctx, owner, repo, curName, l); err != nil {
			return fail("edit "+s.Name, err)
		}
		did = append(did, "edit "+s.Name)
	}
	for _, s := range plan.Steps {
		if s.Action != ActionCreate {
			continue
		}
		l := Label{Name: s.Desired.Name, Color: s.Desired.Color, Description: s.Desired.Description}
		if err := store.CreateLabel(ctx, owner, repo, l); err != nil {
			return fail("create "+s.Name, err)
		}
		did = append(did, "create "+s.Name)
	}
	if prune {
		for _, s := range plan.Steps {
			if s.Action != ActionPrune {
				continue
			}
			if err := store.DeleteLabel(ctx, owner, repo, s.Name); err != nil {
				return fail("prune "+s.Name, err)
			}
			did = append(did, "prune "+s.Name)
		}
	}
	return nil
}
