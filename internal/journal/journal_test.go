package journal

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock ticks one second per call from a fixed start.
func fakeClock() func() time.Time {
	t := time.Date(2026, 12, 12, 9, 0, 0, 0, time.FixedZone("x", 3600))
	return func() time.Time { t = t.Add(time.Second); return t }
}

func newJournal(t *testing.T) *Journal {
	t.Helper()
	j, err := New(filepath.Join(t.TempDir(), "hyperion"))
	if err != nil {
		t.Fatal(err)
	}
	j.Now = fakeClock()
	return j
}

func TestAppendRead(t *testing.T) {
	j := newJournal(t)
	e1, err := j.Append("acme-widgets", "42", "claim", map[string]any{"lane": "a", "n": 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append("acme-widgets", "42", "wake", nil); err != nil {
		t.Fatal(err)
	}
	got, err := j.Read("acme-widgets", "42")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Kind != "claim" || got[1].Kind != "wake" {
		t.Fatalf("got %+v", got)
	}
	if !reflect.DeepEqual(got[0], e1) {
		t.Errorf("Append returned %+v, Read gave %+v", e1, got[0])
	}
	if got[0].Fields["lane"] != "a" || got[0].Fields["n"] != float64(1) {
		t.Errorf("fields %v", got[0].Fields)
	}
	// Times are the injected clock's, in UTC, and in order.
	want := time.Date(2026, 12, 12, 8, 0, 1, 0, time.UTC)
	if !got[0].Time.Equal(want) || got[0].Time.Location() != time.UTC || !got[1].Time.After(got[0].Time) {
		t.Errorf("times %v, %v; want first %v", got[0].Time, got[1].Time, want)
	}
}

func TestFileLayoutAndModes(t *testing.T) {
	j := newJournal(t)
	j.Append("acme-widgets", "7", "claim", nil)
	p := filepath.Join(j.Root, "acme-widgets", "7.jsonl")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"time":"2026-12-12T08:00:01Z","kind":"claim"}` + "\n"; string(b) != want {
		t.Errorf("file is %q, want %q", b, want)
	}
	for path, mode := range map[string]os.FileMode{p: 0o600, filepath.Dir(p): 0o700} {
		if st, _ := os.Stat(path); st.Mode().Perm() != mode {
			t.Errorf("%s mode %v, want %v", path, st.Mode().Perm(), mode)
		}
	}
}

func TestAppendOnly(t *testing.T) {
	j := newJournal(t)
	j.Append("p", "1", "a", nil)
	p := filepath.Join(j.Root, "p", "1.jsonl")
	before, _ := os.ReadFile(p)
	j.Append("p", "1", "b", map[string]any{"x": "line1\nline2"})
	after, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(after), string(before)) {
		t.Fatalf("an append changed earlier bytes:\n%s\n--\n%s", before, after)
	}
	if strings.Count(string(after), "\n") != 2 {
		t.Fatalf("a newline in a field split an entry:\n%s", after)
	}
	got, err := j.Read("p", "1")
	if err != nil || got[1].Fields["x"] != "line1\nline2" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestReadMissing(t *testing.T) {
	j := newJournal(t)
	got, err := j.Read("p", "9")
	if err != nil || got != nil {
		t.Fatalf("got %v, %v; want no entries and no error", got, err)
	}
}

func TestReadDamaged(t *testing.T) {
	for name, content := range map[string]string{
		"not json":     `{"time":"2026-12-12T08:00:01Z","kind":"a"}` + "\nnope\n",
		"torn":         `{"time":"2026-12-12T08:00:01Z","kind":"a"}` + "\n" + `{"time":"2026-12-12T08:00`,
		"no kind":      `{"time":"2026-12-12T08:00:01Z"}` + "\n",
		"no time":      `{"kind":"a"}` + "\n",
		"extra member": `{"time":"2026-12-12T08:00:01Z","kind":"a","oops":1}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			j := newJournal(t)
			p := filepath.Join(j.Root, "p", "1.jsonl")
			os.MkdirAll(filepath.Dir(p), 0o700)
			os.WriteFile(p, []byte(content), 0o600)
			_, err := j.Read("p", "1")
			if err == nil || !strings.Contains(err.Error(), "1.jsonl:") {
				t.Fatalf("got %v, want an error naming file and line", err)
			}
		})
	}
}

func TestAppendRefusesTornTail(t *testing.T) {
	j := newJournal(t)
	p := filepath.Join(j.Root, "p", "1.jsonl")
	os.MkdirAll(filepath.Dir(p), 0o700)
	torn := `{"time":"2026-12-12T08:00:01Z","kind":"a"}` + "\n" + `{"time":"2026`
	os.WriteFile(p, []byte(torn), 0o600)
	if _, err := j.Append("p", "1", "b", nil); err == nil {
		t.Fatal("append went on after a torn line")
	}
	if b, _ := os.ReadFile(p); string(b) != torn {
		t.Fatalf("file changed to %q", b)
	}
}

func TestNamesAreChecked(t *testing.T) {
	j := newJournal(t)
	for _, bad := range []string{"", ".", "..", "../x", "a/b", ".hidden", "a b", "x\x00", "-rf"} {
		if _, err := j.Append(bad, "1", "k", nil); err == nil {
			t.Errorf("project %q accepted", bad)
		}
		if _, err := j.Append("p", bad, "k", nil); err == nil {
			t.Errorf("item %q accepted", bad)
		}
		if _, err := j.Read("p", bad); err == nil {
			t.Errorf("Read item %q accepted", bad)
		}
	}
	for _, bad := range []string{"", "Wake", "a b", "1x", "a/b", strings.Repeat("a", 65)} {
		if _, err := j.Append("p", "1", bad, nil); err == nil {
			t.Errorf("kind %q accepted", bad)
		}
	}
	if _, err := j.Append("p", "1", "k", map[string]any{"f": func() {}}); err == nil {
		t.Error("fields that are not JSON accepted")
	}
	if entries, _ := os.ReadDir(j.Root); len(entries) != 0 {
		t.Errorf("a refused append left %v behind", entries)
	}
}

func TestConcurrentAppends(t *testing.T) {
	j := newJournal(t)
	j.Now = time.Now
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := j.Append("p", "1", "tick", map[string]any{"pad": strings.Repeat("x", 500)}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, err := j.Read("p", "1")
	if err != nil || len(got) != 40 {
		t.Fatalf("got %d entries, %v; want 40", len(got), err)
	}
}

func TestItems(t *testing.T) {
	j := newJournal(t)
	if got, err := j.Items("p"); err != nil || got != nil {
		t.Fatalf("empty project: %v, %v", got, err)
	}
	j.Append("p", "10", "a", nil)
	j.Append("p", "2", "a", nil)
	j.Append("q", "3", "a", nil)
	got, err := j.Items("p")
	if err != nil || !reflect.DeepEqual(got, []string{"10", "2"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestDefaultRoot(t *testing.T) {
	// With no home, so that the host's own does not answer.
	t.Setenv("HYPERION_HOME", filepath.Join(t.TempDir(), "none"))
	t.Setenv("XDG_STATE_HOME", "/state")
	if got, err := DefaultRoot(); err != nil || got != "/state/hyperion" {
		t.Errorf("got %q, %v", got, err)
	}
	t.Setenv("XDG_STATE_HOME", "relative")
	t.Setenv("HOME", "/home/dana")
	// A relative path is ignored, as the XDG specification says.
	if got, err := DefaultRoot(); err != nil || got != "/home/dana/.local/state/hyperion" {
		t.Errorf("relative XDG_STATE_HOME: got %q, %v", got, err)
	}
	t.Setenv("XDG_STATE_HOME", "")
	if got, err := DefaultRoot(); err != nil || got != "/home/dana/.local/state/hyperion" {
		t.Errorf("got %q, %v", got, err)
	}
	j, err := New("")
	if err != nil || j.Root != "/home/dana/.local/state/hyperion" || j.Now == nil {
		t.Errorf("New(\"\") = %+v, %v", j, err)
	}
}
