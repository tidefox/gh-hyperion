//go:build unix

package foreman

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// A headless lane's launch is the runner, with no --session-id: its failure wake must still
// get a new session, which the runner reads from the record.
func TestRecordFreshSessionOfAHeadlessLane(t *testing.T) {
	jr, err := journal.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rec := lane.Headless(lane.Info{
		Project: "acme-widgets", Item: "PVTI_1", Harness: "claude", Session: "old-session",
		Root: t.TempDir(), Worktree: t.TempDir(),
	}, "/usr/local/bin/hyp")
	if err := lanerec.Save(jr, rec); err != nil {
		t.Fatal(err)
	}
	if err := RecordFreshSession(jr, rec.Project, rec.Item); err != nil {
		t.Fatal(err)
	}
	got, err := lanerec.ReadState(jr, rec.Project, rec.Item)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session == "old-session" || got.Session == "" || !slices.Equal(got.Launch.Argv, rec.Launch.Argv) {
		t.Errorf("session = %q, argv = %v", got.Session, got.Launch.Argv)
	}
}

// headlessLane is a headless lane with a fake claude that records its arguments.
type headlessLane struct {
	t      *testing.T
	jr     *journal.Journal
	rec    lane.Info
	binary string
	args   string // the file the fake claude writes its arguments to, one per line
}

// newHeadlessLane makes the lane. then is shell the fake claude runs before it exits.
func newHeadlessLane(t *testing.T, then string) *headlessLane {
	t.Helper()
	tmp := t.TempDir()
	jr, err := journal.New(filepath.Join(tmp, "state"))
	if err != nil {
		t.Fatal(err)
	}
	h := &headlessLane{t: t, jr: jr, binary: filepath.Join(tmp, "claude"), args: filepath.Join(tmp, "args")}
	h.rec = lane.Headless(lane.Info{
		Project: "acme-widgets", Item: "PVTI_1", Harness: "claude", Model: "claude-sonnet-5-5",
		Session: "11111111-2222-4333-8444-555555555555", Root: tmp, Worktree: t.TempDir(),
		ConfigDir: filepath.Join(tmp, "config"), Settings: filepath.Join(tmp, "settings.json"),
	}, "/usr/local/bin/hyp")
	if err := lanerec.Save(jr, h.rec); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		h.rec.Settings: `{"permissions":{"deny":[]}}`,
		h.binary:       "#!/bin/sh\nprintf '%s\\n' \"$@\" >'" + h.args + "'\n" + then + "\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// turn runs one turn from the record as it is now, as `hyp lane headless` does, and returns
// claude's arguments and what the pane showed.
func (h *headlessLane) turn(prompt string) (args, pane string) {
	h.t.Helper()
	rec, err := lanerec.ReadState(h.jr, h.rec.Project, h.rec.Item)
	if err != nil {
		h.t.Fatal(err)
	}
	var out strings.Builder
	if _, err := lane.RunTurn(context.Background(), lane.Turn{
		Rec: rec, Prompt: prompt, Limit: 30 * time.Second, Journal: h.jr, Out: &out,
		Token: func() (string, error) { return "fake-token-for-tests", nil }, Binary: h.binary,
		Environ: []string{"PATH=" + os.Getenv("PATH")},
	}); err != nil {
		h.t.Fatal(err)
	}
	b, err := os.ReadFile(h.args)
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b), out.String()
}

// session is the lane's session ID in its record.
func (h *headlessLane) session() string {
	h.t.Helper()
	rec, err := lanerec.ReadState(h.jr, h.rec.Project, h.rec.Item)
	if err != nil {
		h.t.Fatal(err)
	}
	return rec.Session
}

// transcript writes the transcript Claude Code would have for the lane's session.
func (h *headlessLane) transcript() {
	h.t.Helper()
	slug := regexp.MustCompile(`[^A-Za-z0-9-]`).ReplaceAllString(h.rec.Worktree, "-")
	dir := filepath.Join(h.rec.ConfigDir, "projects", slug)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, h.session()+".jsonl"), nil, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *headlessLane) record(kind string, fields map[string]any) {
	h.t.Helper()
	if _, err := h.jr.Append(h.rec.Project, h.rec.Item, kind, fields); err != nil {
		h.t.Fatal(err)
	}
}

// turns is each journaled turn as "wake session".
func (h *headlessLane) turns() []string {
	h.t.Helper()
	entries, err := h.jr.Read(h.rec.Project, h.rec.Item)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.Kind == lane.KindTurn {
			out = append(out, str(e, "wake")+" "+str(e, "session"))
		}
	}
	return out
}

// markers is each turn marker of the stream file as "wake session".
func (h *headlessLane) markers() []string {
	h.t.Helper()
	p, err := h.jr.File(h.rec.Project, h.rec.Item, lane.StreamExt)
	if err != nil {
		h.t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		var m struct {
			Type, Subtype, Wake string
			Session             string `json:"session_id"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			h.t.Fatalf("stream line is not JSON: %q", line)
		}
		if m.Type == "hyperion" && m.Subtype == "turn" {
			out = append(out, m.Wake+" "+m.Session)
		}
	}
	return out
}

func TestHeadlessFailureWakeRunsANewSession(t *testing.T) {
	for kind, tc := range failureWakes() {
		t.Run(kind, func(t *testing.T) {
			h := newHeadlessLane(t, "")
			h.record(lanerec.KindClaim, nil)
			h.turn("")
			h.transcript()
			first := h.session()

			s := Plan(claudeFacts(tc.mod, func(f *Facts) { f.Pane = PaneExited }))
			last := s.Ops[len(s.Ops)-1]
			if s.Action != ActWake || s.Kind != kind || last.Op != "reopen" || !last.Fresh {
				t.Fatalf("step = %s %s, ops = %q", s.Action, s.Kind, ops(s))
			}
			// The plan's own ops, as far as they touch the record and the journal.
			if kind == KindReviewChanges {
				h.record(lanerec.KindReviewWake, nil)
			} else {
				h.record(lanerec.KindWake, map[string]any{"failure_kind": kind})
			}
			if err := RecordFreshSession(h.jr, h.rec.Project, h.rec.Item); err != nil {
				t.Fatal(err)
			}
			second := h.session()

			args, _ := h.turn(last.Prompt)
			if strings.Contains(args, "--resume") || !strings.Contains(args, "--session-id\n"+second+"\n") || second == first {
				t.Errorf("not a new session (first %s, now %s):\n%s", first, second, args)
			}
			for _, w := range append([]string{".hyperion/brief.md", "## Failure note"}, tc.want...) {
				if !strings.Contains(args, w) {
					t.Errorf("prompt lacks %q:\n%s", w, args)
				}
			}
			want := []string{"claim " + first, kind + " " + second}
			if got := h.turns(); !slices.Equal(got, want) {
				t.Errorf("journaled turns = %q, want %q", got, want)
			}
			if got := h.markers(); !slices.Equal(got, want) {
				t.Errorf("stream markers = %q, want %q", got, want)
			}
		})
	}
}

// The banner is the one a pane lane shows. No `claude -p` turn that hit a limit has been
// recorded; this is the shape of the synthetic message one without a login prints.
func TestHeadlessUsageLimitResumesTheSession(t *testing.T) {
	h := newHeadlessLane(t, `cat <<'END'
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"You've hit your limit · resets 3pm (UTC)"}]},"error":"rate_limit"}
END
exit 1`)
	h.record(lanerec.KindClaim, nil)
	_, pane := h.turn("")
	h.transcript()
	session := h.session()

	// The runner has exited and left its output in the pane: the foreman parks the lane.
	parked := claudeFacts(func(f *Facts) { f.Pane, f.Screen, f.ScreenHash = PaneExited, pane, HashScreen(pane) })
	s := Plan(parked)
	if s.Action != ActPark || s.Park == nil {
		t.Fatalf("step = %s (%s), pane:\n%s", s.Action, s.Reason, pane)
	}
	if _, err := RecordPark(h.jr, h.rec.Project, h.rec.Item, *s.Park); err != nil {
		t.Fatal(err)
	}

	entries, err := h.jr.Read(h.rec.Project, h.rec.Item)
	if err != nil {
		t.Fatal(err)
	}
	s = Plan(claudeFacts(func(f *Facts) {
		f.Pane, f.Entries, f.Now = PaneExited, entries, s.Park.ResetAt.Add(time.Minute)
	}))
	if s.Action != ActResume || s.Ops[0].Op != "reopen" || s.Ops[0].Fresh {
		t.Fatalf("step = %s %q", s.Action, ops(s))
	}
	// The plan reopens before it journals the resume, so the turn starts on a park.
	args, _ := h.turn(s.Ops[0].Prompt)
	if !strings.Contains(args, "--resume\n"+session+"\n") || strings.Contains(args, "--session-id") {
		t.Errorf("the session is not resumed:\n%s", args)
	}
	want := []string{"claim " + session, "usage_limit " + session}
	if got := h.turns(); !slices.Equal(got, want) {
		t.Errorf("journaled turns = %q, want %q", got, want)
	}
}

// A turn that nothing in the journal asked for, such as a reopen by hand, does not repeat
// the kind of the wake before it.
func TestHeadlessTurnWithNoNewWake(t *testing.T) {
	h := newHeadlessLane(t, "")
	h.record(lanerec.KindClaim, nil)
	h.record(lanerec.KindWake, map[string]any{"failure_kind": watch.KindCIFailed})
	h.turn("")
	h.turn("")
	want := []string{watch.KindCIFailed + " " + h.session(), "reopen " + h.session()}
	if got := h.turns(); !slices.Equal(got, want) {
		t.Errorf("journaled turns = %q, want %q", got, want)
	}
}
