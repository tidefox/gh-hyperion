package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/agentctx"
	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

// contextRefusal is err as a refusal of the agent-context files. An error that says the check
// could not be made is none.
func contextRefusal(err error) (foreman.ContextRefusal, bool) {
	var prov *agentctx.ProvenanceError
	if errors.As(err, &prov) {
		return foreman.ContextRefusal{Kind: foreman.ContextProvenance, Reason: oneLine(prov.Error(), 600)}, true
	}
	var mismatch *agentctx.BaseMismatchError
	if errors.As(err, &mismatch) {
		return foreman.ContextRefusal{Kind: foreman.ContextMismatch, Reason: oneLine(mismatch.Error(), 600)}, true
	}
	return foreman.ContextRefusal{}, false
}

// headRecorder keeps the default branch's head that a check read.
type headRecorder struct {
	agentctx.API
	head string
}

func (h *headRecorder) BranchHead(ctx context.Context, owner, repo, branch string) (string, error) {
	sha, err := h.API.BranchHead(ctx, owner, repo, branch)
	h.head = sha
	return sha, err
}

// noteContextCheck keeps what a check came to: a pass forgets the refusal, a refusal is
// recorded, and a check that could not be made leaves what was there.
func noteContextCheck(jr *journal.Journal, project, head string, checkErr error, stderr io.Writer) {
	var err error
	if r, refused := contextRefusal(checkErr); refused {
		r.Head, r.CheckedAt = head, clock().UTC()
		err = foreman.SaveContextRefusal(jr, project, r)
	} else if checkErr == nil {
		err = foreman.ClearContextRefusal(jr, project)
	}
	if err != nil {
		fmt.Fprintln(stderr, "claim: could not record the agent-context check:", err)
	}
}

// checkContextAt is verifyClaimContext with the repository and credentials a claim uses.
func checkContextAt(ctx context.Context, a *adapter.Adapter, root string, jr *journal.Journal, stderr io.Writer) error {
	repo := lane.Repo{Dir: root}
	if err := repo.CheckBase(ctx, a.Project.Base); err != nil {
		return err
	}
	rem, err := claimRepo(ctx, repo, a.Project.Base, "")
	if err != nil {
		return err
	}
	app, inst, err := claimAppInst(ctx, rem.Owner, rem.Repo)
	if err != nil {
		return err
	}
	return verifyClaimContext(ctx, a, root, jr, app, inst, rem, stderr)
}

// recheckContext runs the check with no item to claim, under the claim lock.
func recheckContext(ctx context.Context, root string, jr *journal.Journal, stderr io.Writer) error {
	a, _, err := loadProject(root)
	if err != nil {
		return err
	}
	release, err := lane.Lock(filepath.Join(jr.Root, a.Project.Name, "claim.lock"))
	if err != nil {
		return err
	}
	defer release()
	return checkContextAt(ctx, a, root, jr, stderr)
}

// contextHold is why the recorded refusal still holds claims, or "". The check runs again
// once the default branch, def as just fetched, has moved, and else every
// foreman.ContextRecheck.
func (f *foremanClaims) contextHold(ctx context.Context, def string) string {
	rec, err := foreman.ReadContextRefusal(f.jr, f.project)
	if err != nil {
		f.log("cannot read the agent-context refusal: " + oneLine(err.Error(), 300))
		return "" // the claim checks for itself
	}
	if rec == nil {
		return ""
	}
	moved := false
	if def != "" {
		head, err := lane.Git(ctx, f.root, "rev-parse", "refs/remotes/origin/"+def)
		moved = err == nil && head != rec.Head
	}
	if !moved && clock().Sub(rec.CheckedAt) < foreman.ContextRecheck {
		return rec.String()
	}
	err = recheckContext(ctx, f.root, f.jr, f.stderr)
	if err == nil {
		return ""
	}
	if now, refused := contextRefusal(err); refused {
		return now.String()
	}
	f.log("the agent-context check could not be made: " + oneLine(err.Error(), 300))
	return rec.String()
}
