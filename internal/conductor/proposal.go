package conductor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/changes"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// proposalFence is the info string of a fenced block that holds a change set.
const proposalFence = "hyperion-changes"

// maxProposals bounds the checks one turn can start.
const maxProposals = 5

// checkLimit is how long one `hyp board apply` dry run may take.
const checkLimit = 3 * time.Minute

// Proposal is a change set that `hyp board apply` has checked. It is shown to the operator;
// this package never applies it.
type Proposal struct {
	// ID is a digest of the file and the diff: a proposal that changed in either is another
	// one, and needs another yes.
	ID   string
	Path string
	Diff string // what hyp board apply printed without --yes
	// Command is what applies it, for the caller to run on the operator's yes to this card.
	Command []string
}

// CommandLine is Command as a shell would take it, to show.
func (p Proposal) CommandLine() string {
	parts := make([]string, len(p.Command))
	for i, a := range p.Command {
		if a != "" && !strings.ContainsFunc(a, func(r rune) bool { return !strings.ContainsRune(shellSafe, r) }) {
			parts[i] = a
		} else {
			parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(parts, " ")
}

const shellSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._/+-"

// blocks returns the contents of the change-set fences in text.
func blocks(text string) []string {
	var (
		out    []string
		body   []string
		fence  string // the fence that is open, "" outside one
		wanted bool
	)
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if fence == "" {
			if n := len(t) - len(strings.TrimLeft(t, "`")); n >= 3 {
				fence, wanted, body = t[:n], strings.TrimSpace(t[n:]) == proposalFence, nil
			}
			continue
		}
		if strings.HasPrefix(t, fence) && strings.Trim(t, "`") == "" {
			if wanted {
				out = append(out, strings.Join(body, "\n")+"\n")
			}
			fence = ""
			continue
		}
		body = append(body, line)
	}
	return out
}

// propose writes a change set to the state directory, under its digest, and checks it.
func (c *Conductor) propose(ctx context.Context, set string) (Proposal, error) {
	if _, err := changes.Decode([]byte(set)); err != nil {
		return Proposal{}, err
	}
	sum := sha256.Sum256([]byte(set))
	path := filepath.Join(c.state, "proposals", hex.EncodeToString(sum[:8])+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Proposal{}, err
	}
	if err := lanerec.WriteFilePrivate(path, []byte(set)); err != nil {
		return Proposal{}, err
	}
	return c.check(ctx, path)
}

// check runs `hyp board apply` without --yes on path.
func (c *Conductor) check(ctx context.Context, path string) (Proposal, error) {
	set, err := os.ReadFile(path)
	if err != nil {
		return Proposal{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.cfg.Hyp, "board", "apply", "-C", c.root, path)
	cmd.Dir, cmd.Env = c.root, environment(c.cfg.Environ)
	var out, errb capped
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.WaitDelay = afterExitDelay
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.buf.String())
		if msg == "" {
			msg = err.Error()
		}
		return Proposal{}, errors.New("hyp board apply refused the change set: " + msg)
	}
	diff := out.buf.String()
	sum := sha256.Sum256(append(append(slices.Clone(set), 0), diff...))
	return Proposal{
		ID: hex.EncodeToString(sum[:8]), Path: path, Diff: diff,
		Command: []string{c.cfg.Hyp, "board", "apply", "-C", c.root, "--yes", path},
	}, nil
}

// Recheck is for the moment of the operator's yes: it checks p's file again. same is false
// when the file or the diff is no longer what was shown; now is then a new proposal, to show
// and ask about again, and p's command must not run.
func (c *Conductor) Recheck(ctx context.Context, p Proposal) (now Proposal, same bool, err error) {
	if filepath.Dir(p.Path) != filepath.Join(c.state, "proposals") {
		return Proposal{}, false, fmt.Errorf("%s is not a proposal of this project", p.Path)
	}
	now, err = c.check(ctx, p.Path)
	if err != nil {
		return Proposal{}, false, err
	}
	return now, now.ID == p.ID, nil
}

// capped keeps the first maxOutput bytes of what a command prints.
type capped struct{ buf bytes.Buffer }

const maxOutput = 1 << 20

func (c *capped) Write(p []byte) (int, error) {
	if room := maxOutput - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}
