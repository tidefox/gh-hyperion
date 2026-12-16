package planner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/lane"
)

// Why a planner call gave nothing usable. A Failure carries one, and the journal records it.
const (
	Down       = "down"        // the harness is not installed, or exited without an answer
	Timeout    = "timeout"     // it took longer than the limit
	OverBudget = "over_budget" // it hit its spending limit
	Errored    = "error"       // it answered with an error, or without the structured output
	Invalid    = "invalid"     // it answered, and code rejected the answer
	TooLarge   = "too_large"   // the queue is longer than one call takes
)

// Failure is a planner call that gave nothing usable.
type Failure struct {
	Kind   string
	Detail string
}

func (f *Failure) Error() string {
	if f.Detail == "" {
		return f.Kind
	}
	return f.Kind + ": " + f.Detail
}

// Request is one call to the planner.
type Request struct {
	System    string
	Prompt    string
	Schema    []byte
	Model     string  // empty: the harness's own default
	BudgetUSD float64 // at most this much is spent on the call
}

// Runner calls a harness in its headless JSON mode and returns the structured output. Tests
// use a fake; ClaudeRunner is the real one.
type Runner interface {
	Run(ctx context.Context, r Request) (json.RawMessage, error)
}

// ExecFunc runs a program with the given standard input in dir, with exactly env as its
// environment, and returns its standard output. A non-zero exit still returns the output.
type ExecFunc func(ctx context.Context, dir string, env []string, stdin []byte, name string, args ...string) (stdout []byte, err error)

// ClaudeRunner runs `claude -p --output-format json --json-schema <schema>`.
//
// The model gets no tools and no MCP servers, no session is saved, and the call runs in an
// empty directory, so the project's own instructions and settings are not loaded. The queue
// text goes in on standard input, not on the command line. The environment has no GitHub
// credential: the planner needs none.
type ClaudeRunner struct {
	Bin  string   // default "claude"
	Exec ExecFunc // default: run the program
	Env  []string // default: os.Environ()
}

// Args is the claude command line for a request, without the prompt (standard input).
func (c ClaudeRunner) Args(r Request) []string {
	args := []string{
		"-p", "--output-format", "json", "--json-schema", string(r.Schema),
		"--tools", "", "--strict-mcp-config", "--no-session-persistence",
		"--system-prompt", r.System,
	}
	if r.BudgetUSD > 0 {
		args = append(args, "--max-budget-usd", strconv.FormatFloat(r.BudgetUSD, 'f', -1, 64))
	}
	if r.Model != "" {
		args = append(args, "--model", r.Model)
	}
	return args
}

// Run implements Runner.
func (c ClaudeRunner) Run(ctx context.Context, r Request) (json.RawMessage, error) {
	bin, run, env := c.Bin, c.Exec, c.Env
	if bin == "" {
		bin = "claude"
	}
	if run == nil {
		run = execProgram
	}
	if env == nil {
		env = os.Environ()
	}
	dir, err := os.MkdirTemp("", "hyperion-planner-")
	if err != nil {
		return nil, &Failure{Errored, err.Error()}
	}
	defer os.RemoveAll(dir)

	out, err := run(ctx, dir, withoutCredentials(env), []byte(r.Prompt), bin, c.Args(r)...)
	if ctx.Err() != nil {
		return nil, &Failure{Timeout, fmt.Sprintf("no answer before %v", ctx.Err())}
	}
	// A call that ran out of budget exits non-zero but still prints its result, so the
	// output is read first.
	res, perr := parseResult(out)
	switch {
	case perr == nil:
		return res, nil
	case errors.As(perr, new(*Failure)) && len(bytes.TrimSpace(out)) > 0:
		return nil, perr
	case errors.Is(err, exec.ErrNotFound):
		return nil, &Failure{Down, bin + " is not installed"}
	case err != nil:
		return nil, &Failure{Down, oneLine(err.Error())}
	}
	return nil, perr
}

// parseResult reads claude's JSON result: an error result is a Failure, and so is a result
// without the structured output.
func parseResult(out []byte) (json.RawMessage, error) {
	var r struct {
		IsError    bool            `json:"is_error"`
		Subtype    string          `json:"subtype"`
		Result     string          `json:"result"`
		Structured json.RawMessage `json:"structured_output"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return nil, &Failure{Errored, "the harness printed no JSON result"}
	}
	switch {
	case strings.Contains(r.Subtype, "budget"):
		return nil, &Failure{OverBudget, r.Subtype}
	case r.IsError || (r.Subtype != "" && r.Subtype != "success"):
		return nil, &Failure{Errored, oneLine(r.Subtype + " " + r.Result)}
	case len(r.Structured) == 0 || string(r.Structured) == "null":
		return nil, &Failure{Errored, "the harness returned no structured output"}
	}
	return r.Structured, nil
}

// withoutCredentials removes the GitHub credential variables from an environment.
func withoutCredentials(env []string) []string {
	drop := lane.CredentialVars()
	var out []string
next:
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		for _, d := range drop {
			if name == d {
				continue next
			}
		}
		out = append(out, kv)
	}
	return out
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

// maxOutput bounds what a planner call may print.
const maxOutput = 4 << 20

type capped struct{ buf bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if room := maxOutput - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func execProgram(ctx context.Context, dir string, env []string, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Stdin = bytes.NewReader(stdin)
	var out capped
	cmd.Stdout = &out
	ownGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	return out.buf.Bytes(), err
}
