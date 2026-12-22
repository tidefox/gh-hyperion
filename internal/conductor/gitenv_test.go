//go:build unix

package conductor

import (
	"context"
	"os"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/gittest"
	"github.com/tidefox/gh-hyperion/internal/lane"
)

func TestMain(m *testing.M) {
	gittest.ClearEnv()
	os.Exit(m.Run())
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	args = append([]string{"-c", "user.name=acme", "-c", "user.email=acme@example.com", "-c", "commit.gpgsign=false"}, args...)
	if _, err := lane.Git(context.Background(), dir, args...); err != nil {
		t.Fatal(err)
	}
}
