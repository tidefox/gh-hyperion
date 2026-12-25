package main

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/hook"
)

// A lane runs go test with its runner's socket in the environment. The tests of the hooks and
// of lane report must send it nothing: run them as a lane would, against a socket that counts.
func TestNoTestAsksTheLanesRunner(t *testing.T) {
	// Near the root: a socket's path may be about 100 bytes long.
	dir, err := os.MkdirTemp("", "hyp-env-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			asked.Add(1)
			conn.Close()
		}
	}()
	cmd := exec.Command(os.Args[0], "-test.run=^(TestHook|TestLaneReport)")
	cmd.Env = append(os.Environ(), hook.SocketEnv+"="+path)
	out, err := cmd.CombinedOutput()
	l.Close()
	<-done
	if err != nil {
		t.Errorf("the tests failed with %s set: %v\n%s", hook.SocketEnv, err, out)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the tests asked the socket %d times", n)
	}
}
