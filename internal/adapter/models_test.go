package adapter

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestModelsDefaults(t *testing.T) {
	a, err := Parse([]byte(minimal), "/work/acme-widgets/.hyperion.toml")
	if err != nil {
		t.Fatal(err)
	}
	want := Defaults().Models
	if a.Models != want {
		t.Fatalf("Models = %+v, want %+v", a.Models, want)
	}
	if a.Models.Route {
		t.Error("Models.Route = true, want false")
	}
	if a.Models.LargeMinRemaining != DefaultLargeMinRemaining {
		t.Errorf("Models.LargeMinRemaining = %d, want %d", a.Models.LargeMinRemaining, DefaultLargeMinRemaining)
	}
	if got := a.Models.ForHarness("claude"); got != (ModelSet{}) {
		t.Errorf("ForHarness(claude) = %+v, want empty", got)
	}
	if got := a.Models.ForHarness("unknown"); got != (ModelSet{}) {
		t.Errorf("ForHarness(unknown) = %+v, want empty", got)
	}
}

func TestModelsValidAndErrors(t *testing.T) {
	full := minimal + `
[models.claude]
small  = "claude-haiku-4-5"
medium = "claude-sonnet-5-5"
large  = "claude-opus-5-5"

[models.agy]
medium = "gemini-4-neon-medium"
large  = "gemini-4-neon-high"
`
	a, err := Parse([]byte(full), "/work/acme-widgets/.hyperion.toml")
	if err != nil {
		t.Fatalf("valid [models] rejected: %v", err)
	}
	wantClaude := ModelSet{Small: "claude-haiku-4-5", Medium: "claude-sonnet-5-5", Large: "claude-opus-5-5"}
	wantAgy := ModelSet{Medium: "gemini-4-neon-medium", Large: "gemini-4-neon-high"}
	if a.Models.ForHarness("claude") != wantClaude {
		t.Errorf("claude = %+v, want %+v", a.Models.ForHarness("claude"), wantClaude)
	}
	if a.Models.ForHarness("agy") != wantAgy {
		t.Errorf("agy = %+v, want %+v", a.Models.ForHarness("agy"), wantAgy)
	}

	bad := []struct {
		name string
		body string
		key  string
		want string
	}{
		{"empty small", "\n[models.claude]\nsmall = \"\"\n", "models.claude.small", "empty"},
		{"whitespace medium", "\n[models.agy]\nmedium = \"   \"\n", "models.agy.medium", "empty"},
		{"space in model", "\n[models.claude]\nlarge = \"claude opus\"\n", "models.claude.large", "one word"},
		{"colon in model", "\n[models.agy]\nsmall = \"agy:gemini\"\n", "models.agy.small", "one word"},
		{"newline in model", "\n[models.claude]\nsmall = \"a\\nb\"\n", "models.claude.small", "one word"},
		{"unknown class", "\n[models.claude]\nxlarge = \"claude-opus-5-5\"\n", "models.claude.xlarge", "unknown key"},
		{"unknown harness", "\n[models.codex]\nsmall = \"o4-mini\"\n", "models.codex", "unknown key"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(minimal+tc.body), "/work/acme-widgets/.hyperion.toml")
			var es *Errors
			if !errors.As(err, &es) {
				t.Fatalf("got %v, want *Errors", err)
			}
			found := false
			for _, p := range es.List {
				if p.Key == tc.key && strings.Contains(p.Msg, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no error for %q containing %q in:\n%v", tc.key, tc.want, err)
			}
		})
	}
}

func TestModelsSchemaAgreement(t *testing.T) {
	base := docsExample(t)
	cases := []struct {
		path  string
		val   any
		valid bool
	}{
		{"models.route", true, true},
		{"models.route", false, true},
		{"models.route", "yes", false},
		{"models.large_min_remaining", int64(0), true},
		{"models.large_min_remaining", int64(30), true},
		{"models.large_min_remaining", int64(100), true},
		{"models.large_min_remaining", int64(-1), false},
		{"models.large_min_remaining", int64(101), false},
		{"models.large_min_remaining", "30", false},
		{"models.claude.small", "claude-haiku-4-5", true},
		{"models.claude.medium", "claude-sonnet-5-5", true},
		{"models.claude.large", "claude-opus-5-5", true},
		{"models.agy.small", "gemini-4-flash", true},
		{"models.agy.medium", "gemini-4-neon-medium", true},
		{"models.agy.large", "gemini-4-neon-high", true},
		{"models.claude.small", "", false},
		{"models.claude.small", "   ", false},
		{"models.claude.medium", "claude sonnet", false},
		{"models.claude.large", "claude:opus", false},
		{"models.agy.small", "a\nb", false},
		{"models.claude.xlarge", "claude-opus-5-5", false},
		{"models.codex.small", "o4-mini", false},
		{"models.claude", "claude-sonnet-5-5", false},
	}
	for _, c := range cases {
		agree(t, c.path, edit(base, c.path, c.val, false), c.valid)
	}
}

// The schema's [models] harness tables match Harnesses, and each harness's keys match ModelClasses.
func TestModelsMatchSchemaHarnessesAndClasses(t *testing.T) {
	modelsNode := schemaNode(loadSchema(t), "models")
	props := modelsNode["properties"].(map[string]any)

	var gotHarnesses []string
	for k, v := range props {
		if v.(map[string]any)["type"] == "object" {
			gotHarnesses = append(gotHarnesses, k)
		}
	}
	wantHarnesses := append([]string(nil), Harnesses...)
	sort.Strings(gotHarnesses)
	sort.Strings(wantHarnesses)
	if !slices.Equal(gotHarnesses, wantHarnesses) {
		t.Fatalf("schema models harnesses %v, Go Harnesses %v", gotHarnesses, wantHarnesses)
	}

	wantClasses := append([]string(nil), ModelClasses...)
	sort.Strings(wantClasses)
	for _, h := range Harnesses {
		hProps := props[h].(map[string]any)["properties"].(map[string]any)
		var gotClasses []string
		for c := range hProps {
			gotClasses = append(gotClasses, c)
		}
		sort.Strings(gotClasses)
		if !slices.Equal(gotClasses, wantClasses) {
			t.Fatalf("schema models.%s classes %v, Go ModelClasses %v", h, gotClasses, wantClasses)
		}
	}
}
