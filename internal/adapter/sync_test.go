package adapter

// These tests keep four things in step: the Go types and their checks, schema/adapter.json,
// the example in docs/adapter.md and the example in docs/plan.md. Change one and a test
// here names which of the others to change with it.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// tomlBlocks are the bodies of the ```toml fences in a markdown file.
func tomlBlocks(t *testing.T, path string) []string {
	t.Helper()
	var out []string
	for _, m := range regexp.MustCompile("(?s)```toml\n(.*?)```").FindAllStringSubmatch(readFile(t, path), -1) {
		out = append(out, m[1])
	}
	if len(out) == 0 {
		t.Fatalf("%s has no toml block", path)
	}
	return out
}

func loadSchema(t *testing.T) map[string]any {
	t.Helper()
	var s map[string]any
	if err := json.Unmarshal([]byte(readFile(t, "../../schema/adapter.json")), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDocsExamplesParse(t *testing.T) {
	for _, path := range []string{"../../docs/adapter.md", "../../docs/plan.md"} {
		for i, block := range tomlBlocks(t, path) {
			if _, err := Parse([]byte(block), "/work/acme-widgets/.hyperion.toml"); err != nil {
				t.Errorf("%s: toml block %d does not parse:\n%v", path, i+1, err)
			}
		}
	}
}

// The docs example must also satisfy the schema, and set every key the schema knows.
func TestDocsExampleCoversSchema(t *testing.T) {
	ex := docsExample(t)
	if errs := validate(loadSchema(t), ex, ""); len(errs) > 0 {
		t.Fatalf("docs example breaks the schema: %v", errs)
	}
	for _, p := range schemaPaths(loadSchema(t)) {
		if _, ok := lookup(ex, p); !ok {
			t.Errorf("docs/adapter.md example does not show %s", p)
		}
	}
}

func docsExample(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if _, err := toml.Decode(tomlBlocks(t, "../../docs/adapter.md")[0], &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// goPaths are the dotted toml paths of the Adapter's fields, with their kinds.
func goPaths(t reflect.Type, prefix string, out map[string]reflect.Kind) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name := f.Tag.Get("toml")
		if name == "" {
			panic("field " + f.Name + " has no toml tag")
		}
		if name == "-" { // not in the file: filled in from the host overlay by Load
			continue
		}
		if j := f.Tag.Get("json"); j != name {
			panic(fmt.Sprintf("field %s: json tag %q differs from toml tag %q", f.Name, j, name))
		}
		path := prefix + name
		out[path] = f.Type.Kind()
		if f.Type.Kind() == reflect.Struct {
			goPaths(f.Type, path+".", out)
		}
	}
}

// schemaPaths are the dotted paths of the schema's leaf properties.
func schemaPaths(s map[string]any) []string {
	var out []string
	var walk func(n map[string]any, prefix string)
	walk = func(n map[string]any, prefix string) {
		props, _ := n["properties"].(map[string]any)
		for k, v := range props {
			child := v.(map[string]any)
			if child["type"] == "object" {
				walk(child, prefix+k+".")
			} else {
				out = append(out, prefix+k)
			}
		}
	}
	walk(s, "")
	sort.Strings(out)
	return out
}

func schemaNode(s map[string]any, path string) map[string]any {
	n := s
	for _, k := range strings.Split(path, ".") {
		n = n["properties"].(map[string]any)[k].(map[string]any)
	}
	return n
}

func lookup(m map[string]any, path string) (any, bool) {
	var cur any = m
	for _, k := range strings.Split(path, ".") {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = mm[k]; !ok {
			return nil, false
		}
	}
	return cur, true
}

func TestSchemaMatchesStruct(t *testing.T) {
	s := loadSchema(t)
	kinds := map[string]reflect.Kind{}
	goPaths(reflect.TypeOf(Adapter{}), "", kinds)

	want := map[string]string{"string": "string", "integer": "int", "boolean": "bool", "array": "slice", "object": "struct"}
	var all []string
	var walk func(n map[string]any, prefix string)
	walk = func(n map[string]any, prefix string) {
		for k, v := range n["properties"].(map[string]any) {
			child := v.(map[string]any)
			path := prefix + k
			all = append(all, path)
			gk, ok := kinds[path]
			if !ok {
				t.Errorf("schema property %s has no field in the Adapter struct", path)
			} else if got := gk.String(); got != want[child["type"].(string)] {
				t.Errorf("%s: schema type %v, Go kind %v", path, child["type"], gk)
			}
			if child["type"] == "object" {
				if child["additionalProperties"] != false {
					t.Errorf("%s: additionalProperties must be false", path)
				}
				walk(child, path+".")
			}
		}
	}
	if s["additionalProperties"] != false {
		t.Error("the schema's additionalProperties must be false")
	}
	walk(s, "")
	for path := range kinds {
		if !slices.Contains(all, path) {
			t.Errorf("Adapter field %s is not in the schema", path)
		}
	}
}

func TestSchemaDefaultsMatchDefaults(t *testing.T) {
	s := loadSchema(t)
	d := reflect.ValueOf(Defaults())
	for _, path := range schemaPaths(s) {
		v := d
		for _, k := range strings.Split(path, ".") {
			v = v.FieldByNameFunc(func(name string) bool {
				f, _ := v.Type().FieldByName(name)
				return f.Tag.Get("toml") == k
			})
		}
		def, has := schemaNode(s, path)["default"]
		if !has {
			// Required, optional with no default, or derived from the directory.
			if !v.IsZero() {
				t.Errorf("%s: Go default is %v but the schema has no default", path, v.Interface())
			}
			continue
		}
		got, _ := json.Marshal(v.Interface())
		want, _ := json.Marshal(def)
		if !bytes.Equal(got, want) {
			t.Errorf("%s: Go default %s, schema default %s", path, got, want)
		}
	}
}

// ---- A validator for the subset of JSON Schema the schema uses. ----

// annotations never constrain.
var annotations = []string{"$schema", "title", "description", "default"}

func validate(schema map[string]any, v any, path string) []string {
	var errs []string
	bad := func(format string, args ...any) { errs = append(errs, path+": "+fmt.Sprintf(format, args...)) }
	for k, c := range schema {
		if slices.Contains(annotations, k) {
			continue
		}
		switch k {
		case "type":
			if !hasType(v, c.(string)) {
				bad("not of type %v", c)
				return errs
			}
		case "properties", "additionalProperties", "required":
			obj, ok := v.(map[string]any)
			if !ok {
				continue
			}
			props, _ := schema["properties"].(map[string]any)
			switch k {
			case "properties":
				for name, sub := range props {
					if val, ok := obj[name]; ok {
						errs = append(errs, validate(sub.(map[string]any), val, join(path, name))...)
					}
				}
			case "additionalProperties":
				if c == false {
					for name := range obj {
						if _, ok := props[name]; !ok {
							bad("unknown key %s", name)
						}
					}
				}
			case "required":
				for _, name := range c.([]any) {
					if _, ok := obj[name.(string)]; !ok {
						bad("missing %s", name)
					}
				}
			}
		case "enum":
			if !slices.ContainsFunc(c.([]any), func(e any) bool { return e == v }) {
				bad("%v is not one of %v", v, c)
			}
		case "minimum", "maximum":
			n, ok := v.(int64)
			if !ok {
				continue
			}
			if k == "minimum" && float64(n) < c.(float64) || k == "maximum" && float64(n) > c.(float64) {
				bad("%d breaks %s %v", n, k, c)
			}
		case "minLength", "maxLength":
			if s, ok := v.(string); ok {
				n := float64(len([]rune(s)))
				if k == "minLength" && n < c.(float64) || k == "maxLength" && n > c.(float64) {
					bad("length %v breaks %s %v", n, k, c)
				}
			}
		case "pattern":
			if s, ok := v.(string); ok && !regexp.MustCompile(c.(string)).MatchString(s) {
				bad("%q does not match %s", s, c)
			}
		case "minItems", "uniqueItems", "items":
			arr, ok := v.([]any)
			if !ok {
				continue
			}
			switch k {
			case "minItems":
				if float64(len(arr)) < c.(float64) {
					bad("fewer than %v items", c)
				}
			case "uniqueItems":
				for i := range arr {
					for j := 0; j < i; j++ {
						if c == true && arr[i] == arr[j] {
							bad("item %d repeats item %d", i, j)
						}
					}
				}
			case "items":
				for i, e := range arr {
					errs = append(errs, validate(c.(map[string]any), e, fmt.Sprintf("%s[%d]", path, i))...)
				}
			}
		default:
			panic("the test validator does not know the schema keyword " + k + "; teach it, or drop the keyword")
		}
	}
	return errs
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func hasType(v any, t string) bool {
	switch t {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "integer":
		_, ok := v.(int64)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	}
	panic("unknown type " + t)
}

// ---- Agreement: the schema and the Go check accept and reject the same files. ----

func clone(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if mm, ok := v.(map[string]any); ok {
			v = clone(mm)
		}
		out[k] = v
	}
	return out
}

// edit sets path to val, or deletes it when del.
func edit(m map[string]any, path string, val any, del bool) map[string]any {
	m = clone(m)
	keys := strings.Split(path, ".")
	cur := m
	for _, k := range keys[:len(keys)-1] {
		next, ok := cur[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[k] = next
		}
		cur = next
	}
	if del {
		delete(cur, keys[len(keys)-1])
	} else {
		cur[keys[len(keys)-1]] = val
	}
	return m
}

// agree fails unless the schema and Parse both accept doc, or both reject it.
func agree(t *testing.T, name string, doc map[string]any, valid bool) {
	t.Helper()
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(doc); err != nil {
		t.Fatal(err)
	}
	_, goErr := Parse(buf.Bytes(), "/work/acme-widgets/.hyperion.toml")
	schemaErrs := validate(loadSchema(t), doc, "")
	if (goErr == nil) != valid || (len(schemaErrs) == 0) != valid {
		t.Errorf("%s: want valid=%v; Go check: %v; schema: %v\n%s", name, valid, goErr, schemaErrs, buf.String())
	}
}

func strs(s ...string) []any {
	out := make([]any, len(s))
	for i, e := range s {
		out[i] = e
	}
	return out
}

func TestSchemaAndCheckAgree(t *testing.T) {
	base := docsExample(t)
	agree(t, "docs example", base, true)

	cases := []struct {
		path  string
		val   any
		valid bool
	}{
		{"project.name", "widgets", true}, {"project.name", "a b", false}, {"project.name", "-a", false},
		{"project.name", strings.Repeat("a", 100), true}, {"project.name", strings.Repeat("a", 101), false},
		{"project.board", "acme-org/12", true}, {"project.board", "acme", false}, {"project.board", "acme/0", false},
		{"project.board", "acme/x", false}, {"project.board", "/3", false}, {"project.board", "", false},
		{"project.base", "origin/trunk", true}, {"project.base", "origin trunk", false}, {"project.base", "", false},
		{"project.worktree", "../wt/{type}-{slug}", true}, {"project.worktree", "../{slug}/{slug}", true},
		{"project.worktree", "../wt", false}, {"project.worktree", "../{type}", false},
		{"project.worktree", "../{slug}-{branch}", false}, {"project.worktree", "../{slug", false},
		{"commands.verify", "make verify", true}, {"commands.verify", "", false}, {"commands.verify", "  ", false},
		{"commands.verify", "a\nb", false}, {"commands.pre_pr", "a\nb", false}, {"commands.pre_pr", "", false},
		{"commands.scan", "make scan", true}, {"commands.scan", "", false}, {"commands.scan", "a\nb", false}, {"commands.scan", " ", false},
		{"commands.deliver", "/deliver", true}, {"commands.cleanup", " ", false},
		{"gates.human", strs(), true}, {"gates.human", strs("a:b"), true}, {"gates.human", strs(""), false},
		{"gates.human", strs("a,b"), false}, {"gates.human", strs("a", "a"), false}, {"gates.human", strs(" "), false},
		{"harness.order", strs("agy", "claude"), true}, {"harness.order", strs(), false},
		{"harness.order", strs("claude", "claude"), false}, {"harness.order", strs("codex"), false},
		{"lab.lane_runner", "headless", true}, {"lab.lane_runner", "pane", false}, {"lab.lane_runner", "tmux", false},
		{"merge.auto", "squash", true}, {"merge.auto", "merge", true}, {"merge.auto", "rebase", true}, {"merge.auto", "", true},
		{"merge.auto", "ff", false}, {"merge.auto", "Squash", false}, {"merge.auto", true, false}, {"merge.unknown", "squash", false},
		{"rebase.auto", true, true}, {"rebase.auto", false, true}, {"rebase.auto", "yes", false}, {"rebase.unknown", true, false},
		{"review.reviewers", strs(), true}, {"review.reviewers", strs("dana", "lee-2"), true}, {"review.reviewers", strs("-dana"), false}, {"review.reviewers", strs("dana-"), false}, {"review.reviewers", strs("da--na"), false},
		{"review.reviewers", strs("dana[bot]"), false}, {"review.reviewers", strs(""), false}, {"review.reviewers", strs(strings.Repeat("a", 40)), false},
		{"review.reviewers", strs(strings.Repeat("a", 39)), true}, {"review.reviewers", "dana", false},
		{"review.teams", strs("maintainers", "core_team.2"), true}, {"review.teams", strs("a/b"), false}, {"review.teams", strs("x", "x"), false},
		{"review.teams", strs(" "), false}, {"review.unknown", strs("x"), false},
		{"claim.trusted_authors", strs(), true}, {"claim.trusted_authors", strs("dana", "lee-2", "triage-bot[bot]"), true},
		{"claim.trusted_authors", strs("acme", "acme[bot]"), true},
		{"claim.trusted_authors", strs("-dana"), false}, {"claim.trusted_authors", strs("dana-"), false}, {"claim.trusted_authors", strs("da--na"), false},
		{"claim.trusted_authors", strs("dana[bot][bot]"), false}, {"claim.trusted_authors", strs("[bot]"), false}, {"claim.trusted_authors", strs(""), false},
		{"claim.trusted_authors", strs(strings.Repeat("a", 40)), false}, {"claim.trusted_authors", strs(strings.Repeat("a", 39) + "[bot]"), true},
		{"claim.trusted_authors", strs("dana", "dana"), false}, {"claim.trusted_authors", "dana", false}, {"claim.unknown", strs("x"), false},
		{"attribution.enabled", false, true}, {"attribution.enabled", "yes", false},
		{"attribution.trailer", "Assisted-by", true}, {"attribution.trailer", "Assisted by", false},
		{"attribution.trailer", "", false}, {"attribution.trailer", "1x", false},
		{"attribution.bots", strs(), true}, {"attribution.bots", strs("a@example.com"), true},
		{"attribution.bots", strs("nobody"), false}, {"attribution.bots", strs("a@b"), false},
		{"attribution.bots", strs("a@example.com", "a@example.com"), false},
		{"attribution.human_coauthor", "", true}, {"attribution.human_coauthor", "Dana <d@example.com>", true},
		{"attribution.human_coauthor", "d@example.com", false}, {"attribution.human_coauthor", "<d@example.com>", false},
		{"project.unknown", int64(1), false}, {"deadlines.unknown", int64(1), false}, {"unknown.x", int64(1), false},
		{"project", "text", false}, {"gates.human", "a", false}, {"project.max_lanes", "2", false},
		{"deadlines.ci_minutes", int64(60), true},
	}
	for _, c := range cases {
		agree(t, fmt.Sprintf("%s = %#v", c.path, c.val), edit(base, c.path, c.val, false), c.valid)
	}
}

func TestSchemaRequiredAndLimits(t *testing.T) {
	s := loadSchema(t)
	base := docsExample(t)

	// Every required key: leaving it out is an error in both.
	var walk func(n map[string]any, prefix string)
	walk = func(n map[string]any, prefix string) {
		req, _ := n["required"].([]any)
		for _, r := range req {
			agree(t, "without "+prefix+r.(string), edit(base, prefix+r.(string), nil, true), false)
		}
		for k, v := range n["properties"].(map[string]any) {
			if c := v.(map[string]any); c["type"] == "object" {
				walk(c, prefix+k+".")
			}
		}
	}
	walk(s, "")

	// Every optional key and table may be left out.
	for _, path := range schemaPaths(s) {
		parent, key := s, path
		if i := strings.LastIndex(path, "."); i >= 0 {
			parent, key = schemaNode(s, path[:i]), path[i+1:]
		}
		req, _ := parent["required"].([]any)
		if !slices.Contains(req, any(key)) {
			agree(t, "without "+path, edit(base, path, nil, true), true)
		}
	}

	// Integer limits and enums, taken from the schema itself. The deadlines base keeps
	// ci_start_minutes <= ci_minutes, which only the Go check can state.
	limits := edit(edit(base, "deadlines.ci_start_minutes", int64(1), false), "deadlines.ci_minutes", int64(1440), false)
	for _, path := range schemaPaths(s) {
		node := schemaNode(s, path)
		if node["type"] == "integer" {
			lo, hi := int64(node["minimum"].(float64)), int64(node["maximum"].(float64))
			agree(t, fmt.Sprintf("%s = %d", path, lo), edit(limits, path, lo, false), true)
			agree(t, fmt.Sprintf("%s = %d", path, hi), edit(limits, path, hi, false), true)
			agree(t, fmt.Sprintf("%s = %d", path, lo-1), edit(limits, path, lo-1, false), false)
			agree(t, fmt.Sprintf("%s = %d", path, hi+1), edit(limits, path, hi+1, false), false)
		}
		if items, ok := node["items"].(map[string]any); ok && items["enum"] != nil {
			for _, e := range items["enum"].([]any) {
				agree(t, path+" = "+e.(string), edit(base, path, strs(e.(string)), false), true)
			}
		}
	}
}

// The Go list of harnesses and the schema's enum are one list.
func TestHarnessesMatchSchema(t *testing.T) {
	node := schemaNode(loadSchema(t), "harness.order")["items"].(map[string]any)["enum"].([]any)
	var got []string
	for _, e := range node {
		got = append(got, e.(string))
	}
	if !slices.Equal(got, Harnesses) {
		t.Fatalf("schema enum %v, Go Harnesses %v", got, Harnesses)
	}
}

// The Go list of merge methods and the schema's enum are one list; the schema also allows
// the empty string, which means off.
func TestMergeMethodsMatchSchema(t *testing.T) {
	node := schemaNode(loadSchema(t), "merge.auto")["enum"].([]any)
	var got []string
	for _, e := range node {
		got = append(got, e.(string))
	}
	if !slices.Equal(got, append([]string{""}, MergeMethods...)) {
		t.Fatalf("schema enum %q, Go MergeMethods %q", got, MergeMethods)
	}
}
