package journal

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// A headless lane keeps claude's output beside its journal, as <item>.stream.jsonl. It is not
// a journal: a reader of every item's journal must not open it.
func TestItemsSkipsAHeadlessLanesStream(t *testing.T) {
	j, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append("acme-widgets", "PVTI_a", "claim", nil); err != nil {
		t.Fatal(err)
	}
	stream := filepath.Join(j.Root, "acme-widgets", "PVTI_a.stream.jsonl")
	if err := os.WriteFile(stream, []byte("{\"type\":\"result\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := j.Items("acme-widgets")
	if err != nil || !reflect.DeepEqual(got, []string{"PVTI_a"}) {
		t.Fatalf("Items = %v, %v; want only PVTI_a", got, err)
	}
}
