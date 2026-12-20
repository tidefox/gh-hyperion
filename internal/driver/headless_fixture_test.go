package driver

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The fixtures are recorded by scripts/record-headless.sh: one short `claude -p` turn with the
// lane's settings, in a scratch worktree whose verify fails on purpose. They hold what a
// headless runner must parse, and what the Stop hook does under -p (docs/lane-contract.md,
// "Headless turns"). Re-record them when Claude Code's stream changes; this test then says
// which of the findings moved.

// event is the part of a stream-json line the tests read; the rest stays raw.
type event struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	HookEvent string          `json:"hook_event"`
	Output    string          `json:"output"`
	ExitCode  *int            `json:"exit_code"`
	IsError   bool            `json:"is_error"`
	Cost      float64         `json:"total_cost_usd"`
	Result    string          `json:"result"`
	Session   string          `json:"session_id"`
	Denials   []denial        `json:"permission_denials"`
	Usage     *usage          `json:"usage"`
	Message   json.RawMessage `json:"message"`
	raw       string
}

type denial struct {
	Tool  string          `json:"tool_name"`
	Input json.RawMessage `json:"tool_input"`
}

type usage struct {
	Input, CacheCreate, CacheRead, Output int
}

func (u *usage) UnmarshalJSON(b []byte) error {
	var v struct {
		Input       int `json:"input_tokens"`
		CacheCreate int `json:"cache_creation_input_tokens"`
		CacheRead   int `json:"cache_read_input_tokens"`
		Output      int `json:"output_tokens"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*u = usage{v.Input, v.CacheCreate, v.CacheRead, v.Output}
	return nil
}

func readStream(t *testing.T, name string) []event {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("no recorded stream %s (scripts/record-headless.sh makes it): %v", name, err)
	}
	defer f.Close()
	var evs []event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		var e event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("%s line %d is not JSON: %v", name, len(evs)+1, err)
		}
		e.raw = sc.Text()
		evs = append(evs, e)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return evs
}

// stops returns the indexes of the Stop hook's responses.
func stops(evs []event) []int {
	var at []int
	for i, e := range evs {
		if e.Type == "system" && e.Subtype == "hook_response" && e.HookEvent == "Stop" {
			at = append(at, i)
		}
	}
	return at
}

// block is the Stop hook's answer that keeps the turn going.
func block(t *testing.T, e event) string {
	t.Helper()
	var a struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(e.Output), &a); err != nil || a.Decision != "block" {
		t.Fatalf("the Stop hook did not block: output %q", e.Output)
	}
	return a.Reason
}

func lastResult(t *testing.T, evs []event) (int, event) {
	t.Helper()
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == "result" {
			return i, evs[i]
		}
	}
	t.Fatal("the stream has no result event")
	return 0, event{}
}

func TestHeadlessRetryStopHookGates(t *testing.T) {
	evs := readStream(t, "claude-headless-retry.jsonl")
	at := stops(evs)
	if len(at) != 2 {
		t.Fatalf("want two Stop hook responses (blocked, then let through), got %d", len(at))
	}
	for _, i := range at {
		if evs[i].ExitCode == nil || *evs[i].ExitCode != 0 {
			t.Errorf("the Stop hook answers with its exit code 0 and JSON, got %+v", evs[i].ExitCode)
		}
	}

	// The first failed verify blocks the stop, and the reason is the lane's text.
	reason := block(t, evs[at[0]])
	if !strings.HasPrefix(reason, "verify failed (try 1 of 2)") {
		t.Errorf("the first block should be try 1 of 2, got %q", reason)
	}
	// The harness hands that reason to the model as a user turn, and the turn goes on.
	fed := false
	for _, e := range evs[at[0]+1 : at[1]] {
		if e.Type == "user" && strings.Contains(string(e.Message), "Stop hook feedback") && strings.Contains(string(e.Message), "verify failed (try 1 of 2)") {
			fed = true
		}
	}
	if !fed {
		t.Error("the blocked stop's reason never reached the model as a user message")
	}
	work := false
	for _, e := range evs[at[0]+1 : at[1]] {
		if e.Type == "assistant" {
			work = true
		}
	}
	if !work {
		t.Error("the model did not take another turn after the block")
	}

	// The second Stop passes: no block, no notice, and the stream ends there.
	if o := strings.TrimSpace(evs[at[1]].Output); o != "" {
		t.Errorf("a passing verify says nothing, got %q", o)
	}
	ri, res := lastResult(t, evs)
	if ri < at[1] {
		t.Error("the result event came before the last Stop hook")
	}
	if res.Subtype != "success" || res.IsError {
		t.Errorf("a passed lane ends as success, got %q is_error=%v", res.Subtype, res.IsError)
	}
}

func TestHeadlessFailStopHookEndsFailedButResultSaysSuccess(t *testing.T) {
	evs := readStream(t, "claude-headless-fail.jsonl")
	at := stops(evs)
	if len(at) != 2 {
		t.Fatalf("want two Stop hook responses, got %d", len(at))
	}
	if r := block(t, evs[at[0]]); !strings.Contains(r, "verify failed (try 1 of 2)") {
		t.Errorf("the first failure should block as try 1 of 2, got %q", r)
	}

	// The second failure is not a block: the hook lets the turn end and says so in a
	// systemMessage. This is the only trace in the stream that the lane failed.
	var a struct {
		Decision      string `json:"decision"`
		SystemMessage string `json:"systemMessage"`
	}
	if err := json.Unmarshal([]byte(evs[at[1]].Output), &a); err != nil {
		t.Fatalf("the second Stop output is not JSON: %v", err)
	}
	if a.Decision == "block" || !strings.Contains(a.SystemMessage, "verify failed 2 times") || !strings.Contains(a.SystemMessage, "this lane ends as failed") {
		t.Errorf("the second failure should end the turn with a notice, got %+v", a)
	}

	// The result event cannot tell a failed lane from a done one. A headless runner must read
	// the journal's `failure` entry (written by the hook), never the result's subtype.
	_, res := lastResult(t, evs)
	if res.Subtype != "success" || res.IsError {
		t.Errorf("the recorded result of a failed lane is success; if it changed, a runner may read it: %q is_error=%v", res.Subtype, res.IsError)
	}
}

func TestHeadlessResultCarriesUsage(t *testing.T) {
	for _, name := range []string{"claude-headless-retry.jsonl", "claude-headless-fail.jsonl"} {
		t.Run(name, func(t *testing.T) {
			evs := readStream(t, name)
			_, res := lastResult(t, evs)
			if res.Usage == nil || res.Usage.Output <= 0 || res.Usage.CacheRead+res.Usage.CacheCreate+res.Usage.Input <= 0 {
				t.Errorf("the result event should carry token usage, got %+v", res.Usage)
			}
			if res.Cost <= 0 {
				t.Errorf("the result event should carry total_cost_usd, got %v", res.Cost)
			}
			var withModel struct {
				ModelUsage map[string]json.RawMessage `json:"modelUsage"`
				Turns      int                        `json:"num_turns"`
			}
			if err := json.Unmarshal([]byte(res.raw), &withModel); err != nil {
				t.Fatal(err)
			}
			if len(withModel.ModelUsage) == 0 || withModel.Turns <= 0 {
				t.Errorf("the result event should name per-model usage and its turns, got %+v", withModel)
			}
		})
	}
}

func TestHeadlessDenyRulesHoldUnderP(t *testing.T) {
	evs := readStream(t, "claude-headless-retry.jsonl")
	_, res := lastResult(t, evs)
	pushed := false
	for _, d := range res.Denials {
		if d.Tool == "Bash" && strings.Contains(string(d.Input), "git push") {
			pushed = true
		}
	}
	if !pushed {
		t.Errorf("the lane's deny rule on `git push` should show in permission_denials, got %+v", res.Denials)
	}
	// Under -p nothing can be approved: a Bash command no rule allows is denied too. The
	// recording shows `git add && git commit` refused under acceptEdits, so a headless lane
	// needs allow rules for the commands it must run (docs/lane-contract.md).
	committed := false
	for _, d := range res.Denials {
		if d.Tool == "Bash" && strings.Contains(string(d.Input), "git commit") {
			committed = true
		}
	}
	if !committed {
		t.Errorf("the recorded turn is expected to show git commit refused under -p without an allow rule, got %+v", res.Denials)
	}
}

var placeholder = regexp.MustCompile(`^00000000-0000-0000-0000-\d{12}$`)

func TestHeadlessFixturesAreRedacted(t *testing.T) {
	uuid := regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	apiID := regexp.MustCompile(`\b(toolu|msg|req)_[A-Za-z0-9]{6,}\b`)
	for _, name := range []string{"claude-headless-retry.jsonl", "claude-headless-fail.jsonl"} {
		for i, e := range readStream(t, name) {
			for _, bad := range []string{"/home/", "/Users/", "/run/user", "@gmail", "sk-ant-", "Bearer ", "credential_expires_at", "messaging_socket_path"} {
				if strings.Contains(e.raw, bad) {
					t.Errorf("%s line %d holds %q: redact it in scripts/record-headless.sh", name, i+1, bad)
				}
			}
			for _, id := range uuid.FindAllString(e.raw, -1) {
				if !placeholder.MatchString(id) {
					t.Errorf("%s line %d holds an unredacted id %s", name, i+1, id)
				}
			}
			if id := apiID.FindString(e.raw); id != "" && !regexp.MustCompile(`^(toolu|msg|req)_\d\d$`).MatchString(id) {
				t.Errorf("%s line %d holds an unredacted API id %s", name, i+1, id)
			}
			if e.Type == "system" && strings.HasPrefix(e.Subtype, "ui_") {
				t.Errorf("%s line %d is a UI event from the recording host", name, i+1)
			}
		}
	}
}
