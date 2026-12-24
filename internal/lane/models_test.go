package lane

import (
	"errors"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
)

func TestMapModelClassAndFallback(t *testing.T) {
	const (
		cs = "claude-haiku-4-5"
		cm = "claude-sonnet-5-5"
		cl = "claude-opus-5-5"
		as = "gemini-4-flash"
		am = "gemini-4-neon-medium"
		al = "gemini-4-neon-high"
	)

	cases := []struct {
		name      string
		models    adapter.Models
		harness   string
		req       string
		wantModel string
		wantClass string
		wantErr   string
	}{
		// All three mapped on claude and agy.
		{"claude full small", adapter.Models{Claude: adapter.ModelSet{Small: cs, Medium: cm, Large: cl}}, "claude", "small", cs, "small", ""},
		{"claude full medium", adapter.Models{Claude: adapter.ModelSet{Small: cs, Medium: cm, Large: cl}}, "claude", "medium", cm, "medium", ""},
		{"claude full large", adapter.Models{Claude: adapter.ModelSet{Small: cs, Medium: cm, Large: cl}}, "claude", "large", cl, "large", ""},
		{"agy full small", adapter.Models{Agy: adapter.ModelSet{Small: as, Medium: am, Large: al}}, "agy", "small", as, "small", ""},
		{"agy full medium", adapter.Models{Agy: adapter.ModelSet{Small: as, Medium: am, Large: al}}, "agy", "medium", am, "medium", ""},
		{"agy full large", adapter.Models{Agy: adapter.ModelSet{Small: as, Medium: am, Large: al}}, "agy", "large", al, "large", ""},
		{"case insensitive class", adapter.Models{Claude: adapter.ModelSet{Small: cs}}, "claude", "SMALL", cs, "small", ""},

		// Subset: {small, medium} -> large falls to medium.
		{"missing large falls to medium", adapter.Models{Claude: adapter.ModelSet{Small: cs, Medium: cm}}, "claude", "large", cm, "medium", ""},
		// Subset: {medium, large} -> small falls to medium.
		{"missing small falls to medium", adapter.Models{Agy: adapter.ModelSet{Medium: am, Large: al}}, "agy", "small", am, "medium", ""},
		// Subset: {small, large} -> medium is equidistant and prefers larger (large).
		{"missing medium falls to large on tie", adapter.Models{Claude: adapter.ModelSet{Small: cs, Large: cl}}, "claude", "medium", cl, "large", ""},
		// Subset: {small} -> medium and large both fall to small.
		{"only small: medium falls to small", adapter.Models{Claude: adapter.ModelSet{Small: cs}}, "claude", "medium", cs, "small", ""},
		{"only small: large falls to small", adapter.Models{Claude: adapter.ModelSet{Small: cs}}, "claude", "large", cs, "small", ""},
		// Subset: {medium} -> small and large both fall to medium.
		{"only medium: small falls to medium", adapter.Models{Agy: adapter.ModelSet{Medium: am}}, "agy", "small", am, "medium", ""},
		{"only medium: large falls to medium", adapter.Models{Agy: adapter.ModelSet{Medium: am}}, "agy", "large", am, "medium", ""},
		// Subset: {large} -> small and medium both fall to large.
		{"only large: small falls to large", adapter.Models{Agy: adapter.ModelSet{Large: al}}, "agy", "small", al, "large", ""},
		{"only large: medium falls to large", adapter.Models{Agy: adapter.ModelSet{Large: al}}, "agy", "medium", al, "large", ""},

		// Per-harness isolation: agy mapping does not bleed into claude.
		{"harness has no mapping even when other does", adapter.Models{Agy: adapter.ModelSet{Large: al}}, "claude", "large", "", "", "maps no model classes"},
		{"empty models", adapter.Models{}, "agy", "small", "", "", "maps no model classes"},
		{"unknown class", adapter.Models{Claude: adapter.ModelSet{Large: cl}}, "claude", "xlarge", "", "", "unknown model class"},
		{"unknown harness", adapter.Models{Claude: adapter.ModelSet{Large: cl}}, "no-such-harness", "large", "", "", "unknown harness"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotModel, gotClass, err := MapModelClass(tc.models, tc.harness, tc.req)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotModel != tc.wantModel || gotClass != tc.wantClass {
				t.Fatalf("got (%q, %q), want (%q, %q)", gotModel, gotClass, tc.wantModel, tc.wantClass)
			}
		})
	}
}

func TestParseModelLabel(t *testing.T) {
	cases := []struct {
		name      string
		item, spc []string
		wantVal   string
		wantClass bool
		wantFound bool
		wantErr   string
	}{
		{"no labels", nil, nil, "", false, false, ""},
		{"unrelated labels", []string{"bug", "risk:high"}, []string{"area:cli"}, "", false, false, ""},
		{"class on issue", []string{"model:small"}, nil, "small", true, true, ""},
		{"class in spec", nil, []string{"Model:LARGE"}, "large", true, true, ""},
		{"named model on issue", []string{"model:claude-opus-5-5"}, nil, "claude-opus-5-5", false, true, ""},
		{"named model in spec preserves case", nil, []string{"MODEL:Gemini-4-Neon"}, "Gemini-4-Neon", false, true, ""},
		{"duplicate matching class across issue and spec", []string{"model:medium"}, []string{"Model:Medium"}, "medium", true, true, ""},
		{"duplicate matching named model", []string{"model:claude-sonnet-5-5"}, []string{"model:claude-sonnet-5-5"}, "claude-sonnet-5-5", false, true, ""},
		{"conflicting classes", []string{"model:small"}, []string{"model:large"}, "", false, false, "conflicting model labels"},
		{"conflicting class and name", []string{"model:small", "model:claude-opus-5-5"}, nil, "", false, false, "conflicting model labels"},
		{"empty value", []string{"model:"}, nil, "", false, false, "empty"},
		{"whitespace value", []string{"model:   "}, nil, "", false, false, "empty"},
		{"space in name", []string{"model:claude opus"}, nil, "", false, false, "one word"},
		{"colon in name", []string{"model:claude:opus"}, nil, "", false, false, "one word"},
		{"reserved pinned value", []string{"model:pinned"}, nil, "", false, false, "not a model class"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			val, isClass, found, err := ParseModelLabel(tc.item, tc.spc)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if val != tc.wantVal || isClass != tc.wantClass || found != tc.wantFound {
				t.Fatalf("got (%q, class=%v, found=%v), want (%q, class=%v, found=%v)",
					val, isClass, found, tc.wantVal, tc.wantClass, tc.wantFound)
			}
		})
	}
}

func TestResolveModelPinnedFormsAndClasses(t *testing.T) {
	models := adapter.Models{
		Claude: adapter.ModelSet{Small: "claude-haiku-4-5", Medium: "claude-sonnet-5-5", Large: "claude-opus-5-5"},
		Agy:    adapter.ModelSet{Medium: "gemini-4-neon-medium", Large: "gemini-4-neon-high"},
	}

	t.Run("form 1: --self always wins with session model and pinned class", func(t *testing.T) {
		got, err := ResolveModel(ModelInput{
			Self:        true,
			PinnedModel: "claude-opus-5-5",
			Harness:     "claude",
			Models:      models,
			ItemLabels:  []string{"model:small"},
			SpecLabels:  []string{"model:claude-haiku-4-5"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Model != "claude-opus-5-5" || got.Class != ModelClassPinned || got.Source != ModelSourceSelf {
			t.Fatalf("got %+v, want model=claude-opus-5-5 class=pinned source=self", got)
		}
	})

	t.Run("form 1: --self refuses empty model even if item has label", func(t *testing.T) {
		_, err := ResolveModel(ModelInput{
			Self:       true,
			ItemLabels: []string{"model:claude-opus-5-5"},
		})
		if err == nil || !strings.Contains(err.Error(), "no model") {
			t.Fatalf("err = %v, want no model", err)
		}
	})

	t.Run("form 2: foreman/run model=<name> wins over item labels and adapter classes", func(t *testing.T) {
		got, err := ResolveModel(ModelInput{
			PinnedModel: "claude-sonnet-5-5",
			Harness:     "claude",
			Models:      models,
			ItemLabels:  []string{"model:small"},
			SpecLabels:  []string{"model:claude-haiku-4-5"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Model != "claude-sonnet-5-5" || got.Class != ModelClassPinned || got.Source != ModelSourcePinned {
			t.Fatalf("got %+v, want model=claude-sonnet-5-5 class=pinned source=pinned", got)
		}
	})

	t.Run("form 3a: item model:<name> label pins named model with pinned class", func(t *testing.T) {
		got, err := ResolveModel(ModelInput{
			Harness:    "claude",
			Models:     models,
			ItemLabels: []string{"model:claude-opus-5-5-special"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Model != "claude-opus-5-5-special" || got.Class != ModelClassPinned || got.Source != ModelSourceLabelModel {
			t.Fatalf("got %+v, want model=claude-opus-5-5-special class=pinned source=label_model", got)
		}
	})

	t.Run("form 3b: item model:<class> label maps per harness", func(t *testing.T) {
		got, err := ResolveModel(ModelInput{
			Harness:    "claude",
			Models:     models,
			ItemLabels: []string{"model:small"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Model != "claude-haiku-4-5" || got.Class != ModelClassSmall || got.RequestedClass != ModelClassSmall || got.Source != ModelSourceLabelClass {
			t.Fatalf("got %+v, want claude-haiku-4-5 / small", got)
		}
	})

	t.Run("form 3b: item model:<class> falls back to nearest mapped class on agy", func(t *testing.T) {
		got, err := ResolveModel(ModelInput{
			Harness:    "agy",
			Models:     models,
			SpecLabels: []string{"model:small"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.Model != "gemini-4-neon-medium" || got.Class != ModelClassMedium || got.RequestedClass != ModelClassSmall || got.Source != ModelSourceLabelClass {
			t.Fatalf("got %+v, want gemini-4-neon-medium / medium (requested small)", got)
		}
	})

	t.Run("no pin and no label refuses", func(t *testing.T) {
		_, err := ResolveModel(ModelInput{
			Harness: "claude",
			Models:  models,
		})
		if err == nil || !strings.Contains(err.Error(), "no model") {
			t.Fatalf("err = %v, want no model", err)
		}
	})
}

func TestPickHarness(t *testing.T) {
	found := func(bins ...string) func(string) (string, error) {
		m := map[string]bool{}
		for _, b := range bins {
			m[b] = true
		}
		return func(bin string) (string, error) {
			if m[bin] {
				return "/usr/bin/" + bin, nil
			}
			return "", errors.New("not found")
		}
	}

	h, err := PickHarness([]string{"claude", "agy"}, found("agy"))
	if err != nil || h != "agy" {
		t.Fatalf("PickHarness = (%q, %v), want agy", h, err)
	}
	if _, err := PickHarness([]string{"claude", "agy"}, found()); err == nil || !strings.Contains(err.Error(), "no harness") {
		t.Fatalf("none installed: err = %v", err)
	}
	if _, err := PickHarness([]string{"no-such-harness"}, found("no-such-harness")); err == nil || !strings.Contains(err.Error(), "unknown harness") {
		t.Fatalf("unknown harness: err = %v", err)
	}
}
