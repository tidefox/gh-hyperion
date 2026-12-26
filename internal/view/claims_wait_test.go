package view

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/journal"
)

// A loaded View follows the refusal's file, so a viewer needs no restart.
func TestTheViewFollowsTheRecordedRefusal(t *testing.T) {
	root := t.TempDir()
	jr, err := journal.New(root)
	if err != nil {
		t.Fatal(err)
	}
	const project = "acme-widgets"
	l := NewLoader(Options{Root: root, Project: project})
	reload := func() Foreman {
		t.Helper()
		v, _, err := l.Reload()
		if err != nil {
			t.Fatal(err)
		}
		return v.Foreman
	}
	rec := foreman.ContextRefusal{Kind: foreman.ContextProvenance, Reason: "AGENTS.md", CheckedAt: time.Now().UTC()}
	if err := foreman.SaveContextRefusal(jr, project, rec); err != nil {
		t.Fatal(err)
	}
	if f := reload(); f.Refused == nil || f.Refused.Reason != rec.Reason {
		t.Errorf("recorded: %+v", f)
	}
	if err := foreman.ClearContextRefusal(jr, project); err != nil {
		t.Fatal(err)
	}
	if f := reload(); f.Refused != nil || f.RefusedUnread != "" {
		t.Errorf("cleared: %+v", f)
	}
	if err := os.WriteFile(filepath.Join(root, project, foreman.ForemanItem+".context"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f := reload(); f.Refused != nil || f.RefusedUnread == "" {
		t.Errorf("unreadable: %+v", f)
	}
}

func TestAResumedLineEndsTheReasonForClaimingNothing(t *testing.T) {
	lines := []string{
		"2026-12-20T09:00:00Z foreman: not claiming: agent-context file AGENTS.md",
		"2026-12-20T09:10:00Z foreman: agent-context files trusted; claiming resumed",
	}
	if n := lastNoClaim(lines); n != nil {
		t.Errorf("no claim = %+v", n)
	}
}
