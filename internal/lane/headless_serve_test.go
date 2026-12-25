//go:build unix

package lane

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/hook"
)

func envOf(lines []string, name string) (string, bool) {
	for _, l := range lines {
		if v, ok := strings.CutPrefix(l, name+"="); ok {
			return v, true
		}
	}
	return "", false
}

func TestHeadlessTurnServesASocketOnlyWhenAsked(t *testing.T) {
	r := newHeadlessRig(t)
	r.turn.Environ = append(r.turn.Environ, hook.SocketEnv+"=/somebody/elses")
	r.hookWrites(KindVerifyPassed, `{}`)
	r.run(context.Background())
	if v, ok := envOf(r.lines("env"), hook.SocketEnv); ok {
		t.Errorf("without Serve the turn was given %q", v)
	}

	r.turn.Serve = &hook.Handlers{}
	r.run(context.Background())
	path, ok := envOf(r.lines("env"), hook.SocketEnv)
	if !ok || path == "/somebody/elses" {
		t.Fatalf("socket = %q", path)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the socket outlived the turn: %v", err)
	}
}
