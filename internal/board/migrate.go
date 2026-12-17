package board

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultVerifyWait    = 2 * time.Second
	defaultVerifyRetries = 2
)

// MigrateOptions configures Migrate.
type MigrateOptions struct {
	From          Spec
	To            Spec
	Token         string
	API           string        // GraphQL endpoint; DefaultAPI when empty
	HTTP          *http.Client  // http.DefaultClient when nil
	DryRun        bool          // plan and report without writing to GitHub
	Remove        bool          // remove source cards after verify passes
	VerifyWait    time.Duration // wait before re-reading on verify mismatch (0 -> 2s, <0 -> no wait)
	VerifyRetries int           // re-reads after VerifyWait on verify mismatch (0 -> 2, <0 -> 0)
}

// MigrateDraft records a draft recreated as a new draft in the target project.
type MigrateDraft struct {
	SourceID string `json:"source_id"`
	TargetID string `json:"target_id,omitempty"`
	Title    string `json:"title"`
}

// MigrateReport summarizes a board migration or dry-run plan.
type MigrateReport struct {
	From       string         `json:"from"`
	To         string         `json:"to"`
	DryRun     bool           `json:"dry_run,omitempty"`
	Fields     []string       `json:"fields,omitempty"`
	Added      int            `json:"added"`
	Updated    int            `json:"updated"`
	Unchanged  int            `json:"unchanged"`
	Drafts     []MigrateDraft `json:"drafts,omitempty"`
	Verified   bool           `json:"verified"`
	Mismatches []string       `json:"mismatches,omitempty"`
	Removed    int            `json:"removed"`
	NotCopied  []string       `json:"not_copied"`
	Notes      []string       `json:"notes,omitempty"`
}

var migrateNotCopied = []string{
	"views (layout, grouping, filters)",
	"project built-in workflows",
}

const migrateItemsQuery = `
query MigrateItems($project: ID!, $after: String) {
  node(id: $project) {
    ... on ProjectV2 {
      items(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id
          type
          isArchived
          content {
            ... on DraftIssue { contentId: id title body }
            ... on Issue { contentId: id title body number url repository { nameWithOwner } }
            ... on PullRequest { contentId: id title body number url repository { nameWithOwner } }
          }
          fieldValues(first: 100) {
            nodes {
              ... on ProjectV2ItemFieldSingleSelectValue {
                name
                field { ... on ProjectV2FieldCommon { id name dataType } }
              }
              ... on ProjectV2ItemFieldTextValue {
                text
                field { ... on ProjectV2FieldCommon { id name dataType } }
              }
              ... on ProjectV2ItemFieldNumberValue {
                number
                field { ... on ProjectV2FieldCommon { id name dataType } }
              }
              ... on ProjectV2ItemFieldDateValue {
                date
                field { ... on ProjectV2FieldCommon { id name dataType } }
              }
              ... on ProjectV2ItemFieldIterationValue {
                title
                field { ... on ProjectV2FieldCommon { id name dataType } }
              }
            }
          }
        }
      }
    }
  }
}
`

const migrateCreateFieldMutation = `
mutation CreateField($project: ID!, $name: String!, $type: ProjectV2CustomFieldType!, $options: [ProjectV2SingleSelectFieldOptionInput!]) {
  createProjectV2Field(input: {projectId: $project, name: $name, dataType: $type, singleSelectOptions: $options}) {
    projectV2Field {
      ... on ProjectV2FieldCommon { id name dataType }
      ... on ProjectV2SingleSelectField { options { id name color description } }
    }
  }
}
`

const migrateUpdateFieldMutation = `
mutation UpdateField($field: ID!, $options: [ProjectV2SingleSelectFieldOptionInput!]) {
  updateProjectV2Field(input: {fieldId: $field, singleSelectOptions: $options}) {
    projectV2Field {
      ... on ProjectV2FieldCommon { id name dataType }
      ... on ProjectV2SingleSelectField { options { id name color description } }
    }
  }
}
`

const addItemMutation = `
mutation AddItem($project: ID!, $content: ID!) {
  addProjectV2ItemById(input: {projectId: $project, contentId: $content}) {
    item { id }
  }
}
`

const setItemFieldMutation = `
mutation SetItemField($project: ID!, $item: ID!, $field: ID!, $value: ProjectV2FieldValue!) {
  updateProjectV2ItemFieldValue(input: {
    projectId: $project, itemId: $item, fieldId: $field, value: $value
  }) {
    projectV2Item { id }
  }
}
`

const archiveItemMutation = `
mutation ArchiveItem($project: ID!, $item: ID!) {
  archiveProjectV2Item(input: {projectId: $project, itemId: $item}) {
    item { id }
  }
}
`

const unarchiveItemMutation = `
mutation UnarchiveItem($project: ID!, $item: ID!) {
  unarchiveProjectV2Item(input: {projectId: $project, itemId: $item}) {
    item { id }
  }
}
`

const deleteItemMutation = `
mutation DeleteItem($project: ID!, $item: ID!) {
  deleteProjectV2Item(input: {projectId: $project, itemId: $item}) {
    deletedItemId
  }
}
`

// migrateFieldValue is one custom field value read from a project item.
type migrateFieldValue struct {
	FieldName string
	DataType  string
	Text      string  // SINGLE_SELECT option name, TEXT, or DATE
	Number    float64 // NUMBER
	HasNumber bool
}

func (v migrateFieldValue) display() string {
	if v.DataType == "NUMBER" && v.HasNumber {
		return strconv.FormatFloat(v.Number, 'f', -1, 64)
	}
	return v.Text
}

func (v migrateFieldValue) equal(other migrateFieldValue) bool {
	if v.DataType != other.DataType {
		return false
	}
	switch v.DataType {
	case "SINGLE_SELECT":
		return strings.EqualFold(v.Text, other.Text)
	case "NUMBER":
		return v.HasNumber && other.HasNumber && v.Number == other.Number
	default:
		return v.Text == other.Text
	}
}

// migrateItem is one card on a project board, including archived cards and all copyable fields.
type migrateItem struct {
	ID         string
	Kind       string
	IsArchived bool
	ContentID  string
	Title      string
	Body       string
	Repo       string
	Number     int
	Fields     map[string]migrateFieldValue // field name -> value
	FieldOrder []string                     // deterministic order of copyable field names on this item
}

func (it migrateItem) label() string {
	if it.Number != 0 && it.Repo != "" {
		return fmt.Sprintf("%s#%d (%s)", it.Repo, it.Number, it.ID)
	}
	if it.Kind == KindDraft {
		return fmt.Sprintf("draft %s (%q)", it.ID, oneLine(it.Title))
	}
	return "item " + it.ID
}

func copyableFieldType(dataType string) bool {
	switch dataType {
	case "SINGLE_SELECT", "TEXT", "NUMBER", "DATE":
		return true
	}
	return false
}

// Migrate copies every item and its used fields from opts.From into opts.To, verifies item by
// item (re-reading after a short wait on a mismatch to absorb GitHub Projects read lag), and
// removes source cards only when opts.Remove is set and verify passes. It never deletes a
// project, issue or pull request.
//
// Re-running Migrate after a completed run makes no writes. On an error after partial work,
// Migrate returns both the report so far and the error.
func Migrate(ctx context.Context, opts MigrateOptions) (*MigrateReport, error) {
	if strings.EqualFold(opts.From.Owner, opts.To.Owner) && opts.From.Number == opts.To.Number {
		return nil, fmt.Errorf("source and target board are both %s", opts.From)
	}
	src, err := newGitHub(Config{Board: opts.From, Token: opts.Token, API: opts.API, HTTP: opts.HTTP})
	if err != nil {
		return nil, err
	}
	dst, err := newGitHub(Config{Board: opts.To, Token: opts.Token, API: opts.API, HTTP: opts.HTTP})
	if err != nil {
		return nil, err
	}

	srcProj, err := src.project(ctx)
	if err != nil {
		return nil, err
	}
	dstProj, err := dst.project(ctx)
	if err != nil {
		return nil, err
	}
	srcItems, unsupportedFields, err := src.migrateItems(ctx, srcProj.ID)
	if err != nil {
		return nil, err
	}
	dstItems, _, err := dst.migrateItems(ctx, dstProj.ID)
	if err != nil {
		return nil, err
	}

	rep := &MigrateReport{
		From:      opts.From.String(),
		To:        opts.To.String(),
		DryRun:    opts.DryRun,
		NotCopied: append([]string(nil), migrateNotCopied...),
	}
	for _, u := range unsupportedFields {
		rep.Notes = append(rep.Notes, fmt.Sprintf("field %q (%s): not copied (field type not supported by API)", u.name, u.dataType))
	}

	// Step 1: Plan and validate target fields before writing anything.
	usedOrder, usedFields := collectUsedFields(srcProj, srcItems)
	dstFields := indexFields(dstProj.Fields.Nodes)
	for _, name := range usedOrder {
		uf := usedFields[name]
		if existing, ok := dstFields[name]; ok && existing.DataType != uf.dataType {
			return nil, fmt.Errorf("board %s: field %q is %s, source %s uses %s; cannot migrate field",
				opts.To, name, existing.DataType, opts.From, uf.dataType)
		}
	}

	writes := 0
	for _, name := range usedOrder {
		uf := usedFields[name]
		existing, have := dstFields[name]
		switch {
		case !have:
			var optInputs []optionInput
			if uf.dataType == "SINGLE_SELECT" {
				for i, o := range uf.options {
					color := o.Color
					if color == "" {
						if c, ok := statusColors[o.Name]; ok && name == "Status" {
							color = c
						} else {
							color = optionColors[i%len(optionColors)]
						}
					}
					optInputs = append(optInputs, optionInput{Name: o.Name, Color: color, Description: o.Description})
				}
			}
			rep.Fields = append(rep.Fields, describeFieldCreate(name, uf.dataType, uf.options))
			if !opts.DryRun {
				created, err := dst.migrateCreateField(ctx, dstProj.ID, name, uf.dataType, optInputs)
				if err != nil {
					return rep, err
				}
				dstFields[name] = created
				writes++
			}
		case uf.dataType == "SINGLE_SELECT":
			want, added := planMissingOptions(existing, uf.options, name == "Status")
			if len(added) == 0 {
				continue
			}
			rep.Fields = append(rep.Fields, fmt.Sprintf("%s: added %s %s", name, pluralWord(len(added), "option"), strings.Join(added, ", ")))
			if !opts.DryRun {
				updated, err := dst.migrateUpdateField(ctx, existing.ID, name, want)
				if err != nil {
					return rep, err
				}
				dstFields[name] = updated
				writes++
			}
		}
	}

	// Step 2 & 3: Add missing items (recreating drafts) and sync field values and archived state.
	matches := matchItems(srcItems, dstItems)
	for i, si := range srcItems {
		if si.Kind == KindRedacted || (si.Kind != KindDraft && si.ContentID == "") {
			continue
		}
		diIdx := matches[i]
		if diIdx < 0 {
			if si.Kind == KindDraft {
				if opts.DryRun {
					rep.Drafts = append(rep.Drafts, MigrateDraft{SourceID: si.ID, Title: si.Title})
					continue
				}
				dstID, err := dst.addDraftRaw(ctx, dstProj.ID, si.Title, si.Body)
				if err != nil {
					return rep, err
				}
				writes++
				rep.Drafts = append(rep.Drafts, MigrateDraft{SourceID: si.ID, TargetID: dstID, Title: si.Title})
				for _, fn := range si.FieldOrder {
					if err := dst.setItemFieldValue(ctx, dstProj.ID, dstID, dstFields[fn], si.Fields[fn]); err != nil {
						return rep, err
					}
					writes++
				}
				if si.IsArchived {
					if err := dst.archiveItem(ctx, dstProj.ID, dstID); err != nil {
						return rep, err
					}
					writes++
				}
				continue
			}
			// Issue or pull request.
			if opts.DryRun {
				rep.Added++
				continue
			}
			dstID, err := dst.addItemByContent(ctx, dstProj.ID, si.ContentID)
			if err != nil {
				return rep, err
			}
			writes++
			rep.Added++
			for _, fn := range si.FieldOrder {
				if err := dst.setItemFieldValue(ctx, dstProj.ID, dstID, dstFields[fn], si.Fields[fn]); err != nil {
					return rep, err
				}
				writes++
			}
			if si.IsArchived {
				if err := dst.archiveItem(ctx, dstProj.ID, dstID); err != nil {
					return rep, err
				}
				writes++
			}
			continue
		}

		// Item already exists in target: update only what differs.
		di := dstItems[diIdx]
		var diffFields []string
		for _, fn := range si.FieldOrder {
			sv := si.Fields[fn]
			dv, ok := di.Fields[fn]
			if !ok || !sv.equal(dv) {
				diffFields = append(diffFields, fn)
			}
		}
		archiveDiff := si.IsArchived != di.IsArchived
		if len(diffFields) == 0 && !archiveDiff {
			rep.Unchanged++
			continue
		}
		rep.Updated++
		if opts.DryRun {
			continue
		}
		archived := di.IsArchived
		if len(diffFields) > 0 && archived {
			if err := dst.unarchiveItem(ctx, dstProj.ID, di.ID); err != nil {
				return rep, err
			}
			archived = false
			writes++
		}
		for _, fn := range diffFields {
			if err := dst.setItemFieldValue(ctx, dstProj.ID, di.ID, dstFields[fn], si.Fields[fn]); err != nil {
				return rep, err
			}
			writes++
		}
		if si.IsArchived && !archived {
			if err := dst.archiveItem(ctx, dstProj.ID, di.ID); err != nil {
				return rep, err
			}
			writes++
		} else if !si.IsArchived && archived {
			if err := dst.unarchiveItem(ctx, dstProj.ID, di.ID); err != nil {
				return rep, err
			}
			writes++
		}
	}

	if opts.DryRun {
		if opts.Remove && len(srcItems) > 0 {
			rep.Notes = append(rep.Notes, fmt.Sprintf("would remove %s from %s after verify", plural(len(srcItems), "card"), opts.From))
		}
		return rep, nil
	}

	// Step 4: Verify item by item; re-read after a short wait on a mismatch if we wrote.
	var mismatches []string
	if writes == 0 {
		mismatches = verifyMigration(srcItems, dstItems)
	} else {
		wait := opts.VerifyWait
		if wait == 0 {
			wait = defaultVerifyWait
		} else if wait < 0 {
			wait = 0
		}
		retries := opts.VerifyRetries
		if retries == 0 {
			retries = defaultVerifyRetries
		} else if retries < 0 {
			retries = 0
		}
		for attempt := 0; attempt <= retries; attempt++ {
			if attempt > 0 && wait > 0 {
				if err := sleepCtx(ctx, wait); err != nil {
					return rep, err
				}
			}
			fresh, _, err := dst.migrateItems(ctx, dstProj.ID)
			if err != nil {
				return rep, err
			}
			mismatches = verifyMigration(srcItems, fresh)
			if len(mismatches) == 0 {
				break
			}
		}
	}
	if len(mismatches) > 0 {
		rep.Mismatches = mismatches
		return rep, fmt.Errorf("board %s -> %s: verify found %s; nothing was removed from %s",
			opts.From, opts.To, plural(len(mismatches), "mismatch"), opts.From)
	}
	rep.Verified = true

	// Step 5: Remove source cards only with --remove and only after verify passes.
	if opts.Remove {
		for _, si := range srcItems {
			if err := src.deleteItem(ctx, srcProj.ID, si.ID); err != nil {
				return rep, fmt.Errorf("board %s: remove %s after removing %s: %w",
					opts.From, si.ID, plural(rep.Removed, "card"), err)
			}
			rep.Removed++
		}
	}
	return rep, nil
}

type unsupportedField struct {
	name     string
	dataType string
}

type usedFieldSpec struct {
	dataType string
	options  []fieldOption // ordered options used by source items (for SINGLE_SELECT)
}

func indexFields(nodes []projectField) map[string]projectField {
	byName := make(map[string]projectField, len(nodes))
	for _, f := range nodes {
		if _, dup := byName[f.Name]; !dup {
			byName[f.Name] = f
		}
	}
	return byName
}

// collectUsedFields returns the copyable fields used by at least one source item, in source
// project field order (with any unlisted fields sorted after), and the options used on each
// single-select field in source option order.
func collectUsedFields(srcProj *projectData, items []migrateItem) ([]string, map[string]usedFieldSpec) {
	srcDefs := indexFields(srcProj.Fields.Nodes)
	usedTypes := map[string]string{}
	usedOpts := map[string]map[string]bool{}
	for _, it := range items {
		for _, fn := range it.FieldOrder {
			fv := it.Fields[fn]
			if _, ok := usedTypes[fn]; !ok {
				usedTypes[fn] = fv.DataType
			}
			if fv.DataType == "SINGLE_SELECT" {
				if usedOpts[fn] == nil {
					usedOpts[fn] = map[string]bool{}
				}
				usedOpts[fn][fv.Text] = true
			}
		}
	}

	var order []string
	seen := map[string]bool{}
	for _, f := range srcProj.Fields.Nodes {
		if _, used := usedTypes[f.Name]; used && !seen[f.Name] {
			order = append(order, f.Name)
			seen[f.Name] = true
		}
	}
	var extra []string
	for fn := range usedTypes {
		if !seen[fn] {
			extra = append(extra, fn)
		}
	}
	sort.Strings(extra)
	order = append(order, extra...)

	specs := make(map[string]usedFieldSpec, len(order))
	for _, fn := range order {
		dt := usedTypes[fn]
		sp := usedFieldSpec{dataType: dt}
		if dt == "SINGLE_SELECT" {
			optSet := usedOpts[fn]
			optSeen := map[string]bool{}
			if def, ok := srcDefs[fn]; ok {
				for _, o := range def.Options {
					if optSet[o.Name] && !optSeen[o.Name] {
						sp.options = append(sp.options, o)
						optSeen[o.Name] = true
					}
				}
			}
			var rest []string
			for oName := range optSet {
				if !optSeen[oName] {
					rest = append(rest, oName)
				}
			}
			sort.Strings(rest)
			for _, oName := range rest {
				sp.options = append(sp.options, fieldOption{Name: oName})
			}
		}
		specs[fn] = sp
	}
	return order, specs
}

func describeFieldCreate(name, dataType string, opts []fieldOption) string {
	what := strings.ToLower(strings.ReplaceAll(dataType, "_", " "))
	if len(opts) > 0 {
		names := make([]string, len(opts))
		for i, o := range opts {
			names[i] = o.Name
		}
		what += " with " + strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s: created (%s)", name, what)
}

// planMissingOptions keeps every existing option of targetField by ID and appends any option
// from need that targetField lacks (matched without regard to case).
func planMissingOptions(targetField projectField, need []fieldOption, isStatus bool) (want []optionInput, added []string) {
	for _, o := range targetField.Options {
		color := o.Color
		if color == "" {
			color = "GRAY"
		}
		want = append(want, optionInput{ID: o.ID, Name: o.Name, Color: color, Description: o.Description})
	}
	for _, n := range need {
		if hasOptionIgnoreCase(want, n.Name) {
			continue
		}
		color := n.Color
		if color == "" {
			if c, ok := statusColors[n.Name]; ok && isStatus {
				color = c
			} else {
				color = optionColors[len(want)%len(optionColors)]
			}
		}
		want = append(want, optionInput{Name: n.Name, Color: color, Description: n.Description})
		added = append(added, n.Name)
	}
	return want, added
}

func hasOptionIgnoreCase(opts []optionInput, name string) bool {
	for _, o := range opts {
		if strings.EqualFold(o.Name, name) {
			return true
		}
	}
	return false
}

func findOptionID(f projectField, name string) (string, bool) {
	for _, o := range f.Options {
		if o.Name == name {
			return o.ID, true
		}
	}
	for _, o := range f.Options {
		if strings.EqualFold(o.Name, name) {
			return o.ID, true
		}
	}
	return "", false
}

// matchItems maps each source item index to a unique matching target item index, or -1 if no
// matching item is in dst. Issues and pull requests match by ContentID; drafts match 1-to-1 by
// (Title, Body), preferring the candidate that already agrees on archived state and fields.
func matchItems(src, dst []migrateItem) []int {
	out := make([]int, len(src))
	for i := range out {
		out[i] = -1
	}
	used := make([]bool, len(dst))
	byContent := make(map[string]int, len(dst))
	for i, d := range dst {
		if d.Kind != KindDraft && d.ContentID != "" {
			if _, exists := byContent[d.ContentID]; !exists {
				byContent[d.ContentID] = i
			}
		}
	}
	for i, s := range src {
		if s.Kind == KindRedacted {
			continue
		}
		if s.Kind != KindDraft {
			if idx, ok := byContent[s.ContentID]; ok && !used[idx] {
				out[i] = idx
				used[idx] = true
			}
			continue
		}
		bestIdx := -1
		bestScore := -1
		for j, d := range dst {
			if used[j] || d.Kind != KindDraft || d.Title != s.Title || d.Body != s.Body {
				continue
			}
			score := 0
			if d.IsArchived == s.IsArchived {
				score += 1000
			}
			for fn, sv := range s.Fields {
				if dv, ok := d.Fields[fn]; ok && sv.equal(dv) {
					score++
				}
			}
			if score > bestScore {
				bestScore = score
				bestIdx = j
			}
		}
		if bestIdx >= 0 {
			out[i] = bestIdx
			used[bestIdx] = true
		}
	}
	return out
}

// verifyMigration checks every source item against dst for presence, kind, archived state and
// every copyable field value.
func verifyMigration(src, dst []migrateItem) []string {
	matches := matchItems(src, dst)
	var mismatches []string
	for i, s := range src {
		if s.Kind == KindRedacted {
			mismatches = append(mismatches, fmt.Sprintf("item %s: redacted item cannot be migrated", s.ID))
			continue
		}
		if s.Kind != KindDraft && s.ContentID == "" {
			mismatches = append(mismatches, fmt.Sprintf("%s: missing content ID", s.label()))
			continue
		}
		idx := matches[i]
		if idx < 0 {
			mismatches = append(mismatches, fmt.Sprintf("%s: missing from target board", s.label()))
			continue
		}
		d := dst[idx]
		if d.Kind != s.Kind {
			mismatches = append(mismatches, fmt.Sprintf("%s: kind is %s, want %s", s.label(), d.Kind, s.Kind))
		}
		if d.IsArchived != s.IsArchived {
			mismatches = append(mismatches, fmt.Sprintf("%s: archived is %t, want %t", s.label(), d.IsArchived, s.IsArchived))
		}
		for _, fn := range s.FieldOrder {
			sv := s.Fields[fn]
			dv, ok := d.Fields[fn]
			if !ok {
				mismatches = append(mismatches, fmt.Sprintf("%s: field %s: missing (want %q)", s.label(), fn, sv.display()))
				continue
			}
			if !sv.equal(dv) {
				mismatches = append(mismatches, fmt.Sprintf("%s: field %s: got %q, want %q", s.label(), fn, dv.display(), sv.display()))
			}
		}
	}
	return mismatches
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (g *GitHub) migrateItems(ctx context.Context, project string) ([]migrateItem, []unsupportedField, error) {
	var items []migrateItem
	seenUnsup := map[string]bool{}
	var unsup []unsupportedField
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
						ID         string `json:"id"`
						Type       string `json:"type"`
						IsArchived bool   `json:"isArchived"`
						Content    *struct {
							ContentID  string `json:"contentId"`
							Title      string `json:"title"`
							Body       string `json:"body"`
							Number     int    `json:"number"`
							URL        string `json:"url"`
							Repository *struct {
								NameWithOwner string `json:"nameWithOwner"`
							} `json:"repository"`
						} `json:"content"`
						FieldValues struct {
							Nodes []struct {
								Name   *string  `json:"name"`
								Text   *string  `json:"text"`
								Number *float64 `json:"number"`
								Date   *string  `json:"date"`
								Title  *string  `json:"title"`
								Field  *struct {
									ID       string `json:"id"`
									Name     string `json:"name"`
									DataType string `json:"dataType"`
								} `json:"field"`
							} `json:"nodes"`
						} `json:"fieldValues"`
					} `json:"nodes"`
				} `json:"items"`
			} `json:"node"`
		}
		if err := g.do(ctx, "MigrateItems", migrateItemsQuery, map[string]any{"project": project, "after": after}, &out); err != nil {
			return nil, nil, fmt.Errorf("board %s: list items: %w", g.spec, err)
		}
		if out.Node == nil {
			return nil, nil, fmt.Errorf("board %s: project %s is gone", g.spec, project)
		}
		for _, n := range out.Node.Items.Nodes {
			it := migrateItem{
				ID:         n.ID,
				IsArchived: n.IsArchived,
				Fields:     map[string]migrateFieldValue{},
			}
			switch n.Type {
			case "DRAFT_ISSUE":
				it.Kind = KindDraft
			case "ISSUE":
				it.Kind = KindIssue
			case "PULL_REQUEST":
				it.Kind = KindPullRequest
			default:
				it.Kind = KindRedacted
			}
			if n.Content != nil {
				it.ContentID = n.Content.ContentID
				it.Title = n.Content.Title
				it.Body = n.Content.Body
				it.Number = n.Content.Number
				if n.Content.Repository != nil {
					it.Repo = n.Content.Repository.NameWithOwner
				}
			}
			for _, fv := range n.FieldValues.Nodes {
				if fv.Field == nil || fv.Field.Name == "" {
					continue
				}
				dt := fv.Field.DataType
				if !copyableFieldType(dt) {
					if dt == "ITERATION" && fv.Title != nil && *fv.Title != "" && !seenUnsup[fv.Field.Name] {
						seenUnsup[fv.Field.Name] = true
						unsup = append(unsup, unsupportedField{name: fv.Field.Name, dataType: dt})
					}
					continue
				}
				val := migrateFieldValue{FieldName: fv.Field.Name, DataType: dt}
				switch dt {
				case "SINGLE_SELECT":
					if fv.Name == nil || *fv.Name == "" {
						continue
					}
					val.Text = *fv.Name
				case "TEXT":
					if fv.Text == nil || *fv.Text == "" {
						continue
					}
					val.Text = *fv.Text
				case "NUMBER":
					if fv.Number == nil {
						continue
					}
					val.Number = *fv.Number
					val.HasNumber = true
				case "DATE":
					if fv.Date == nil || *fv.Date == "" {
						continue
					}
					val.Text = *fv.Date
				}
				if _, dup := it.Fields[fv.Field.Name]; !dup {
					it.FieldOrder = append(it.FieldOrder, fv.Field.Name)
				}
				it.Fields[fv.Field.Name] = val
			}
			items = append(items, it)
		}
		if !out.Node.Items.PageInfo.HasNextPage {
			return items, unsup, nil
		}
		cursor := out.Node.Items.PageInfo.EndCursor
		after = &cursor
	}
	return nil, nil, fmt.Errorf("board %s: more than %d pages of items", g.spec, maxPages)
}

func (g *GitHub) migrateCreateField(ctx context.Context, project, name, dataType string, opts []optionInput) (projectField, error) {
	vars := map[string]any{"project": project, "name": name, "type": dataType, "options": nil}
	if len(opts) > 0 {
		vars["options"] = opts
	}
	var out struct {
		Create struct {
			Field projectField `json:"projectV2Field"`
		} `json:"createProjectV2Field"`
	}
	if err := g.do(ctx, "CreateField", migrateCreateFieldMutation, vars, &out); err != nil {
		return projectField{}, fmt.Errorf("board %s: create the %s field: %w", g.spec, name, err)
	}
	if out.Create.Field.ID == "" {
		return projectField{}, fmt.Errorf("board %s: create the %s field: no field came back", g.spec, name)
	}
	return out.Create.Field, nil
}

func (g *GitHub) migrateUpdateField(ctx context.Context, fieldID, name string, opts []optionInput) (projectField, error) {
	var out struct {
		Update struct {
			Field projectField `json:"projectV2Field"`
		} `json:"updateProjectV2Field"`
	}
	if err := g.do(ctx, "UpdateField", migrateUpdateFieldMutation, map[string]any{"field": fieldID, "options": opts}, &out); err != nil {
		return projectField{}, fmt.Errorf("board %s: update the %s field: %w", g.spec, name, err)
	}
	if out.Update.Field.ID == "" {
		return projectField{}, fmt.Errorf("board %s: update the %s field: no field came back", g.spec, name)
	}
	return out.Update.Field, nil
}

func (g *GitHub) addItemByContent(ctx context.Context, project, contentID string) (string, error) {
	var out struct {
		Add struct {
			Item struct {
				ID string `json:"id"`
			} `json:"item"`
		} `json:"addProjectV2ItemById"`
	}
	if err := g.do(ctx, "AddItem", addItemMutation, map[string]any{"project": project, "content": contentID}, &out); err != nil {
		return "", fmt.Errorf("board %s: add item %s: %w", g.spec, contentID, err)
	}
	if out.Add.Item.ID == "" {
		return "", fmt.Errorf("board %s: add item %s: no item came back", g.spec, contentID)
	}
	return out.Add.Item.ID, nil
}

func (g *GitHub) addDraftRaw(ctx context.Context, project, title, body string) (string, error) {
	var out struct {
		Add struct {
			ProjectItem struct {
				ID string `json:"id"`
			} `json:"projectItem"`
		} `json:"addProjectV2DraftIssue"`
	}
	if err := g.do(ctx, "AddDraft", addDraftMutation, map[string]any{"project": project, "title": title, "body": body}, &out); err != nil {
		return "", fmt.Errorf("board %s: recreate draft %q: %w", g.spec, oneLine(title), err)
	}
	if out.Add.ProjectItem.ID == "" {
		return "", fmt.Errorf("board %s: recreate draft %q: no item came back", g.spec, oneLine(title))
	}
	return out.Add.ProjectItem.ID, nil
}

func (g *GitHub) setItemFieldValue(ctx context.Context, project, itemID string, f projectField, fv migrateFieldValue) error {
	var val map[string]any
	switch fv.DataType {
	case "SINGLE_SELECT":
		optID, ok := findOptionID(f, fv.Text)
		if !ok {
			return fmt.Errorf("board %s: field %q has no option %q", g.spec, f.Name, fv.Text)
		}
		val = map[string]any{"singleSelectOptionId": optID}
	case "TEXT":
		val = map[string]any{"text": fv.Text}
	case "NUMBER":
		val = map[string]any{"number": fv.Number}
	case "DATE":
		val = map[string]any{"date": fv.Text}
	default:
		return fmt.Errorf("board %s: field %q has unsupported type %s", g.spec, f.Name, fv.DataType)
	}
	vars := map[string]any{"project": project, "item": itemID, "field": f.ID, "value": val}
	if err := g.do(ctx, "SetItemField", setItemFieldMutation, vars, &json.RawMessage{}); err != nil {
		return fmt.Errorf("board %s: set %s on %s: %w", g.spec, f.Name, itemID, err)
	}
	return nil
}

func (g *GitHub) archiveItem(ctx context.Context, project, itemID string) error {
	if err := g.do(ctx, "ArchiveItem", archiveItemMutation, map[string]any{"project": project, "item": itemID}, &json.RawMessage{}); err != nil {
		return fmt.Errorf("board %s: archive %s: %w", g.spec, itemID, err)
	}
	return nil
}

func (g *GitHub) unarchiveItem(ctx context.Context, project, itemID string) error {
	if err := g.do(ctx, "UnarchiveItem", unarchiveItemMutation, map[string]any{"project": project, "item": itemID}, &json.RawMessage{}); err != nil {
		return fmt.Errorf("board %s: unarchive %s: %w", g.spec, itemID, err)
	}
	return nil
}

func (g *GitHub) deleteItem(ctx context.Context, project, itemID string) error {
	if err := g.do(ctx, "DeleteItem", deleteItemMutation, map[string]any{"project": project, "item": itemID}, &json.RawMessage{}); err != nil {
		return fmt.Errorf("board %s: remove %s: %w", g.spec, itemID, err)
	}
	return nil
}
