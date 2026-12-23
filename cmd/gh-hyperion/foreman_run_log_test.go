//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A failed command's output has lines of its own: each is logged with the entry's time and the
// mark, so that a filter by time or lane keeps them. The lines after the first are indented,
// so that one is never read as an entry of its own.
func TestForemanRunLogsEveryLineOfAFailedOpWithItsTime(t *testing.T) {
	r := newRunEnv(t)
	head := r.commit(t)
	r.pushed(t, head, 7)
	r.gh.pr = "pr_merged.json"
	r.s.On("SetStatus", "set-status-in-progress.json")
	foremanHyp = func(context.Context, []string) (string, error) {
		return "", errors.New("first of it\nstarted: second of it\nthird of it")
	}

	out := r.foreman(t, "--once")
	log, err := os.ReadFile(filepath.Join(r.jr.Root, "acme-widgets", "foreman.log"))
	if err != nil {
		t.Fatal(err)
	}
	mark := r.now.Format(time.RFC3339) + " foreman: "
	for name, got := range map[string]string{"standard output": out, "foreman.log": string(log)} {
		for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
			if !strings.HasPrefix(line, mark) {
				t.Errorf("%s: a line without the time and mark: %q", name, line)
			}
		}
		want := "failed: first of it\n" + mark + "  started: second of it\n" + mark + "  third of it\n"
		if !strings.Contains(got, want) {
			t.Errorf("%s: want %q in:\n%s", name, want, got)
		}
	}
}
