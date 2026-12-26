package tui

import (
	"testing"
	"time"

	"github.com/tidefox/gh-hyperion/internal/board"
)

// sleeps is the machine asleep for an hour: the clock goes on, and nothing is read.
func (f *factory) sleeps() { f.now = f.now.Add(time.Hour) }

// readsFor is reads going on for d, half a minute apart.
func (f *factory) readsFor(d time.Duration) {
	f.t.Helper()
	for end := f.now.Add(d); f.now.Before(end); {
		f.now = f.now.Add(30 * time.Second)
		f.reads()
	}
}

func TestAMergeDuringSleepRamsOnce(t *testing.T) {
	f := newFactory(t, 1, 200, 50)
	f.sleeps()
	f.merge("PVTI_50")
	f.rams("PVTI_50")
	f.now = f.now.Add(10 * time.Second)
	f.m = send(f.m, frameMsg(f.m.chart.motion.seq))
	f.reads()
	f.rams()
}

// The first read after the sleep may find the board saying Done and the close not journaled yet.
func TestALaneOffTheMapAfterSleepIsStillKnown(t *testing.T) {
	f := newFactory(t, 1, 200, 50)
	f.sleeps()
	f.board("PVTI_50", board.Done, "1")
	f.reads()
	f.reads()
	f.rams()
	f.closed("PVTI_50", true)
	f.reads()
	f.rams("PVTI_50")
}

// The time asleep does not count, the time read before and after it does.
func TestALaneGoneWhileReadsWentOnIsForgotten(t *testing.T) {
	for name, gone := range map[string]func(*factory){
		"awake": func(f *factory) { f.readsFor(newsKept + time.Minute) },
		"with a sleep between": func(f *factory) {
			f.readsFor(newsKept / 2)
			f.sleeps()
			f.reads()
			f.readsFor(newsKept/2 + time.Minute)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFactory(t, 1, 200, 50)
			f.board("PVTI_50", board.Done, "1")
			f.reads()
			gone(f)
			f.closed("PVTI_50", true)
			f.reads()
			f.rams()
		})
	}
}
