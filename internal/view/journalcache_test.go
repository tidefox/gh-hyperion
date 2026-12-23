package view

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWarmLoaderViewEqualsOneBuiltFromNothing(t *testing.T) {
	root := stateDir(t)
	o := options(t, root)
	l := NewLoader(o)
	last, _, err := l.Reload()
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	path := func(project, item string) string { return filepath.Join(root, project, item+".jsonl") }
	appendTo := func(p, line string) {
		t.Helper()
		f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		must(err)
		_, err = f.WriteString(line + "\n")
		must(err)
		must(f.Close())
	}
	// replace renames over the journal a copy with the same size and time, so that only the
	// file id tells them apart.
	replace := func(p, old, new string) {
		t.Helper()
		fi, err := os.Stat(p)
		must(err)
		b, err := os.ReadFile(p)
		must(err)
		next := strings.Replace(string(b), old, new, 1)
		if next == string(b) || len(next) != len(b) {
			t.Fatal("the edit must change the journal and keep its size")
		}
		tmp := filepath.Join(filepath.Dir(p), ".journal-test")
		must(os.WriteFile(tmp, []byte(next), 0o600))
		must(os.Chtimes(tmp, fi.ModTime(), fi.ModTime()))
		must(os.Rename(tmp, p))
	}

	other := path("other-project", "PVTI_o1")
	steps := []struct {
		name   string
		change func()
	}{
		{"appended", func() {
			appendTo(path("acme-widgets", "PVTI_v2"), `{"time":"2026-12-20T11:45:00Z","kind":"needs_you","fields":{"reason":"stuck"}}`)
		}},
		{"replaced", func() { replace(path("acme-widgets", "PVTI_v4"), `"pr":41}}`, `"pr":43}}`) }},
		// Another project's journals are not in the fingerprint: a change of this one's makes
		// the Loader build, and that build must see them.
		{"another project's", func() {
			must(os.MkdirAll(filepath.Dir(other), 0o700))
			appendTo(other, `{"time":"2026-12-20T09:00:00Z","kind":"claim","fields":{"harness":"claude"}}`)
			appendTo(path("acme-widgets", "PVTI_v3"), `{"time":"2026-12-20T11:50:00Z","kind":"resumed","fields":{"pool":"claude"}}`)
		}},
		{"removed", func() { must(os.Remove(path("acme-widgets", "PVTI_v8"))) }},
		{"damaged", func() { appendTo(path("acme-widgets", "PVTI_v1"), "not an entry") }},
		{"repaired", func() {
			b, err := os.ReadFile(path("acme-widgets", "PVTI_v1"))
			must(err)
			must(os.WriteFile(path("acme-widgets", "PVTI_v1"), []byte(strings.TrimSuffix(string(b), "not an entry\n")), 0o600))
		}},
	}
	for _, s := range steps {
		s.change()
		got, changed, err := l.Reload()
		if err != nil || !changed {
			t.Fatalf("%s: changed %v, err %v", s.name, changed, err)
		}
		if want := build(t, o); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: warm View differs from a new one\ngot  %+v\nwant %+v", s.name, got, want)
		}
		if reflect.DeepEqual(got, last) {
			t.Errorf("%s: the change does not show in the View, so it proves nothing", s.name)
		}
		last = got
	}
}
