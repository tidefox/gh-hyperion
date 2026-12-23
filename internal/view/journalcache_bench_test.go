package view

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// BenchmarkReloadAfterAQuotaChange is a rebuild over 200 closed lanes where only a pool's
// usage snapshot changed.
func BenchmarkReloadAfterAQuotaChange(b *testing.B) {
	const lanes = 200
	root := b.TempDir()
	dir := filepath.Join(root, "acme-widgets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		b.Fatal(err)
	}
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	var items []string
	for i := range lanes {
		id := fmt.Sprintf("PVTI_b%03d", i)
		at := fixtureNow.Add(-time.Duration(lanes-i) * time.Hour)
		var j strings.Builder
		entry := func(min int, kind, fields string) {
			fmt.Fprintf(&j, `{"time":%q,"kind":%q,"fields":{%s}}`+"\n",
				at.Add(time.Duration(min)*time.Minute).Format(time.RFC3339), kind, fields)
		}
		entry(0, "claim", `"lane":"1","harness":"claude","model":"claude-sonnet","branch":"feat/widget","size":"S"`)
		for n := range 10 {
			entry(1+n, "verify_passed", `"source":"pre_pr","proof":"go test ./... passed"`)
		}
		entry(20, "push", `"pr":7,"branch":"feat/widget"`)
		entry(30, "review_requested", `"pr":7`)
		entry(40, "close", `"status":"Done"`)
		write(filepath.Join(dir, id+".jsonl"), j.String())
		items = append(items, fmt.Sprintf(`{"id":%q,"title":"feat: widget %d","status":"Done"}`, id, i))
	}
	write(filepath.Join(dir, "snapshot.json"), fmt.Sprintf(`{"project":"acme-widgets","taken":%q,"items":[%s]}`,
		fixtureNow.Format(time.RFC3339), strings.Join(items, ",")))
	usagePath := filepath.Join(root, "usage-claude.json")
	write(usagePath, "{}")

	l := NewLoader(Options{Root: root, Project: "acme-widgets", Now: fixtureNow})
	if v, _, err := l.Reload(); err != nil || len(v.Problems) != 0 {
		b.Fatal(err, v.Problems)
	}
	b.ReportAllocs()
	for i := 1; b.Loop(); i++ {
		write(usagePath, "{}"+strings.Repeat(" ", 1+i%2)) // another size each time
		if _, changed, err := l.Reload(); err != nil || !changed {
			b.Fatal(changed, err)
		}
	}
}
