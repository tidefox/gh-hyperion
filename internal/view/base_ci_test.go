package view

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBuildExposesTheBaseBranchCI(t *testing.T) {
	seen := fixtureNow.Add(-3 * time.Minute)
	for name, c := range map[string]struct {
		field string
		want  BaseCI
	}{
		"an older snapshot": {"", BaseCI{Verdict: "unknown"}},
		"passing": {
			`, "base_ci": {"branch": "main", "sha": "abc123", "verdict": "passing", "seen": "2026-12-20T11:57:00Z"}`,
			BaseCI{Branch: "main", SHA: "abc123", Verdict: "passing", Seen: seen, Age: 3 * time.Minute},
		},
		"never read":                 {`, "base_ci": {"branch": "main", "verdict": "unknown"}`, BaseCI{Branch: "main", Verdict: "unknown"}},
		"a verdict it does not know": {`, "base_ci": {"verdict": "purple"}`, BaseCI{Verdict: "unknown"}},
	} {
		root := t.TempDir()
		dir := filepath.Join(root, "acme-widgets")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		snap := `{"version": 1, "project": "acme-widgets", "taken": "2026-12-20T11:59:00Z", "items": []` + c.field + `}`
		if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte(snap), 0o600); err != nil {
			t.Fatal(err)
		}
		v := build(t, Options{Root: root, Project: "acme-widgets", Now: fixtureNow})
		if v.BaseCI != c.want {
			t.Errorf("%s: base CI = %+v, want %+v", name, v.BaseCI, c.want)
		}
	}
	if v := build(t, Options{Root: t.TempDir(), Project: "acme-widgets", Now: fixtureNow}); v.BaseCI.Verdict != "unknown" {
		t.Errorf("no snapshot: base CI = %+v", v.BaseCI)
	}
}
