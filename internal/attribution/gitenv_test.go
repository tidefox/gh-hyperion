package attribution

import (
	"os"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/gittest"
)

func TestMain(m *testing.M) {
	gittest.ClearEnv()
	os.Exit(m.Run())
}
