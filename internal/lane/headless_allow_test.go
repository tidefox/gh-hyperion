package lane

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestAllowPrefixesAllowsEachAsWrittenAndWithArguments(t *testing.T) {
	base := HeadlessAllow("go vet ./... && go test ./...")
	got := AllowPrefixes(slices.Clone(base), []string{"go test", " npm run lint "})
	want := append(slices.Clone(base),
		"Bash(go test)", "Bash(go test:*)", "Bash(npm run lint)", "Bash(npm run lint:*)")
	if !slices.Equal(got, want) {
		t.Errorf("allow = %q\nwant %q", got, want)
	}
}

func TestAllowPrefixesRepeatsNoRule(t *testing.T) {
	base := HeadlessAllow("go test ./...")
	got := AllowPrefixes(slices.Clone(base), []string{"go test ./..."})
	if !slices.Equal(got, base) {
		t.Errorf("allow = %q, want %q", got, base)
	}
}

func TestAllowPrefixesWithNoneChangesNothing(t *testing.T) {
	base := HeadlessAllow("go test ./...", "scripts/scrub.sh")
	for _, none := range [][]string{nil, {}} {
		if got := AllowPrefixes(slices.Clone(base), none); !slices.Equal(got, base) {
			t.Errorf("allow = %q, want %q", got, base)
		}
	}
}

// An entry that names a denied act gets its allow rule; the deny rule stays and wins.
func TestAllowPrefixesKeepEveryDenyRule(t *testing.T) {
	settings, err := ClaudeSettings("/usr/local/bin/hyp", 60, "acme-widgets", "PVTI_1", "Read(//state/x)")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct{ Allow, Deny []string }
	}
	read := func(b []byte) {
		t.Helper()
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
	}
	// A pane lane runs with the settings as the claim wrote them: no allow list.
	read(settings)
	if s.Permissions.Allow != nil {
		t.Errorf("a lane's settings at the claim allow %q", s.Permissions.Allow)
	}
	deny := s.Permissions.Deny

	out, err := HeadlessSettings(settings, AllowPrefixes(HeadlessAllow("go test ./..."), []string{"git push", "gh pr merge"}))
	if err != nil {
		t.Fatal(err)
	}
	read(out)
	if !slices.Contains(s.Permissions.Allow, "Bash(git push:*)") || !slices.Equal(s.Permissions.Deny, deny) {
		t.Errorf("allow = %q\ndeny = %q, want %q", s.Permissions.Allow, s.Permissions.Deny, deny)
	}
}
