package board

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// DefaultAPI is GitHub's GraphQL API.
const DefaultAPI = "https://api.github.com/graphql"

// maxResponse bounds one response; a page of 100 items with bodies is far below it.
const maxResponse = 16 << 20

// maxPages bounds a listing, so a loop in a bad response cannot run forever: 100 pages of
// 100 is far more work than a lane queue holds.
const maxPages = 100

// Config says which board to open and how to reach it.
type Config struct {
	Board Spec         // the Project: its owner (user or organization) and number
	Token string       // never logged, never in an error
	API   string       // GraphQL endpoint; DefaultAPI when empty
	HTTP  *http.Client // http.DefaultClient when nil
}

// GitHub is a Tracker over a GitHub Project (v2): a project owned by a user or an
// organization, read and written through the GraphQL API. Its String method never shows the
// token. Project reads can lag a few seconds behind a write; mutations return the updated
// item directly, and newly added drafts are tracked by ID until a listing catches up.
type GitHub struct {
	spec     Spec
	api      string
	http     *http.Client
	token    string
	id       string            // the project's node ID
	title    string            // the project's title
	statusID string            // the Status field's node ID
	options  map[string]string // status -> option ID in that field
	lane     *laneField        // the Lane field, nil if the project has none
	size     *laneField        // the Size field, nil if the project has none that holds text
	priority *laneField        // the Priority field, nil if the project has none
	tier     *laneField        // the Tier single-select field, nil if the project has none

	// created holds the drafts this GitHub added, by ID, until a listing shows them. Project
	// reads lag a write by a few seconds, so a listing just after Add may not have the draft
	// yet; the item Add returned is the truth for it until the board catches up.
	created *madeItems
}

// madeItems is a set of items safe for concurrent use. GitHub is copied by value, so the set
// is behind a pointer that every copy shares.
type madeItems struct {
	mu    sync.Mutex
	items map[string]Item
}

func (m *madeItems) put(it Item) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[string]Item{}
	}
	m.items[it.ID] = it
}

// update replaces an already-tracked item with the latest value returned by a mutation, so
// follow-up writes (such as Convert then SetBody) see the updated kind and content ID before
// a listing catches up.
func (m *madeItems) update(it Item) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[it.ID]; ok {
		m.items[it.ID] = it
	}
}

// resolve forgets every item the listing shows, then returns the item with this ID if it is
// one that is still missing from the listing.
func (m *madeItems) resolve(listed []Item, id string) (Item, bool) {
	if m == nil {
		return Item{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, it := range listed {
		delete(m.items, it.ID)
	}
	it, ok := m.items[id]
	return it, ok
}

// laneField is a project field Hyperion writes (Lane, Size, Tier): text, a number, or a
// single select.
type laneField struct {
	id       string
	dataType string
	options  map[string]string // option name -> option ID, for a single select
	names    []string          // the option names, in the field's order
}

// fieldOption is one option of a single-select field.
type fieldOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color,omitempty"`
	Description string `json:"description,omitempty"`
}

func newField(id, dataType string, opts []fieldOption) *laneField {
	f := &laneField{id: id, dataType: dataType, options: map[string]string{}}
	for _, o := range opts {
		f.options[o.Name] = o.ID
		f.names = append(f.names, o.Name)
	}
	return f
}

var _ Tracker = (*GitHub)(nil)

// String and Format show the project and never the token, whichever verb prints a GitHub.
func (g GitHub) String() string { return "github project " + g.spec.String() }

func (g GitHub) Format(f fmt.State, _ rune) { io.WriteString(f, g.String()) }

// Title is the project's title.
func (g *GitHub) Title() string { return g.title }

const itemFragment = `
fragment Value on ProjectV2ItemFieldValue {
  ... on ProjectV2ItemFieldSingleSelectValue { name }
  ... on ProjectV2ItemFieldTextValue { text }
  ... on ProjectV2ItemFieldNumberValue { number }
}
fragment Item on ProjectV2Item {
  id
  type
  isArchived
  createdAt
  updatedAt
  content {
    ... on DraftIssue { contentId: id title body author: creator { login __typename } }
    ... on Issue { contentId: id title body number url author { login __typename } repository { nameWithOwner } labels(first: 50) { nodes { name } } }
    ... on PullRequest { title body number url author { login __typename } repository { nameWithOwner } labels(first: 50) { nodes { name } } }
  }
  status: fieldValueByName(name: "Status") { ...Value }
  priority: fieldValueByName(name: "Priority") { ...Value }
  size: fieldValueByName(name: "Size") { ...Value }
  lane: fieldValueByName(name: "Lane") { ...Value }
  tier: fieldValueByName(name: "Tier") { ...Value }
}
`

const projectQuery = `
query Project($owner: String!, $number: Int!) {
  repositoryOwner(login: $owner) {
    ... on User { projectV2(number: $number) { ...Proj } }
    ... on Organization { projectV2(number: $number) { ...Proj } }
  }
}
fragment Proj on ProjectV2 {
  id
  title
  fields(first: 100) {
    nodes {
      ... on ProjectV2FieldCommon { id name dataType }
      ... on ProjectV2SingleSelectField { options { id name color description } }
    }
  }
}
`

const itemsQuery = `
query Items($project: ID!, $after: String) {
  node(id: $project) {
    ... on ProjectV2 {
      items(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes { ...Item }
      }
    }
  }
}
` + itemFragment

const addDraftMutation = `
mutation AddDraft($project: ID!, $title: String!, $body: String) {
  addProjectV2DraftIssue(input: {projectId: $project, title: $title, body: $body}) {
    projectItem { id }
  }
}
`

const setStatusMutation = `
mutation SetStatus($project: ID!, $item: ID!, $field: ID!, $option: String!) {
  updateProjectV2ItemFieldValue(input: {
    projectId: $project, itemId: $item, fieldId: $field, value: {singleSelectOptionId: $option}
  }) {
    projectV2Item { ...Item }
  }
}
` + itemFragment

const setFieldMutation = `
mutation SetField($project: ID!, $item: ID!, $field: ID!, $value: ProjectV2FieldValue!) {
  updateProjectV2ItemFieldValue(input: {
    projectId: $project, itemId: $item, fieldId: $field, value: $value
  }) {
    projectV2Item { ...Item }
  }
}
` + itemFragment

const clearFieldMutation = `
mutation ClearField($project: ID!, $item: ID!, $field: ID!) {
  clearProjectV2ItemFieldValue(input: {projectId: $project, itemId: $item, fieldId: $field}) {
    projectV2Item { ...Item }
  }
}
` + itemFragment

const updateDraftMutation = `
mutation UpdateDraft($draft: ID!, $body: String!) {
  updateProjectV2DraftIssue(input: {draftIssueId: $draft, body: $body}) {
    draftIssue { id }
  }
}
`

const updateIssueMutation = `
mutation UpdateIssue($issue: ID!, $body: String!) {
  updateIssue(input: {id: $issue, body: $body}) {
    issue { id }
  }
}
`

const retitleDraftMutation = `
mutation RetitleDraft($draft: ID!, $title: String!) {
  updateProjectV2DraftIssue(input: {draftIssueId: $draft, title: $title}) {
    draftIssue { id }
  }
}
`

const retitleIssueMutation = `
mutation RetitleIssue($issue: ID!, $title: String!) {
  updateIssue(input: {id: $issue, title: $title}) {
    issue { id }
  }
}
`

const positionMutation = `
mutation Position($project: ID!, $item: ID!, $after: ID) {
  updateProjectV2ItemPosition(input: {projectId: $project, itemId: $item, afterId: $after}) {
    clientMutationId
  }
}
`

const repoQuery = `
query Repo($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) { id nameWithOwner }
}
`

const convertMutation = `
mutation Convert($item: ID!, $repo: ID!) {
  convertProjectV2DraftIssueItemToIssue(input: {itemId: $item, repositoryId: $repo}) {
    item { ...Item }
  }
}
` + itemFragment

// projectData is a project and its fields, as the Project query returns them.
type projectData struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Fields struct {
		Nodes []projectField `json:"nodes"`
	} `json:"fields"`
}

// projectField is one field of a project; Options is set for a single select.
type projectField struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	DataType string        `json:"dataType"`
	Options  []fieldOption `json:"options"`
}

// newGitHub checks the token and fills in the defaults of cfg.
func newGitHub(cfg Config) (*GitHub, error) {
	if cfg.Token == "" {
		return nil, errors.New("no board token")
	}
	if cfg.API == "" {
		cfg.API = DefaultAPI
	}
	if cfg.HTTP == nil {
		cfg.HTTP = http.DefaultClient
	}
	return &GitHub{spec: cfg.Board, api: cfg.API, http: cfg.HTTP, token: cfg.Token, created: &madeItems{}}, nil
}

// project reads the project and its fields.
func (g *GitHub) project(ctx context.Context) (*projectData, error) {
	var out struct {
		RepositoryOwner *struct {
			ProjectV2 *projectData `json:"projectV2"`
		} `json:"repositoryOwner"`
	}
	vars := map[string]any{"owner": g.spec.Owner, "number": g.spec.Number}
	if err := g.do(ctx, "Project", projectQuery, vars, &out); err != nil {
		var ge *graphQLError
		if errors.As(err, &ge) && ge.notFound {
			return nil, fmt.Errorf("board %s: %w (check the owner and number; the token needs the `project` scope)", g.spec, err)
		}
		return nil, fmt.Errorf("board %s: %w", g.spec, err)
	}
	if out.RepositoryOwner == nil {
		return nil, fmt.Errorf("board %s: no user or organization %q", g.spec, g.spec.Owner)
	}
	p := out.RepositoryOwner.ProjectV2
	if p == nil {
		return nil, fmt.Errorf("board %s: no project number %d for %s, or the token cannot see it (it needs the `project` scope)",
			g.spec, g.spec.Number, g.spec.Owner)
	}
	return p, nil
}

// Open finds the project and checks that its Status field has every status. A project
// without one fails here, naming what is missing, before anything is read or written.
func Open(ctx context.Context, cfg Config) (*GitHub, error) {
	g, err := newGitHub(cfg)
	if err != nil {
		return nil, err
	}
	p, err := g.project(ctx)
	if err != nil {
		return nil, err
	}
	g.id, g.title = p.ID, p.Title
	var have []string
	byName := map[string]string{}
	for _, f := range p.Fields.Nodes {
		if f.Name == "Lane" && (f.DataType == "TEXT" || f.DataType == "NUMBER" || f.DataType == "SINGLE_SELECT") {
			g.lane = newField(f.ID, f.DataType, f.Options)
		}
		// A number cannot hold a size such as "M": only text and select fields count.
		if f.Name == "Size" && (f.DataType == "TEXT" || f.DataType == "SINGLE_SELECT") {
			g.size = newField(f.ID, f.DataType, f.Options)
		}
		if f.Name == "Priority" && (f.DataType == "TEXT" || f.DataType == "NUMBER" || f.DataType == "SINGLE_SELECT") {
			g.priority = newField(f.ID, f.DataType, f.Options)
		}
		if f.Name == "Tier" && f.DataType == "SINGLE_SELECT" {
			g.tier = newField(f.ID, f.DataType, f.Options)
		}
		if f.Name != "Status" || f.DataType != "SINGLE_SELECT" {
			continue
		}
		g.statusID = f.ID
		for _, o := range f.Options {
			have = append(have, o.Name)
			byName[strings.ToLower(o.Name)] = o.ID
		}
	}
	if g.statusID == "" {
		return nil, fmt.Errorf("board %s: the project has no single-select field named Status; add one with the options %s",
			cfg.Board, strings.Join(Statuses, ", "))
	}
	g.options = map[string]string{}
	var missing []string
	for _, st := range Statuses {
		if id, ok := byName[strings.ToLower(st)]; ok {
			g.options[st] = id
		} else {
			missing = append(missing, strconv.Quote(st))
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("board %s: the Status field has no option %s (it has: %s); add them in the project's settings",
			cfg.Board, strings.Join(missing, ", "), strings.Join(have, ", "))
	}
	return g, nil
}

// wireItem is a project item as the Item fragment returns it.
type wireItem struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	IsArchived bool   `json:"isArchived"`
	CreatedAt  string `json:"createdAt"`
	UpdatedAt  string `json:"updatedAt"`
	Content    *struct {
		ContentID string `json:"contentId"`
		Title     string `json:"title"`
		Body      string `json:"body"`
		Number    int    `json:"number"`
		URL       string `json:"url"`
		Author    *struct {
			Login    string `json:"login"`
			Typename string `json:"__typename"`
		} `json:"author"`
		Repository *struct {
			NameWithOwner string `json:"nameWithOwner"`
		} `json:"repository"`
		Labels *struct {
			Nodes []struct {
				Name string `json:"name"`
			} `json:"nodes"`
		} `json:"labels"`
	} `json:"content"`
	Status   *wireValue `json:"status"`
	Priority *wireValue `json:"priority"`
	Size     *wireValue `json:"size"`
	Lane     *wireValue `json:"lane"`
	Tier     *wireValue `json:"tier"`
}

// wireValue is a field value: one of a single select's option name, text, or a number.
type wireValue struct {
	Name   *string  `json:"name"`
	Text   *string  `json:"text"`
	Number *float64 `json:"number"`
}

func (v *wireValue) String() string {
	switch {
	case v == nil:
		return ""
	case v.Name != nil:
		return *v.Name
	case v.Text != nil:
		return *v.Text
	case v.Number != nil:
		return strconv.FormatFloat(*v.Number, 'f', -1, 64)
	}
	return ""
}

// canonicalStatus spells a status the way Statuses does when it names one, whatever the
// project's option says ("In Progress" in GitHub's own template); anything else stays as is.
func canonicalStatus(s string) string {
	for _, st := range Statuses {
		if strings.EqualFold(st, s) {
			return st
		}
	}
	return s
}

func (w *wireItem) item() Item {
	it := Item{
		ID:       w.ID,
		Status:   canonicalStatus(w.Status.String()),
		Priority: w.Priority.String(),
		Size:     w.Size.String(),
		Lane:     w.Lane.String(),
		Tier:     w.Tier.String(),
		Created:  w.CreatedAt,
		Updated:  w.UpdatedAt,
	}
	switch w.Type {
	case "DRAFT_ISSUE":
		it.Kind = KindDraft
	case "ISSUE":
		it.Kind = KindIssue
	case "PULL_REQUEST":
		it.Kind = KindPullRequest
	default:
		it.Kind = KindRedacted
	}
	if c := w.Content; c != nil {
		it.Title, it.Body, it.URL, it.ContentID = c.Title, c.Body, c.URL, c.ContentID
		if c.Author != nil {
			it.Author = c.Author.Login
			it.AuthorIsBot = c.Author.Typename == "Bot"
		}
		if c.Repository != nil {
			it.Repo, it.Number = c.Repository.NameWithOwner, c.Number
		}
		if c.Labels != nil {
			for _, l := range c.Labels.Nodes {
				it.Labels = append(it.Labels, l.Name)
			}
		}
	}
	return it
}

// all reads every live item on the board, in board order.
func (g *GitHub) all(ctx context.Context) ([]Item, error) {
	var items []Item
	after := (*string)(nil)
	for page := 0; page < maxPages; page++ {
		var out struct {
			Node *struct {
				Items struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []wireItem `json:"nodes"`
				} `json:"items"`
			} `json:"node"`
		}
		if err := g.do(ctx, "Items", itemsQuery, map[string]any{"project": g.id, "after": after}, &out); err != nil {
			return nil, fmt.Errorf("board %s: list items: %w", g.spec, err)
		}
		if out.Node == nil {
			return nil, fmt.Errorf("board %s: project %s is gone", g.spec, g.id)
		}
		for i := range out.Node.Items.Nodes {
			if w := &out.Node.Items.Nodes[i]; !w.IsArchived {
				items = append(items, w.item())
			}
		}
		if !out.Node.Items.PageInfo.HasNextPage {
			return items, nil
		}
		cursor := out.Node.Items.PageInfo.EndCursor
		after = &cursor
	}
	return nil, fmt.Errorf("board %s: more than %d pages of items", g.spec, maxPages)
}

// List implements Tracker.
func (g *GitHub) List(ctx context.Context, status string) ([]Item, error) {
	if status != "" {
		var err error
		if status, err = ParseStatus(status); err != nil {
			return nil, err
		}
	}
	items, err := g.all(ctx)
	if err != nil || status == "" {
		return items, err
	}
	var out []Item
	for _, it := range items {
		if strings.EqualFold(it.Status, status) {
			out = append(out, it)
		}
	}
	return out, nil
}

// Add implements Tracker: a draft item in Inbox.
func (g *GitHub) Add(ctx context.Context, title, body string) (Item, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Item{}, errors.New("a draft needs a title")
	}
	var out struct {
		AddProjectV2DraftIssue struct {
			ProjectItem struct {
				ID string `json:"id"`
			} `json:"projectItem"`
		} `json:"addProjectV2DraftIssue"`
	}
	vars := map[string]any{"project": g.id, "title": title, "body": body}
	if err := g.do(ctx, "AddDraft", addDraftMutation, vars, &out); err != nil {
		return Item{}, fmt.Errorf("board %s: add draft: %w", g.spec, err)
	}
	id := out.AddProjectV2DraftIssue.ProjectItem.ID
	if id == "" {
		return Item{}, fmt.Errorf("board %s: add draft: no item came back", g.spec)
	}
	it, err := g.setStatus(ctx, id, Inbox)
	if err != nil {
		// The ID comes back with the error, so a caller can go on with the draft it made.
		return Item{ID: id}, fmt.Errorf("draft %s was added but is not in %s: %w", id, Inbox, err)
	}
	g.created.put(it)
	return it, nil
}

// Move implements Tracker.
func (g *GitHub) Move(ctx context.Context, item, status string) (Item, error) {
	status, err := ParseStatus(status)
	if err != nil {
		return Item{}, err
	}
	it, err := g.find(ctx, item)
	if err != nil {
		return Item{}, err
	}
	return g.setStatus(ctx, it.ID, status)
}

func (g *GitHub) find(ctx context.Context, ref string) (Item, error) {
	items, err := g.all(ctx)
	if err != nil {
		return Item{}, err
	}
	// Once the board lists a draft this GitHub added, the listing is the truth for it again.
	made, isMade := g.created.resolve(items, strings.TrimSpace(ref))
	it, err := Find(items, ref)
	if err != nil {
		// A draft this GitHub added, by the ID Add returned, that the board does not list yet.
		if isMade {
			return made, nil
		}
		return Item{}, fmt.Errorf("board %s: %w", g.spec, err)
	}
	return it, nil
}

// setStatus sets the Status of the item with this ID; status is a canonical status.
func (g *GitHub) setStatus(ctx context.Context, id, status string) (Item, error) {
	var out struct {
		Update struct {
			Item *wireItem `json:"projectV2Item"`
		} `json:"updateProjectV2ItemFieldValue"`
	}
	vars := map[string]any{"project": g.id, "item": id, "field": g.statusID, "option": g.options[status]}
	if err := g.do(ctx, "SetStatus", setStatusMutation, vars, &out); err != nil {
		return Item{}, fmt.Errorf("board %s: set status %s: %w", g.spec, status, err)
	}
	if out.Update.Item == nil {
		return Item{}, fmt.Errorf("board %s: set status %s: no item came back", g.spec, status)
	}
	it := out.Update.Item.item()
	g.created.update(it)
	return it, nil
}

// HasLane implements Tracker.
func (g *GitHub) HasLane() bool { return g.lane != nil }

// SetLane implements Tracker. The value is written the way the Lane field holds it: as text,
// as a number, or as the single-select option of that name.
func (g *GitHub) SetLane(ctx context.Context, item, lane string) (Item, error) {
	if g.lane == nil {
		return Item{}, fmt.Errorf("board %s: the project has no Lane field; add a text, number or single-select field named Lane", g.spec)
	}
	return g.setField(ctx, item, "Lane", g.lane, strings.TrimSpace(lane))
}

// SetSize implements Tracker. A single select takes the option of that name, ignoring case.
func (g *GitHub) SetSize(ctx context.Context, item, size string) (Item, error) {
	if g.size == nil {
		return Item{}, fmt.Errorf("board %s: the project has no Size field; add a text or single-select field named Size", g.spec)
	}
	size = strings.TrimSpace(size)
	if g.size.dataType == "SINGLE_SELECT" {
		for _, n := range g.size.names {
			if strings.EqualFold(n, size) {
				size = n
			}
		}
	}
	return g.setField(ctx, item, "Size", g.size, size)
}

// Sizes implements Tracker.
func (g *GitHub) Sizes() []string {
	switch {
	case g.size == nil:
		return nil
	case g.size.dataType == "SINGLE_SELECT":
		return append([]string(nil), g.size.names...)
	}
	return append([]string(nil), DefaultSizes...)
}

// HasPriority implements Tracker.
func (g *GitHub) HasPriority() bool { return g.priority != nil }

// Priorities implements Tracker.
func (g *GitHub) Priorities() []string {
	if g.priority == nil || g.priority.dataType != "SINGLE_SELECT" {
		return nil
	}
	return append([]string(nil), g.priority.names...)
}

// SetPriority implements Tracker. A single select takes the option of that name, ignoring
// case; an empty priority clears the field.
func (g *GitHub) SetPriority(ctx context.Context, item, priority string) (Item, error) {
	if g.priority == nil {
		return Item{}, fmt.Errorf("board %s: the project has no Priority field; add a text, number or single-select field named Priority", g.spec)
	}
	priority = strings.TrimSpace(priority)
	if g.priority.dataType == "SINGLE_SELECT" {
		for _, n := range g.priority.names {
			if strings.EqualFold(n, priority) {
				priority = n
			}
		}
	}
	return g.setField(ctx, item, "Priority", g.priority, priority)
}

// HasTier implements Tracker.
func (g *GitHub) HasTier() bool { return g.tier != nil }

// SetTier implements Tracker. The single-select option is matched without regard to case; an
// empty tier clears the field.
func (g *GitHub) SetTier(ctx context.Context, item, tier string) (Item, error) {
	if g.tier == nil {
		return Item{}, fmt.Errorf("board %s: the project has no single-select Tier field; add one with the options %s", g.spec, strings.Join(Tiers, ", "))
	}
	tier = strings.TrimSpace(tier)
	for _, n := range g.tier.names {
		if strings.EqualFold(n, tier) {
			tier = n
		}
	}
	return g.setField(ctx, item, "Tier", g.tier, tier)
}

// setField writes one of the project's own fields on an item, or clears it for an empty
// value. name is the field's name, as an error shows it.
func (g *GitHub) setField(ctx context.Context, item, name string, lf *laneField, value string) (Item, error) {
	var val map[string]any
	switch {
	case value == "":
	case lf.dataType == "NUMBER":
		n, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return Item{}, fmt.Errorf("board %s: the %s field holds numbers; %q is not one", g.spec, name, value)
		}
		val = map[string]any{"number": n}
	case lf.dataType == "SINGLE_SELECT":
		id, ok := lf.options[value]
		if !ok {
			return Item{}, fmt.Errorf("board %s: the %s field has no option %q; add it in the project's settings", g.spec, name, value)
		}
		val = map[string]any{"singleSelectOptionId": id}
	default:
		val = map[string]any{"text": value}
	}
	it, err := g.find(ctx, item)
	if err != nil {
		return Item{}, err
	}
	var out struct {
		Set *struct {
			Item *wireItem `json:"projectV2Item"`
		} `json:"updateProjectV2ItemFieldValue"`
		Clear *struct {
			Item *wireItem `json:"projectV2Item"`
		} `json:"clearProjectV2ItemFieldValue"`
	}
	vars := map[string]any{"project": g.id, "item": it.ID, "field": lf.id}
	if val == nil {
		err = g.do(ctx, "ClearField", clearFieldMutation, vars, &out)
	} else {
		vars["value"] = val
		err = g.do(ctx, "SetField", setFieldMutation, vars, &out)
	}
	if err != nil {
		return Item{}, fmt.Errorf("board %s: set %s of %s: %w", g.spec, strings.ToLower(name), it.ID, err)
	}
	var w *wireItem
	switch {
	case out.Set != nil:
		w = out.Set.Item
	case out.Clear != nil:
		w = out.Clear.Item
	}
	if w == nil {
		return Item{}, fmt.Errorf("board %s: set %s of %s: no item came back", g.spec, strings.ToLower(name), it.ID)
	}
	got := w.item()
	g.created.update(got)
	return got, nil
}

// SetBody implements Tracker. A draft is updated as a draft, an issue as an issue (which
// the board's token must be allowed to edit); anything else is refused.
func (g *GitHub) SetBody(ctx context.Context, item, body string) (Item, error) {
	if len(body) > MaxBody {
		return Item{}, fmt.Errorf("board %s: a body is at most %d bytes, this one is %d", g.spec, MaxBody, len(body))
	}
	it, err := g.find(ctx, item)
	if err != nil {
		return Item{}, err
	}
	var op, query string
	var vars map[string]any
	switch {
	case it.ContentID == "":
		return Item{}, fmt.Errorf("board %s: item %s has no content ID; it is not a draft or an issue", g.spec, it.ID)
	case it.Kind == KindDraft:
		op, query, vars = "UpdateDraft", updateDraftMutation, map[string]any{"draft": it.ContentID, "body": body}
	case it.Kind == KindIssue:
		op, query, vars = "UpdateIssue", updateIssueMutation, map[string]any{"issue": it.ContentID, "body": body}
	default:
		return Item{}, fmt.Errorf("board %s: item %s is a %s; only a draft or an issue has a body Hyperion may write", g.spec, it.ID, it.Kind)
	}
	var out json.RawMessage
	if err := g.do(ctx, op, query, vars, &out); err != nil {
		return Item{}, fmt.Errorf("board %s: set body of %s: %w", g.spec, it.ID, err)
	}
	it.Body = body
	g.created.update(it)
	return it, nil
}

// SetTitle implements Tracker. A draft is updated as a draft, an issue as an issue; anything
// else is refused, and so is a title that is empty or has a line break.
func (g *GitHub) SetTitle(ctx context.Context, item, title string) (Item, error) {
	title = strings.TrimSpace(title)
	if title == "" || strings.ContainsAny(title, "\r\n") {
		return Item{}, fmt.Errorf("board %s: a title is one line and not empty", g.spec)
	}
	if len(title) > MaxTitle {
		return Item{}, fmt.Errorf("board %s: a title is at most %d bytes, this one is %d", g.spec, MaxTitle, len(title))
	}
	it, err := g.find(ctx, item)
	if err != nil {
		return Item{}, err
	}
	var op, query string
	var vars map[string]any
	switch {
	case it.ContentID == "":
		return Item{}, fmt.Errorf("board %s: item %s has no content ID; it is not a draft or an issue", g.spec, it.ID)
	case it.Kind == KindDraft:
		op, query, vars = "RetitleDraft", retitleDraftMutation, map[string]any{"draft": it.ContentID, "title": title}
	case it.Kind == KindIssue:
		op, query, vars = "RetitleIssue", retitleIssueMutation, map[string]any{"issue": it.ContentID, "title": title}
	default:
		return Item{}, fmt.Errorf("board %s: item %s is a %s; only a draft or an issue has a title Hyperion may write", g.spec, it.ID, it.Kind)
	}
	var out json.RawMessage
	if err := g.do(ctx, op, query, vars, &out); err != nil {
		return Item{}, fmt.Errorf("board %s: set title of %s: %w", g.spec, it.ID, err)
	}
	it.Title = title
	g.created.update(it)
	return it, nil
}

// Reorder implements Tracker.
func (g *GitHub) Reorder(ctx context.Context, ids []string) error {
	after := (*string)(nil)
	for i := range ids {
		var out json.RawMessage
		vars := map[string]any{"project": g.id, "item": ids[i], "after": after}
		if err := g.do(ctx, "Position", positionMutation, vars, &out); err != nil {
			return fmt.Errorf("board %s: move %s: %w", g.spec, ids[i], err)
		}
		after = &ids[i]
	}
	return nil
}

var repoPat = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9._-]+)$`)

// Convert implements Tracker. Only a draft can be converted.
func (g *GitHub) Convert(ctx context.Context, item, repo string) (Item, error) {
	m := repoPat.FindStringSubmatch(repo)
	if m == nil {
		return Item{}, fmt.Errorf("repository %q must look like owner/name", repo)
	}
	it, err := g.find(ctx, item)
	if err != nil {
		return Item{}, err
	}
	if it.Kind != KindDraft {
		if it.Ref() != "" {
			return Item{}, fmt.Errorf("item %s is not a draft: it is already %s", it.ID, it.Ref())
		}
		return Item{}, fmt.Errorf("item %s is not a draft (it is a %s)", it.ID, it.Kind)
	}
	var repoOut struct {
		Repository *struct {
			ID string `json:"id"`
		} `json:"repository"`
	}
	if err := g.do(ctx, "Repo", repoQuery, map[string]any{"owner": m[1], "name": m[2]}, &repoOut); err != nil {
		return Item{}, fmt.Errorf("find repository %s: %w", repo, err)
	}
	if repoOut.Repository == nil {
		return Item{}, fmt.Errorf("repository %s not found, or the token cannot see it", repo)
	}
	var out struct {
		Convert struct {
			Item *wireItem `json:"item"`
		} `json:"convertProjectV2DraftIssueItemToIssue"`
	}
	vars := map[string]any{"item": it.ID, "repo": repoOut.Repository.ID}
	if err := g.do(ctx, "Convert", convertMutation, vars, &out); err != nil {
		return Item{}, fmt.Errorf("board %s: convert %s to an issue in %s: %w", g.spec, it.ID, repo, err)
	}
	if out.Convert.Item == nil {
		return Item{}, fmt.Errorf("board %s: convert %s: no item came back", g.spec, it.ID)
	}
	got := out.Convert.Item.item()
	g.created.update(got)
	return got, nil
}

// send sends one GraphQL operation once and decodes its data. Errors carry GitHub's own
// messages, never the token. do (retry.go) calls it again on a transient failure.
func (g *GitHub) send(ctx context.Context, op, query string, vars map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"operationName": op, "query": query, "variables": vars})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.api, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gh-hyperion")
	resp, err := g.http.Do(req)
	if err != nil {
		// A url.Error repeats the URL, which is not secret but is noise; the token is only
		// ever in a header.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", op, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if err != nil {
		return fmt.Errorf("%s: reading the response: %w", op, err)
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
		Message string `json:"message"` // a REST-style error, as a 401 sends
	}
	jsonErr := json.Unmarshal(data, &env)
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("%s: %s: the token was refused (%s)", op, resp.Status, TokenEnv)
	case resp.StatusCode/100 != 2:
		return &statusError{op: op, code: resp.StatusCode, text: resp.Status + suffix(env.Message)}
	case jsonErr != nil:
		return fmt.Errorf("%s: unreadable response: %w", op, jsonErr)
	case len(env.Errors) > 0:
		e := &graphQLError{op: op}
		for _, x := range env.Errors {
			e.msgs = append(e.msgs, x.Message)
			e.notFound = e.notFound || x.Type == "NOT_FOUND"
		}
		return e
	case len(env.Data) == 0 || string(env.Data) == "null":
		return fmt.Errorf("%s: the response held no data", op)
	}
	return json.Unmarshal(env.Data, out)
}

// graphQLError is the errors a GraphQL response carried.
type graphQLError struct {
	op       string
	msgs     []string
	notFound bool
}

func (e *graphQLError) Error() string { return e.op + ": " + strings.Join(e.msgs, "; ") }

func suffix(msg string) string {
	if msg == "" {
		return ""
	}
	return ": " + msg
}
