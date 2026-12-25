package board

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Report says what Setup did. Changes are what it wrote, or with DryRun would write; Notes are
// what it left alone and a person may want to act on.
type Report struct {
	Changes []string
	Notes   []string
}

// statusColors are the colors the Status options Setup adds get.
var statusColors = map[string]string{
	Inbox: "GRAY", Ready: "BLUE", InProgress: "YELLOW", InReview: "PURPLE", NeedsYou: "RED", Done: "GREEN",
}

// newFieldSpec is a field Setup creates when the project has none of that name, and the types
// an existing one may have.
type newFieldSpec struct {
	name     string
	dataType string
	options  []string // for a single select; the colors cycle
	accepts  func(dataType string) bool
	wants    string // what an existing field of another type should have been
}

var setupFields = []newFieldSpec{
	{"Lane", "TEXT", nil, func(t string) bool { return t == "TEXT" || t == "NUMBER" || t == "SINGLE_SELECT" }, "text, number or single select"},
	{"Priority", "SINGLE_SELECT", []string{"P0", "P1", "P2", "P3"}, func(t string) bool { return t == "TEXT" || t == "NUMBER" || t == "SINGLE_SELECT" }, "single select, text or number"},
	{"Size", "SINGLE_SELECT", DefaultSizes, func(t string) bool { return t == "TEXT" || t == "SINGLE_SELECT" }, "single select or text"},
	{"Tier", "SINGLE_SELECT", Tiers, func(t string) bool { return t == "SINGLE_SELECT" }, "single select"},
}

var optionColors = []string{"GRAY", "BLUE", "GREEN", "YELLOW", "ORANGE", "RED", "PINK", "PURPLE"}

const statusUseQuery = `
query StatusUse($project: ID!, $after: String) {
  node(id: $project) {
    ... on ProjectV2 {
      items(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes { status: fieldValueByName(name: "Status") { ... on ProjectV2ItemFieldSingleSelectValue { optionId } } }
      }
    }
  }
}
`

const createFieldMutation = `
mutation CreateField($project: ID!, $name: String!, $type: ProjectV2CustomFieldType!, $options: [ProjectV2SingleSelectFieldOptionInput!]) {
  createProjectV2Field(input: {projectId: $project, name: $name, dataType: $type, singleSelectOptions: $options}) {
    projectV2Field { ... on ProjectV2FieldCommon { id } }
  }
}
`

const updateFieldMutation = `
mutation UpdateField($field: ID!, $options: [ProjectV2SingleSelectFieldOptionInput!]) {
  updateProjectV2Field(input: {fieldId: $field, singleSelectOptions: $options}) {
    projectV2Field { ... on ProjectV2FieldCommon { id } }
  }
}
`

// optionInput is an option as the mutations take it. An existing option carries its ID, which
// is what keeps the value of every item that holds it.
type optionInput struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

// Setup makes the project's board what Hyperion needs: a Status field with the six statuses,
// and Lane, Priority, Size and Tier fields. It changes only what is missing, so it can run again,
// and it never removes an option an item holds. An existing Tier field gains the options of
// Tiers it lacks and keeps all it has; existing Lane, Priority and Size fields are left alone.
//
// Status options are matched to the six without regard to case ("In Progress" becomes
// "In progress", keeping its ID and its items). Any other option is removed if no item holds
// it, and kept, with a note, if one does. Existing options keep their order; missing ones are
// added at the end. A field that exists with a type Hyperion cannot use is an error, found
// before anything is written. On a failed write the Report holds what was done before it.
func Setup(ctx context.Context, cfg Config) (*Report, error) {
	return SetupWith(ctx, cfg, SetupOptions{})
}

// SetupOptions changes what SetupWith does from what Setup does.
type SetupOptions struct {
	DryRun     bool // read and report, write nothing
	KeepUnused bool // keep, with a note, the Status options no item holds
}

// SetupWith is Setup with options.
func SetupWith(ctx context.Context, cfg Config, o SetupOptions) (*Report, error) {
	g, err := newGitHub(cfg)
	if err != nil {
		return nil, err
	}
	p, err := g.project(ctx)
	if err != nil {
		return nil, err
	}
	byName := map[string]projectField{}
	for _, f := range p.Fields.Nodes {
		if _, dup := byName[f.Name]; !dup {
			byName[f.Name] = f
		}
	}
	status, haveStatus := byName["Status"]
	if haveStatus && status.DataType != "SINGLE_SELECT" {
		return nil, fmt.Errorf("board %s: the project's Status field is %s, not a single select; Hyperion cannot change a field's type", g.spec, status.DataType)
	}
	for _, sp := range setupFields {
		if f, ok := byName[sp.name]; ok && !sp.accepts(f.DataType) {
			return nil, fmt.Errorf("board %s: the project's %s field is %s; Hyperion needs a %s field", g.spec, sp.name, f.DataType, sp.wants)
		}
	}

	rep := &Report{}
	// Status.
	var used map[string]int
	if haveStatus && hasExtra(status.Options) {
		if used, err = g.statusUse(ctx, p.ID); err != nil {
			return nil, err
		}
	}
	want, changes, notes := planStatus(status.Options, used, o.KeepUnused)
	rep.Notes = append(rep.Notes, notes...)
	// Every write goes through create or update, so a dry run sends none.
	create := func(name, dataType string, opts []optionInput) error {
		if o.DryRun {
			return nil
		}
		return g.createField(ctx, p.ID, name, dataType, opts)
	}
	update := func(name, field string, opts []optionInput) error {
		if o.DryRun {
			return nil
		}
		if err := g.do(ctx, "UpdateField", updateFieldMutation, map[string]any{"field": field, "options": opts}, &json.RawMessage{}); err != nil {
			return fmt.Errorf("board %s: update the %s field: %w", g.spec, name, err)
		}
		return nil
	}
	switch {
	case !haveStatus:
		if err := create("Status", "SINGLE_SELECT", want); err != nil {
			return rep, err
		}
		rep.Changes = append(rep.Changes, "Status: created with "+strings.Join(Statuses, ", "))
	case len(changes) > 0:
		if err := update("Status", status.ID, want); err != nil {
			return rep, err
		}
		rep.Changes = append(rep.Changes, changes...)
	}
	// Lane, Priority, Size and Tier.
	for _, sp := range setupFields {
		if f, ok := byName[sp.name]; ok {
			if sp.name != "Tier" {
				continue
			}
			want, added := planTier(f.Options)
			if len(added) == 0 {
				continue
			}
			if err := update("Tier", f.ID, want); err != nil {
				return rep, err
			}
			rep.Changes = append(rep.Changes, "Tier: added "+pluralWord(len(added), "option")+" "+strings.Join(added, ", "))
			continue
		}
		var opts []optionInput
		for i, o := range sp.options {
			opts = append(opts, optionInput{Name: o, Color: optionColors[i%len(optionColors)]})
		}
		if err := create(sp.name, sp.dataType, opts); err != nil {
			return rep, err
		}
		what := strings.ToLower(strings.ReplaceAll(sp.dataType, "_", " "))
		if len(sp.options) > 0 {
			what += " with " + strings.Join(sp.options, ", ")
		}
		rep.Changes = append(rep.Changes, fmt.Sprintf("%s: created (%s)", sp.name, what))
	}
	return rep, nil
}

// planTier returns the options an existing Tier field should have after setup: every one it
// has, unchanged, then each of Tiers it lacks. added names the latter. A name that differs only
// in case counts as present, as SetTier matches it.
func planTier(have []fieldOption) (want []optionInput, added []string) {
	for _, o := range have {
		color := o.Color
		if color == "" {
			color = "GRAY"
		}
		want = append(want, optionInput{ID: o.ID, Name: o.Name, Color: color, Description: o.Description})
	}
	for i, t := range Tiers {
		if slices.ContainsFunc(have, func(o fieldOption) bool { return strings.EqualFold(o.Name, t) }) {
			continue
		}
		added = append(added, t)
		want = append(want, optionInput{Name: t, Color: optionColors[i%len(optionColors)]})
	}
	return want, added
}

func hasExtra(opts []fieldOption) bool {
	for _, o := range opts {
		if _, ok := matchStatus(o.Name); !ok {
			return true
		}
	}
	return false
}

func matchStatus(name string) (string, bool) {
	for _, st := range Statuses {
		if strings.EqualFold(st, name) {
			return st, true
		}
	}
	return "", false
}

// planStatus returns the options the Status field should have after setup, the changes that
// takes (none if the field already is right) and notes on options it keeps. used counts the
// items holding each option ID. keepUnused keeps the extra options no item holds too.
func planStatus(have []fieldOption, used map[string]int, keepUnused bool) (want []optionInput, changes, notes []string) {
	// An exact name claims its status first, then a name that differs in case; the first
	// option for a status wins and a second one is an extra.
	claimed := map[int]string{}
	taken := map[string]bool{}
	for _, exact := range []bool{true, false} {
		for i, o := range have {
			st, ok := matchStatus(o.Name)
			if _, done := claimed[i]; done || !ok || taken[st] || (exact && o.Name != st) {
				continue
			}
			claimed[i], taken[st] = st, true
		}
	}
	var removed []string
	for i, o := range have {
		color := o.Color
		if color == "" {
			color = "GRAY"
		}
		if st, ok := claimed[i]; ok {
			if o.Name != st {
				changes = append(changes, fmt.Sprintf("Status: renamed option %q to %q", o.Name, st))
			}
			want = append(want, optionInput{ID: o.ID, Name: st, Color: color, Description: o.Description})
			continue
		}
		if n := used[o.ID]; n > 0 {
			notes = append(notes, fmt.Sprintf("Status: kept option %q, which %s hold; move them to a status, then run setup again to remove it", o.Name, plural(n, "item")))
			want = append(want, optionInput{ID: o.ID, Name: o.Name, Color: color, Description: o.Description})
			continue
		}
		if keepUnused {
			notes = append(notes, fmt.Sprintf("Status: kept unused option %q", o.Name))
			want = append(want, optionInput{ID: o.ID, Name: o.Name, Color: color, Description: o.Description})
			continue
		}
		removed = append(removed, strconv.Quote(o.Name))
	}
	if len(removed) > 0 {
		changes = append(changes, "Status: removed unused "+pluralWord(len(removed), "option")+" "+strings.Join(removed, ", "))
	}
	var added []string
	for _, st := range Statuses {
		if !taken[st] {
			added = append(added, st)
			want = append(want, optionInput{Name: st, Color: statusColors[st]})
		}
	}
	if len(added) > 0 {
		changes = append(changes, "Status: added "+pluralWord(len(added), "option")+" "+strings.Join(added, ", "))
	}
	return want, changes, notes
}

func plural(n int, word string) string { return fmt.Sprintf("%d %s", n, pluralWord(n, word)) }

func pluralWord(n int, word string) string {
	if n == 1 {
		return word
	}
	if word == "item" {
		return "items"
	}
	return word + "s"
}

// statusUse counts, by option ID, the items that hold a Status option. Archived items count:
// removing an option clears their value too.
func (g *GitHub) statusUse(ctx context.Context, project string) (map[string]int, error) {
	used := map[string]int{}
	after := (*string)(nil)
	for page := 0; page < maxPages; page++ {
		var out struct {
			Node *struct {
				Items struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []struct {
						Status *struct {
							OptionID string `json:"optionId"`
						} `json:"status"`
					} `json:"nodes"`
				} `json:"items"`
			} `json:"node"`
		}
		if err := g.do(ctx, "StatusUse", statusUseQuery, map[string]any{"project": project, "after": after}, &out); err != nil {
			return nil, fmt.Errorf("board %s: count the items using each status: %w", g.spec, err)
		}
		if out.Node == nil {
			return nil, fmt.Errorf("board %s: project %s is gone", g.spec, project)
		}
		for _, n := range out.Node.Items.Nodes {
			if n.Status != nil && n.Status.OptionID != "" {
				used[n.Status.OptionID]++
			}
		}
		if !out.Node.Items.PageInfo.HasNextPage {
			return used, nil
		}
		cursor := out.Node.Items.PageInfo.EndCursor
		after = &cursor
	}
	return nil, fmt.Errorf("board %s: more than %d pages of items", g.spec, maxPages)
}

func (g *GitHub) createField(ctx context.Context, project, name, dataType string, opts []optionInput) error {
	vars := map[string]any{"project": project, "name": name, "type": dataType, "options": nil}
	if len(opts) > 0 {
		vars["options"] = opts
	}
	if err := g.do(ctx, "CreateField", createFieldMutation, vars, &json.RawMessage{}); err != nil {
		return fmt.Errorf("board %s: create the %s field: %w", g.spec, name, err)
	}
	return nil
}
