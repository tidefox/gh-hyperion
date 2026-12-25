// Package conductor runs the operator's conversation: one turn at a time of their own Claude
// Code, on their own login, in the project's main checkout (docs/adr/0031). The conversation
// can read and propose, and cannot write: launch.go says what enforces that. It draws
// nothing and applies nothing; a caller shows the events and the proposals, and runs a
// proposal's command itself on the operator's yes.
package conductor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/board"
	"github.com/tidefox/gh-hyperion/internal/driver"
	"github.com/tidefox/gh-hyperion/internal/home"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

var (
	// ErrOff is returned while [lab] conversation is not true in the main checkout's adapter.
	ErrOff = errors.New("the conversation is off: set [lab] conversation = true in " + adapter.FileName)
	// ErrBusy is returned while a turn of the project's conversation is running.
	ErrBusy = errors.New("a turn is already running")
	// ErrStopped is returned by a turn that was stopped.
	ErrStopped = errors.New("the turn was stopped")
)

const (
	// DefaultLimit ends a turn that runs longer than this.
	DefaultLimit   = 15 * time.Minute
	afterExitDelay = 5 * time.Second
	stderrMax      = 4000
	maxStream      = 32 << 20 // of one turn's standard output
)

// Config is what a Conductor needs. Only Dir and Hyp are required: Dir is the project's main
// checkout or a directory in it, and Hyp the absolute path of the hyp binary (os.Executable).
// State defaults to journal.DefaultRoot, Claude to "claude", Limit to DefaultLimit and
// Environ to os.Environ. An empty Model or Effort leaves the operator's own.
type Config struct {
	Dir     string
	Hyp     string
	State   string
	Claude  string
	Model   string
	Effort  string
	Limit   time.Duration
	Environ []string
}

// Conductor runs the turns of one project's conversations.
type Conductor struct {
	cfg     Config
	root    string // the main checkout
	project string
	state   string // <state>/<project>/conductor
	secrets []string
	// Warnings says what of the operator's setup will not reach the conversation.
	Warnings []string

	mu     sync.Mutex
	busy   bool
	cancel context.CancelCauseFunc
}

// Open checks the switch, the checkout and the paths, and starts nothing.
func Open(ctx context.Context, cfg Config) (*Conductor, error) {
	if cfg.Environ == nil {
		cfg.Environ = os.Environ()
	}
	if cfg.Claude == "" {
		cfg.Claude = driver.Claude{}.Binary()
	}
	if cfg.Limit <= 0 {
		cfg.Limit = DefaultLimit
	}
	if !word.MatchString(cfg.Hyp) {
		return nil, fmt.Errorf("conductor: %q must be an absolute path of letters, digits and ._+- to stand in a permission rule", cfg.Hyp)
	}
	a, root, err := loadRoot(ctx, cfg.Dir)
	if err != nil {
		return nil, err
	}
	if cfg.State == "" {
		if cfg.State, err = journal.DefaultRoot(); err != nil {
			return nil, err
		}
	}
	c := &Conductor{cfg: cfg, root: root, project: a.Project.Name, state: filepath.Join(cfg.State, a.Project.Name, "conductor")}
	if err := os.MkdirAll(c.state, 0o700); err != nil {
		return nil, err
	}
	c.secrets, c.Warnings = secretPaths(cfg.Environ)
	return c, nil
}

// loadRoot loads the adapter of the main checkout holding dir. A lane's worktree is refused:
// its adapter is the lane's to edit, and a lane never talks to the conductor.
func loadRoot(ctx context.Context, dir string) (*adapter.Adapter, string, error) {
	a, path, err := adapter.Load(dir)
	if err != nil {
		return nil, "", err
	}
	root := filepath.Dir(path)
	dirs, err := lane.Git(ctx, root, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return nil, "", fmt.Errorf("conductor: %w", err)
	}
	if own, common, _ := strings.Cut(dirs, "\n"); own != common || lane.IsClone(root) {
		return nil, "", fmt.Errorf("conductor: %s is a linked worktree; the conversation runs in the project's main checkout", root)
	}
	if !a.Lab.Conversation {
		return nil, "", ErrOff
	}
	return a, root, nil
}

// secretPaths are the paths the deny rules name beyond the usual ones: all of Hyperion's
// (home.Private) and the App key, wherever the environment puts them.
func secretPaths(environ []string) (paths, warnings []string) {
	env := map[string]string{}
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	host := home.Host{
		Getenv: func(k string) string { return env[k] },
		UserHome: func() (string, error) {
			if env["HOME"] == "" {
				return "", errors.New("HOME is not set")
			}
			return env["HOME"], nil
		},
	}
	paths = host.Private()
	if key := env["HYPERION_APP_KEY"]; key != "" {
		if abs, err := filepath.Abs(key); err == nil {
			paths = append(paths, abs)
		}
	}
	if env[board.TokenEnv] != "" {
		file, err := host.ConfigFile(board.TokenFile)
		if err == nil {
			_, err = os.Stat(file)
		}
		if err != nil {
			warnings = append(warnings, board.TokenEnv+" is not passed to the conversation; for its board reads, put the token in the "+
				board.TokenFile+" file of the config directory, or log in with gh")
		}
	}
	return paths, warnings
}

// Turn is one message of the operator's.
type Turn struct {
	Message string
	Session string                   // a conversation to resume, from Conversations; "" starts one
	Title   string                   // of a new conversation; the message's first line when empty
	OnEvent func(driver.StreamEvent) // each event as it arrives, for drawing; may be nil
}

// Result is what a turn did. It is filled as far as the turn got, whatever the error.
type Result struct {
	Session string
	Model   string // the one that answered, as the harness names it; "" when it did not say
	Events  []driver.StreamEvent
	// CostUSD is the conversation's cost so far, the CLI's own estimate.
	CostUSD float64
	// ContextTokens is what the conversation now holds of the model's ContextWindow; each is
	// 0 when the stream did not say.
	ContextTokens int
	ContextWindow int
	Proposals     []Proposal
	Refused       []string // change sets that did not pass the check, with why
}

// Stop ends the running turn and everything it started. Without one it does nothing.
func (c *Conductor) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		c.cancel(ErrStopped)
	}
}

// begin takes the one turn the project has, in this process and across processes.
func (c *Conductor) begin(ctx context.Context) (context.Context, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.busy {
		return nil, nil, ErrBusy
	}
	unlock, err := tryLock(filepath.Join(c.state, "turn.lock"))
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	c.busy, c.cancel = true, cancel
	return ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		cancel(nil)
		unlock()
		c.busy, c.cancel = false, nil
	}, nil
}

// Run runs one turn and returns when it has ended.
func (c *Conductor) Run(ctx context.Context, t Turn) (Result, error) {
	var res Result
	if strings.TrimSpace(t.Message) == "" {
		return res, errors.New("conductor: an empty message")
	}
	ctx, end, err := c.begin(ctx)
	if err != nil {
		return res, err
	}
	defer end()
	// The switch is read at each turn: turning it off stops the next one.
	if _, _, err := loadRoot(ctx, c.root); err != nil {
		return res, err
	}
	conv, resume := Conversation{ID: t.Session}, t.Session != ""
	if resume {
		all, err := c.Conversations()
		if err != nil {
			return res, err
		}
		i := slices.IndexFunc(all, func(o Conversation) bool { return o.ID == t.Session })
		if i < 0 {
			return res, fmt.Errorf("conductor: no conversation %q in %s", t.Session, c.project)
		}
		conv = all[i]
	} else {
		if conv.ID, err = newSession(); err != nil {
			return res, err
		}
		if conv.Title = title(t.Title); conv.Title == "" {
			conv.Title = title(t.Message)
		}
	}
	res.Session = conv.ID
	memory := memoryDir(c.cfg.Environ, c.root)
	promptFile, err := c.writePrompt(memory)
	if err != nil {
		return res, err
	}
	args, err := launchArgs(c.cfg.Hyp, conv.ID, resume, c.cfg.Model, c.cfg.Effort, c.secrets, promptFile, memory)
	if err != nil {
		return res, err
	}

	limited, cancel := context.WithTimeout(ctx, c.cfg.Limit)
	defer cancel()
	cmd := exec.CommandContext(limited, c.cfg.Claude, args...)
	cmd.Dir, cmd.Env = c.root, environment(c.cfg.Environ)
	cmd.Stdin = strings.NewReader(t.Message)
	s := &stream{res: &res, on: t.OnEvent}
	// The conversation is kept once the harness says it has the session, so that a turn
	// stopped later can be resumed and one that never started is not listed.
	var keepErr error
	s.started = func() {
		conv.Updated = time.Now().UTC()
		keepErr = c.keep(conv)
	}
	var errb capped
	cmd.Stdout, cmd.Stderr = s, &errb
	cmd.WaitDelay = afterExitDelay
	lane.OwnTree(cmd)
	runErr := cmd.Start()
	if runErr == nil {
		runErr = cmd.Wait()
		lane.EndGroup(cmd)
	}
	s.flush()

	switch {
	case errors.Is(context.Cause(ctx), ErrStopped):
		return res, ErrStopped
	case ctx.Err() != nil:
		return res, ctx.Err()
	case errors.Is(limited.Err(), context.DeadlineExceeded):
		return res, fmt.Errorf("conductor: the turn passed %s and was stopped", c.cfg.Limit)
	case s.err != nil:
		return res, s.err
	case runErr != nil:
		msg := strings.TrimSpace(errb.buf.String())
		if len(msg) > stderrMax {
			msg = msg[len(msg)-stderrMax:]
		}
		return res, fmt.Errorf("conductor: claude -p did not end cleanly: %w: %s", runErr, strings.ToValidUTF8(msg, ""))
	case keepErr != nil:
		return res, keepErr
	}

	var sets []string
	for _, e := range res.Events {
		if e.Kind == driver.StreamText {
			sets = append(sets, blocks(e.Text)...)
		}
	}
	for i, set := range sets {
		if i == maxProposals {
			res.Refused = append(res.Refused, fmt.Sprintf("a turn makes at most %d proposals; %d were not checked", maxProposals, len(sets)-i))
			break
		}
		p, err := c.propose(ctx, set)
		if err != nil {
			res.Refused = append(res.Refused, err.Error())
			continue
		}
		res.Proposals = append(res.Proposals, p)
	}
	// A stop can also come while the proposals are checked.
	if errors.Is(context.Cause(ctx), ErrStopped) {
		return res, ErrStopped
	}
	return res, nil
}

// stream takes claude's standard output: each line goes through the driver's parser, and the
// context's size is read from the same line.
type stream struct {
	res     *Result
	on      func(driver.StreamEvent)
	started func()

	pending []byte
	read    int
	err     error
}

func (s *stream) Write(p []byte) (int, error) {
	if s.read += len(p); s.read > maxStream {
		s.err = errors.New("conductor: the turn printed too much; the rest was dropped")
		return len(p), nil
	}
	s.pending = append(s.pending, p...)
	for {
		i := bytes.IndexByte(s.pending, '\n')
		if i < 0 {
			return len(p), nil
		}
		s.line(s.pending[:i])
		s.pending = s.pending[i+1:]
	}
}

func (s *stream) flush() {
	if len(s.pending) > 0 {
		s.line(s.pending)
		s.pending = nil
	}
}

func (s *stream) line(line []byte) {
	s.context(line)
	var parser driver.StreamParser = driver.Claude{}
	evs, err := parser.ParseStream(bytes.NewReader(line))
	if err != nil && err != io.EOF {
		return // not an event
	}
	for _, e := range evs {
		switch e.Kind {
		case driver.StreamSession:
			s.res.Model = e.Model
			s.started()
		case driver.StreamUsage:
			if e.CostUSD > 0 {
				s.res.CostUSD = e.CostUSD
			}
		}
		s.res.Events = append(s.res.Events, e)
		if s.on != nil {
			s.on(e)
		}
	}
}

// context reads the size of the context: the last request's own tokens, from an assistant
// line (a result's usage sums every request of the turn), and the model's window.
func (s *stream) context(line []byte) {
	var l struct {
		Type    string `json:"type"`
		Parent  string `json:"parent_tool_use_id"`
		Message struct {
			Usage struct {
				Input       int `json:"input_tokens"`
				CacheCreate int `json:"cache_creation_input_tokens"`
				CacheRead   int `json:"cache_read_input_tokens"`
				Output      int `json:"output_tokens"`
			} `json:"usage"`
		} `json:"message"`
		Models map[string]struct {
			Window int `json:"contextWindow"`
		} `json:"modelUsage"`
	}
	// A line of another shape (a message that is a string) has nothing to add.
	if json.Unmarshal(line, &l) != nil {
		return
	}
	switch l.Type {
	case "assistant":
		u := l.Message.Usage
		if n := u.Input + u.CacheCreate + u.CacheRead + u.Output; n > 0 && l.Parent == "" {
			s.res.ContextTokens = n
		}
	case "result":
		for _, m := range l.Models {
			s.res.ContextWindow = max(s.res.ContextWindow, m.Window)
		}
	}
}
