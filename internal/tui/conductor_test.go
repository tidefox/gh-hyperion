package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// fakeRex records the rex commands run; open says a pane with the label is already there.
type fakeRex struct {
	calls   [][]string
	open    bool
	label   string
	listErr error
}

func (f *fakeRex) run(args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	switch strings.Join(args[:min(2, len(args))], " ") {
	case "session ls":
		return []byte(`{"sessions":[{"session_id":"s1"}]}`), f.listErr
	case "block ls":
		if f.open {
			return []byte(`{"blocks":[{"block_id":"b9","label":"` + f.label + `"}]}`), nil
		}
		return []byte(`{"blocks":[{"block_id":"b1","label":"hyp:PVTI_n1"}]}`), nil
	}
	return nil, nil
}

// ran is the first call of the rex command named, nil when there was none.
func (f *fakeRex) ran(name string) []string {
	for _, c := range f.calls {
		if c[0] == name || len(c) > 1 && c[0]+" "+c[1] == name {
			return c
		}
	}
	return nil
}

func TestTheFullHarnessOpensOnceAndPressesNothing(t *testing.T) {
	argv := []string{"claude", "--resume", "s-1"}
	f := &fakeRex{}
	runHarness(f.run, "b0", "hyp-conductor:p:s-1", "/w", argv)
	want := []string{"split", "-b", "b0", "--split", "right", "--label", "hyp-conductor:p:s-1", "--cwd", "/w", "--", "claude", "--resume", "s-1"}
	if got := f.ran("split"); !slices.Equal(got, want) {
		t.Errorf("split = %q, want %q", got, want)
	}

	f = &fakeRex{open: true, label: "hyp-conductor:p:s-1"}
	runHarness(f.run, "b0", "hyp-conductor:p:s-1", "/w", argv)
	if f.ran("split") != nil || !slices.Equal(f.ran("block focus"), []string{"block", "focus", "b9"}) ||
		f.ran("send") != nil || f.ran("send-key") != nil {
		t.Errorf("with a pane open: %v", f.calls)
	}

	f = &fakeRex{listErr: errors.New("no server")}
	note := runHarness(f.run, "b0", "hyp-conductor:p:s-1", "/w", argv)
	if f.ran("split") != nil || !strings.Contains(note, "no server") {
		t.Errorf("a failed listing must open nothing: %v %q", f.calls, note)
	}
}

// The risk: a title that submits the box, or draws over the screen.
func TestContextLineHasNoControlCharacters(t *testing.T) {
	if got := contextLine(view.Item{ID: "PVTI_x", Title: "a\r\nb\x1b[201~\x03c"}); strings.ContainsAny(got, "\r\n\x1b\x03") {
		t.Errorf("control characters in %q", got)
	}
}
