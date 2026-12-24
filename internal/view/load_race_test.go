package view

import (
	"sync"
	"testing"
)

// Two reloads at once wrote one map and ended the whole program.
func TestReloadsAtOnceDoNotCollide(t *testing.T) {
	root := stateDir(t)
	for range 20 {
		l := NewLoader(options(t, root))
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if _, _, err := l.Reload(); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
}
