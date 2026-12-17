package lane

import (
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/agentctx"
)

func TestRouteModelClassRules(t *testing.T) {
	co := agentctx.ParseCodeowners([]byte(`
/internal/auth/ @security
docs/adapter.md @owner
*.sql @dba
`))
	repoFiles := []string{
		"internal/auth/token.go",
		"internal/export/csv.go",
		"docs/adapter.md",
		"docs/guide.md",
		"docs/adr/0018-routing.md",
		"migrations/001.sql",
		"scripts/clean.sh",
	}

	cases := []struct {
		name      string
		in        RouteInput
		wantClass string
		wantNote  string
	}{
		{"XS feat -> small", RouteInput{Size: "XS", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/export"}}, ModelClassSmall, "size XS"},
		{"S fix -> small", RouteInput{Size: "S", Type: "fix", ItemClass: ClassRoutine, Paths: []string{"internal/export"}}, ModelClassSmall, "size S"},
		{"M feat -> medium", RouteInput{Size: "M", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/export"}}, ModelClassMedium, "size M"},
		{"L feat -> large", RouteInput{Size: "L", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/export"}}, ModelClassLarge, "size L"},
		{"XL feat -> large", RouteInput{Size: "XL", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/export"}}, ModelClassLarge, "size XL"},
		{"empty size defaults to medium", RouteInput{Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/export"}}, ModelClassMedium, "default size"},

		{"M docs steps down to small", RouteInput{Size: "M", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/guide.md"}, Codeowners: co, RepoFiles: repoFiles}, ModelClassSmall, "docs one class down"},
		{"L chore steps down to medium", RouteInput{Size: "L", Type: "chore", ItemClass: ClassRoutine, Paths: []string{"scripts/clean.sh"}, Codeowners: co, RepoFiles: repoFiles}, ModelClassMedium, "chore one class down"},
		{"XL docs steps down to medium", RouteInput{Size: "XL", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/guide.md"}, Codeowners: co, RepoFiles: repoFiles}, ModelClassMedium, "docs one class down"},
		{"S docs stays small", RouteInput{Size: "S", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/guide.md"}}, ModelClassSmall, "size S"},

		{"architecture item is at least large even for XS docs", RouteInput{Size: "XS", Type: "docs", ItemClass: ClassArchitecture, Paths: []string{"docs/guide.md"}}, ModelClassLarge, "architecture"},
		{"ADR file path is at least large even for XS docs", RouteInput{Size: "XS", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/adr/0018-routing.md"}}, ModelClassLarge, "ADR"},
		{"ADR dir path is at least large", RouteInput{Size: "S", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/adr"}}, ModelClassLarge, "ADR"},
		{"adrs path is at least large", RouteInput{Size: "S", Type: "chore", ItemClass: ClassRoutine, Paths: []string{"adrs/0001.md"}}, ModelClassLarge, "ADR"},

		{"code-owned directory is at least large even for XS chore", RouteInput{Size: "XS", Type: "chore", ItemClass: ClassRoutine, Paths: []string{"internal/auth"}, Codeowners: co, RepoFiles: repoFiles}, ModelClassLarge, "code-owned"},
		{"code-owned directory without RepoFiles still matches dir rule", RouteInput{Size: "S", Type: "fix", ItemClass: ClassRoutine, Paths: []string{"internal/auth"}, Codeowners: co}, ModelClassLarge, "code-owned"},
		{"code-owned file is at least large even for S docs", RouteInput{Size: "S", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/adapter.md"}, Codeowners: co, RepoFiles: repoFiles}, ModelClassLarge, "code-owned"},
		{"code-owned wildcard file inside predicted dir is at least large", RouteInput{Size: "S", Type: "chore", ItemClass: ClassRoutine, Paths: []string{"migrations"}, Codeowners: co, RepoFiles: repoFiles}, ModelClassLarge, "code-owned"},
		{"unowned path stays by size", RouteInput{Size: "S", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/export"}, Codeowners: co, RepoFiles: repoFiles}, ModelClassSmall, "size S"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RouteModelClass(tc.in)
			if got.Class != tc.wantClass || got.MinClass != tc.wantClass {
				t.Fatalf("RouteModelClass = %+v, want class/min %q", got, tc.wantClass)
			}
			if !strings.Contains(got.Reason, tc.wantNote) {
				t.Errorf("reason = %q, want substring %q", got.Reason, tc.wantNote)
			}
		})
	}
}

func TestPathCodeOwnedUnownedSubdir(t *testing.T) {
	co := agentctx.ParseCodeowners([]byte("* @default\n/docs/\n"))
	files := []string{"docs/guide.md", "internal/app.go"}
	if PathCodeOwned(co, "docs", files) {
		t.Error("docs directory cleared in CODEOWNERS should not be code-owned")
	}
	if !PathCodeOwned(co, "internal", files) {
		t.Error("internal directory should be code-owned via default rule")
	}
	if !PathCodeOwned(co, ".", files) {
		t.Error("repo root '.' should be code-owned when files are owned")
	}
}

func TestCheckProposedModelClass(t *testing.T) {
	co := agentctx.ParseCodeowners([]byte("/internal/auth/ @security\n"))

	cases := []struct {
		name     string
		in       RouteInput
		proposed string
		want     string
		wantErr  string
	}{
		{"S feat accepts small", RouteInput{Size: "S", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/x"}}, "small", ModelClassSmall, ""},
		{"S feat allows raising to medium", RouteInput{Size: "S", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/x"}}, "medium", ModelClassMedium, ""},
		{"M feat refuses small", RouteInput{Size: "M", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/x"}}, "small", "", "breaks routing rule"},
		{"L feat refuses medium", RouteInput{Size: "L", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/x"}}, "medium", "", "breaks routing rule"},
		{"L docs allows one down (medium)", RouteInput{Size: "L", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/guide.md"}}, "medium", ModelClassMedium, ""},
		{"L docs allows keeping large", RouteInput{Size: "L", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/guide.md"}}, "large", ModelClassLarge, ""},
		{"L docs refuses two down (small)", RouteInput{Size: "L", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/guide.md"}}, "small", "", "breaks routing rule"},
		{"ADR refuses medium even for XS docs", RouteInput{Size: "XS", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/adr/0018.md"}}, "medium", "", "breaks routing rule"},
		{"ADR accepts large", RouteInput{Size: "XS", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/adr/0018.md"}}, "large", ModelClassLarge, ""},
		{"code-owned refuses medium", RouteInput{Size: "S", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/auth"}, Codeowners: co}, "medium", "", "breaks routing rule"},
		{"architecture refuses medium", RouteInput{Size: "S", Type: "feat", ItemClass: ClassArchitecture, Paths: []string{"internal/x"}}, "medium", "", "breaks routing rule"},
		{"unknown class refused", RouteInput{Size: "S", Type: "feat"}, "huge", "", "unknown model class"},
		{"pinned refused as proposal", RouteInput{Size: "S", Type: "feat"}, "pinned", "", "unknown model class"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CheckProposedModelClass(tc.in, tc.proposed)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolveModelAutoAndRouteOptIn(t *testing.T) {
	baseModels := adapter.Models{
		Claude: adapter.ModelSet{Small: "claude-haiku-4-5", Medium: "claude-sonnet-5-5", Large: "claude-opus-5-5"},
		Agy:    adapter.ModelSet{Medium: "gemini-4-neon-medium", Large: "gemini-4-neon-high"},
	}

	t.Run("model=auto routes by rule and marks Routed=true", func(t *testing.T) {
		got, err := ResolveModel(ModelInput{
			PinnedModel: "auto",
			Harness:     "claude",
			Models:      baseModels,
			Route:       RouteInput{Size: "S", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/x"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !got.Routed || got.Source != ModelSourceRouted || got.Class != ModelClassSmall || got.Model != "claude-haiku-4-5" {
			t.Fatalf("got %+v, want routed small claude-haiku-4-5", got)
		}
	})

	t.Run("[models] route = true routes with no PinnedModel", func(t *testing.T) {
		routedModels := baseModels
		routedModels.Route = true
		got, err := ResolveModel(ModelInput{
			Harness: "claude",
			Models:  routedModels,
			Route:   RouteInput{Size: "M", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/x"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !got.Routed || got.Source != ModelSourceRouted || got.Class != ModelClassMedium || got.Model != "claude-sonnet-5-5" {
			t.Fatalf("got %+v, want routed medium claude-sonnet-5-5", got)
		}
	})

	t.Run("pinned run model wins over [models] route = true", func(t *testing.T) {
		routedModels := baseModels
		routedModels.Route = true
		got, err := ResolveModel(ModelInput{
			PinnedModel: "claude-opus-5-5",
			Harness:     "claude",
			Models:      routedModels,
			Route:       RouteInput{Size: "XS", Type: "docs", ItemClass: ClassRoutine, Paths: []string{"docs/guide.md"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Routed || got.Class != ModelClassPinned || got.Model != "claude-opus-5-5" {
			t.Fatalf("got %+v, want pinned claude-opus-5-5", got)
		}
	})

	t.Run("--self refuses auto", func(t *testing.T) {
		_, err := ResolveModel(ModelInput{Self: true, PinnedModel: "auto"})
		if err == nil || !strings.Contains(err.Error(), "auto") {
			t.Fatalf("err = %v, want refusal of auto for --self", err)
		}
	})

	t.Run("item model:<class> label stays pinned (Routed=false) even with model=auto", func(t *testing.T) {
		got, err := ResolveModel(ModelInput{
			PinnedModel: "auto",
			Harness:     "claude",
			Models:      baseModels,
			ItemLabels:  []string{"model:small"},
			Route:       RouteInput{Size: "L", Type: "feat", ItemClass: ClassArchitecture},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Routed || got.Source != ModelSourceLabelClass || got.Class != ModelClassSmall {
			t.Fatalf("got %+v, want unrouted label_class small", got)
		}
	})

	t.Run("model:auto item label is refused", func(t *testing.T) {
		_, err := ResolveModel(ModelInput{
			Harness:    "claude",
			Models:     baseModels,
			ItemLabels: []string{"model:auto"},
		})
		if err == nil || !strings.Contains(err.Error(), "not a model class") {
			t.Fatalf("err = %v, want invalid model label", err)
		}
	})

	t.Run("proposed class accepted when valid and refused when breaking rule", func(t *testing.T) {
		got, err := ResolveModel(ModelInput{
			PinnedModel:   "auto",
			Harness:       "claude",
			Models:        baseModels,
			ProposedClass: "medium",
			Route:         RouteInput{Size: "S", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/x"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !got.Routed || got.Class != ModelClassMedium || got.Model != "claude-sonnet-5-5" {
			t.Fatalf("got %+v, want routed medium", got)
		}

		_, err = ResolveModel(ModelInput{
			PinnedModel:   "auto",
			Harness:       "claude",
			Models:        baseModels,
			ProposedClass: "small",
			Route:         RouteInput{Size: "M", Type: "feat", ItemClass: ClassRoutine, Paths: []string{"internal/x"}},
		})
		if err == nil || !strings.Contains(err.Error(), "breaks routing rule") {
			t.Fatalf("err = %v, want breaks routing rule", err)
		}
	})
}

func TestNextModelClass(t *testing.T) {
	full := adapter.Models{
		Claude: adapter.ModelSet{Small: "claude-haiku-4-5", Medium: "claude-sonnet-5-5", Large: "claude-opus-5-5"},
		Agy:    adapter.ModelSet{Small: "gemini-4-flash", Large: "gemini-4-neon-high"},
	}

	m, c, ok := NextModelClass(full, "claude", ModelClassSmall, "claude-haiku-4-5")
	if !ok || c != ModelClassMedium || m != "claude-sonnet-5-5" {
		t.Fatalf("small->medium = (%q, %q, %v)", m, c, ok)
	}
	m, c, ok = NextModelClass(full, "claude", ModelClassMedium, "claude-sonnet-5-5")
	if !ok || c != ModelClassLarge || m != "claude-opus-5-5" {
		t.Fatalf("medium->large = (%q, %q, %v)", m, c, ok)
	}
	if _, _, ok := NextModelClass(full, "claude", ModelClassLarge, "claude-opus-5-5"); ok {
		t.Error("large should have no next class")
	}
	if _, _, ok := NextModelClass(full, "claude", ModelClassPinned, "claude-haiku-4-5"); ok {
		t.Error("pinned should never escalate")
	}
	// Missing medium skips directly from small to large on agy.
	m, c, ok = NextModelClass(full, "agy", ModelClassSmall, "gemini-4-flash")
	if !ok || c != ModelClassLarge || m != "gemini-4-neon-high" {
		t.Fatalf("agy small->large = (%q, %q, %v)", m, c, ok)
	}
	// Only small mapped: no higher class exists.
	onlySmall := adapter.Models{Claude: adapter.ModelSet{Small: "claude-haiku-4-5"}}
	if _, _, ok := NextModelClass(onlySmall, "claude", ModelClassSmall, "claude-haiku-4-5"); ok {
		t.Error("single-class harness should not escalate to the same class")
	}
}
