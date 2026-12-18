// Package gittest isolates tests that run git from the caller's environment.
//
// A git command inherits GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE and other GIT_* variables
// from its parent (for example under `git rebase --exec`), which redirects git away from a
// test's temporary repository and into the repository the tests are run from. Calling
// ClearEnv in TestMain unsets every inherited GIT_* variable before any test runs.
package gittest

import (
	"os"
	"strings"
)

// ClearEnv unsets every inherited GIT_* environment variable in the current process so git
// commands run by tests cannot reach a repository outside their temporary directory.
func ClearEnv() {
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_") {
			_ = os.Unsetenv(k)
		}
	}
}
