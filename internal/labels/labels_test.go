package labels

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseYAML(t *testing.T) {
	input := `
# Top comment
---
- name: bug
  color: "#D73A4A" # inline comment
  description: Something isn't working

- name: 'needs:human'
  color: 0075ca
  description: 'It''s waiting for a human'
  from: needs-human

- { name: "area/cli", color: "123456", description: "CLI: flags & \"args\"" }

-
  name: bare
  color: abcdef
...
`
	got, err := Parse([]byte(input), "labels.yml")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	want := []Spec{
		{Name: "bug", Color: "d73a4a", Description: "Something isn't working"},
		{Name: "needs:human", Color: "0075ca", Description: "It's waiting for a human", From: "needs-human"},
		{Name: "area/cli", Color: "123456", Description: `CLI: flags & "args"`},
		{Name: "bare", Color: "abcdef", Description: ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseEmpty(t *testing.T) {
	for _, input := range []string{"", "# only comments\n", "---\n[]\n"} {
		got, err := Parse([]byte(input), "empty.yml")
		if err != nil {
			t.Fatalf("Parse(%q) error: %v", input, err)
		}
		if len(got) != 0 {
			t.Fatalf("Parse(%q) = %+v, want empty", input, got)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"missing name", "- color: d73a4a\n", "name"},
		{"missing color", "- name: bug\n", "color"},
		{"bad color length", "- name: bug\n  color: fff\n", "color"},
		{"bad color hex", "- name: bug\n  color: gggggg\n", "color"},
		{"unknown key", "- name: bug\n  color: d73a4a\n  colour: d73a4a\n", "unknown key"},
		{"duplicate key", "- name: bug\n  color: d73a4a\n  color: 000000\n", "duplicate key"},
		{"duplicate name case-insensitive", "- name: Bug\n  color: d73a4a\n- name: bug\n  color: d73a4a\n", "duplicate label"},
		{"duplicate from case-insensitive", "- name: a\n  color: d73a4a\n  from: Old\n- name: b\n  color: d73a4a\n  from: old\n", "duplicate from"},
		{"from equals name", "- name: bug\n  color: d73a4a\n  from: Bug\n", "same as name"},
		{"from matches another name", "- name: a\n  color: d73a4a\n- name: b\n  color: d73a4a\n  from: A\n", "matches another label"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml), "bad.yml")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestBuildPlanTable(t *testing.T) {
	desired, err := Load(filepath.Join("..", "..", "testdata", "labels", "labels.yml"))
	if err != nil {
		t.Fatal(err)
	}
	rawRemote, err := os.ReadFile(filepath.Join("..", "..", "testdata", "labels", "remote.json"))
	if err != nil {
		t.Fatal(err)
	}
	var remote []Label
	if err := json.Unmarshal(rawRemote, &remote); err != nil {
		t.Fatal(err)
	}

	t.Run("without prune", func(t *testing.T) {
		p := Build(desired, remote, false)
		wantActions := []struct {
			action Action
			prefix string
		}{
			{ActionOK, "OK bug"},
			{ActionEdit, "EDIT enhancement"},
			{ActionRename, "RENAME needs-human -> needs:human"},
			{ActionCreate, "CREATE security"},
			{ActionConflict, "CONFLICT documentation -> docs"},
			{ActionUnmanaged, "UNMANAGED wontfix"},
		}
		if len(p.Steps) != len(wantActions) {
			t.Fatalf("got %d steps (%v), want %d", len(p.Steps), p.Lines(), len(wantActions))
		}
		for i, w := range wantActions {
			got := p.Steps[i]
			if got.Action != w.action {
				t.Errorf("step %d: action = %s, want %s (line %q)", i, got.Action, w.action, got.Line())
			}
			if !strings.HasPrefix(got.Line(), w.prefix) {
				t.Errorf("step %d: line = %q, want prefix %q", i, got.Line(), w.prefix)
			}
		}
		if !p.HasConflicts() {
			t.Error("expected HasConflicts() == true")
		}
		if !p.NeedsAttention() {
			t.Error("expected NeedsAttention() == true")
		}
	})

	t.Run("with prune", func(t *testing.T) {
		p := Build(desired, remote, true)
		last := p.Steps[len(p.Steps)-1]
		if last.Action != ActionPrune || last.Line() != "PRUNE wontfix" {
			t.Fatalf("last step = %s %q, want PRUNE wontfix", last.Action, last.Line())
		}
		// Conflict source "documentation" must NOT be listed as PRUNE.
		for _, s := range p.Steps {
			if s.Action == ActionPrune && strings.EqualFold(s.Name, "documentation") {
				t.Fatalf("conflict source was scheduled for PRUNE: %s", s.Line())
			}
		}
	})
}

func TestBuildCaseInsensitiveMatch(t *testing.T) {
	desired := []Spec{{Name: "bug", Color: "d73a4a", Description: "broken"}}
	remote := []Label{{Name: "Bug", Color: "D73A4A", Description: "broken"}}
	p := Build(desired, remote, false)
	if len(p.Steps) != 1 || p.Steps[0].Action != ActionEdit || p.Steps[0].From != "Bug" {
		t.Fatalf("got %+v, want EDIT from Bug to bug", p.Steps)
	}
	if !strings.Contains(p.Steps[0].Line(), `name "Bug" -> "bug"`) {
		t.Fatalf("line = %q, want name diff", p.Steps[0].Line())
	}
}

func TestNeedsAttentionIgnoresUnmanaged(t *testing.T) {
	desired := []Spec{{Name: "bug", Color: "d73a4a", Description: "broken"}}
	remote := []Label{
		{Name: "bug", Color: "d73a4a", Description: "broken"},
		{Name: "extra", Color: "ffffff", Description: ""},
	}
	pNoPrune := Build(desired, remote, false)
	if pNoPrune.NeedsAttention() {
		t.Fatalf("unmanaged-only plan should not need attention: %v", pNoPrune.Lines())
	}
	pPrune := Build(desired, remote, true)
	if !pPrune.NeedsAttention() {
		t.Fatalf("prune plan should need attention: %v", pPrune.Lines())
	}
}

type fakeStore struct {
	remote []Label
	calls  []string
}

func (f *fakeStore) ListLabels(context.Context, string, string) ([]Label, error) {
	return f.remote, nil
}
func (f *fakeStore) CreateLabel(_ context.Context, _, _ string, l Label) error {
	f.calls = append(f.calls, "CREATE "+l.Name+" "+l.Color)
	return nil
}
func (f *fakeStore) UpdateLabel(_ context.Context, _, _, cur string, l Label) error {
	f.calls = append(f.calls, "UPDATE "+cur+"->"+l.Name+" "+l.Color)
	return nil
}
func (f *fakeStore) DeleteLabel(_ context.Context, _, _, name string) error {
	f.calls = append(f.calls, "DELETE "+name)
	return nil
}

func TestApplyRefusesConflictBeforeFirstWrite(t *testing.T) {
	desired := []Spec{
		{Name: "new-one", Color: "111111"},
		{Name: "docs", Color: "222222", From: "documentation"},
	}
	remote := []Label{
		{Name: "docs", Color: "222222"},
		{Name: "documentation", Color: "222222"},
		{Name: "extra", Color: "333333"},
	}
	p := Build(desired, remote, true)
	st := &fakeStore{remote: remote}
	err := Apply(context.Background(), st, "acme", "widgets", p, true)
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("Apply err = %v, want conflict refusal", err)
	}
	if len(st.calls) != 0 {
		t.Fatalf("Apply made writes despite conflict: %v", st.calls)
	}
}

func TestApplyOrderAndPruneGuard(t *testing.T) {
	desired := []Spec{
		{Name: "bug", Color: "d73a4a", Description: "same"},
		{Name: "enhancement", Color: "0075ca", Description: "updated"},
		{Name: "needs:human", Color: "e4e669", Description: "gate", From: "needs-human"},
		{Name: "security", Color: "b60205", Description: "sec"},
	}
	remote := []Label{
		{Name: "bug", Color: "d73a4a", Description: "same"},
		{Name: "enhancement", Color: "a2eeef", Description: "old"},
		{Name: "needs-human", Color: "e4e669", Description: "gate"},
		{Name: "wontfix", Color: "ffffff", Description: ""},
	}

	t.Run("without prune", func(t *testing.T) {
		p := Build(desired, remote, false)
		st := &fakeStore{remote: remote}
		if err := Apply(context.Background(), st, "acme", "widgets", p, false); err != nil {
			t.Fatal(err)
		}
		want := []string{
			"UPDATE needs-human->needs:human e4e669",
			"UPDATE enhancement->enhancement 0075ca",
			"CREATE security b60205",
		}
		if !reflect.DeepEqual(st.calls, want) {
			t.Fatalf("calls = %v, want %v", st.calls, want)
		}
	})

	t.Run("prune flag guard even if plan has PRUNE", func(t *testing.T) {
		p := Build(desired, remote, true)
		st := &fakeStore{remote: remote}
		if err := Apply(context.Background(), st, "acme", "widgets", p, false); err != nil {
			t.Fatal(err)
		}
		for _, c := range st.calls {
			if strings.HasPrefix(c, "DELETE ") {
				t.Fatalf("DELETE called with prune=false: %v", st.calls)
			}
		}
	})

	t.Run("with prune", func(t *testing.T) {
		p := Build(desired, remote, true)
		st := &fakeStore{remote: remote}
		if err := Apply(context.Background(), st, "acme", "widgets", p, true); err != nil {
			t.Fatal(err)
		}
		want := []string{
			"UPDATE needs-human->needs:human e4e669",
			"UPDATE enhancement->enhancement 0075ca",
			"CREATE security b60205",
			"DELETE wontfix",
		}
		if !reflect.DeepEqual(st.calls, want) {
			t.Fatalf("calls = %v, want %v", st.calls, want)
		}
	})
}

func TestRESTClientOperations(t *testing.T) {
	var seen []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-label-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		seen = append(seen, r.Method+" "+r.URL.EscapedPath())
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		switch r.Method {
		case http.MethodGet:
			w.Write([]byte(`[{"name":"bug","color":"D73A4A","description":"broken"}]`))
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{}`))
		case http.MethodPatch:
			w.Write([]byte(`{}`))
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	c := NewRESTClient(srv.URL, "secret-label-token", srv.Client())
	if strings.Contains(c.String(), "secret-label-token") {
		t.Fatalf("String() leaked token: %s", c.String())
	}
	ctx := context.Background()
	got, err := c.ListLabels(ctx, "acme", "widgets")
	if err != nil || len(got) != 1 || got[0].Name != "bug" || got[0].Color != "d73a4a" {
		t.Fatalf("ListLabels = %+v, %v", got, err)
	}
	if err := c.CreateLabel(ctx, "acme", "widgets", Label{Name: "area/cli", Color: "123456", Description: "cli"}); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateLabel(ctx, "acme", "widgets", "area/old", Label{Name: "area/new", Color: "abcdef", Description: "renamed"}); err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateLabel(ctx, "acme", "widgets", "bug", Label{Name: "bug", Color: "000000", Description: "edited"}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteLabel(ctx, "acme", "widgets", "good first issue"); err != nil {
		t.Fatal(err)
	}
	wantSeen := []string{
		"GET /repos/acme/widgets/labels",
		"POST /repos/acme/widgets/labels",
		"PATCH /repos/acme/widgets/labels/area%2Fold",
		"PATCH /repos/acme/widgets/labels/bug",
		"DELETE /repos/acme/widgets/labels/good%20first%20issue",
	}
	if !reflect.DeepEqual(seen, wantSeen) {
		t.Fatalf("seen = %v, want %v", seen, wantSeen)
	}
	if bodies[2]["new_name"] != "area/new" {
		t.Fatalf("rename body missing new_name: %v", bodies[2])
	}
	if _, hasNewName := bodies[3]["new_name"]; hasNewName {
		t.Fatalf("same-name edit should omit new_name: %v", bodies[3])
	}
}
