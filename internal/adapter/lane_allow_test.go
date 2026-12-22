package adapter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func parseLaneAllow(value string) (*Adapter, error) {
	return Parse([]byte(minimal+"lane_allow = "+value+"\n"), "/work/acme-widgets/.hyperion.toml")
}

// laneAllowRefused is each shape of entry that is refused, with the words of the reason.
var laneAllowRefused = []struct{ entry, reason string }{
	{"", "empty"},
	{"   ", "empty"},
	{"go", "single word"},
	{" make ", "single word"},
	{"go test\nrm -rf x", "one line"},
	{"go test\rrm", "one line"},
	{"go test && rm x", "shell operator"},
	{"go test || rm x", "shell operator"},
	{"go test; rm x", "shell operator"},
	{"go test | sh", "shell operator"},
	{"go test & rm x", "shell operator"},
	{"go test > out", "redirect"},
	{"go test < in", "redirect"},
	{"go test $(cat x)", "substitution"},
	{"go test `cat x`", "substitution"},
	{"go test $PKG", "substitution"},
	{"go test ./*", "wildcard"},
	{"go test ?", "wildcard"},
	{"go test [ab]", "wildcard"},
	{"go test:*", "wildcard"},
	{"go test (x)", "parenthesis"},
	{"go test x)", "parenthesis"},
	{`go test \`, "backslash"},
	{"make -C {root}", "{root}"},
}

func TestLaneAllow(t *testing.T) {
	a, err := Parse([]byte(minimal), "/work/acme-widgets/.hyperion.toml")
	if err != nil {
		t.Fatal(err)
	}
	// adapter check --json encodes this struct: an empty list, not null.
	out, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Commands.LaneAllow) != 0 || !strings.Contains(string(out), `"lane_allow":[]`) {
		t.Errorf("default lane_allow = %q, JSON %s", a.Commands.LaneAllow, out)
	}

	a, err = parseLaneAllow(`["go test", "go vet ./internal/lane", "npm run test:unit -- --bail", "go test -run 'TestA' ./..."]`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"go test", "go vet ./internal/lane", "npm run test:unit -- --bail", "go test -run 'TestA' ./..."}
	if !slices.Equal(a.Commands.LaneAllow, want) {
		t.Errorf("lane_allow = %q", a.Commands.LaneAllow)
	}
}

func TestLaneAllowRefusesAnEntryWithTheReason(t *testing.T) {
	for _, c := range laneAllowRefused {
		// A TOML basic string takes Go's quoting for these.
		_, err := parseLaneAllow(`["go vet", ` + strconv.Quote(c.entry) + `]`)
		if err == nil || !strings.Contains(err.Error(), "commands.lane_allow[1]: ") || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%q: err = %v, want commands.lane_allow[1] and %q", c.entry, err, c.reason)
		}
	}
	for _, v := range []string{`["go test", "go test"]`, `["go test", " go test "]`} {
		_, err := parseLaneAllow(v)
		if err == nil || !strings.Contains(err.Error(), "commands.lane_allow[1]: ") || !strings.Contains(err.Error(), "repeated") {
			t.Errorf("%s: err = %v", v, err)
		}
	}
	for _, v := range []string{`"go test"`, `[1]`, `true`} {
		if _, err := parseLaneAllow(v); err == nil || !strings.Contains(err.Error(), "lane_allow") {
			t.Errorf("lane_allow = %s: err = %v, want an error naming the key", v, err)
		}
	}
}

// The schema states what it can of the same rules.
func TestLaneAllowSchema(t *testing.T) {
	node := schemaNode(loadSchema(t), "commands.lane_allow")
	if node["uniqueItems"] != true {
		t.Error("the schema does not refuse a repeated entry")
	}
	pattern := regexp.MustCompile(node["items"].(map[string]any)["pattern"].(string))
	for _, ok := range []string{"go test", "go vet ./internal/lane", "npm run test:unit -- --bail"} {
		if !pattern.MatchString(ok) {
			t.Errorf("the schema refuses %q", ok)
		}
	}
	for _, c := range laneAllowRefused {
		// {root} is left to internal/adapter: the pattern cannot exclude a word.
		if c.reason != "{root}" && pattern.MatchString(c.entry) {
			t.Errorf("the schema accepts %s", fmt.Sprintf("%q", c.entry))
		}
	}
}

// The list is policy: a host overlay cannot set it.
func TestLaneAllowIsNotAHostKey(t *testing.T) {
	root := filepath.Join(t.TempDir(), "acme-widgets")
	overlays := t.TempDir()
	for path, text := range map[string]string{
		filepath.Join(root, FileName):                minimal,
		filepath.Join(overlays, "acme-widgets.toml"): "[commands]\nlane_allow = [\"go test\"]\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err := LoadFrom(root, overlays)
	if err == nil || !strings.Contains(err.Error(), "commands.lane_allow: is a policy key") {
		t.Errorf("err = %v", err)
	}
}
