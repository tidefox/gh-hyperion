package tui

import (
	"strconv"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/board"
)

// merge is a merge the next read brings.
func (f *factory) merge(id string) {
	f.t.Helper()
	f.board(id, board.Done, "")
	f.closed(id, true)
	f.reads()
}

// hourLater is the focus lost for an hour, and the rams of before over.
func (f *factory) hourLater() {
	f.t.Helper()
	f.now = f.now.Add(time.Hour)
	f.reads()
	f.m = send(f.m, frameMsg(f.m.chart.motion.seq))
	f.rams()
}

func TestAMergeReplaysAfterAnHourAway(t *testing.T) {
	f := newFactory(t, 1, 200, 50)
	f.m = send(f.m, tea.BlurMsg{})
	f.merge("PVTI_50")
	f.hourLater()
	f.m = send(f.m, tea.FocusMsg{})
	f.rams("PVTI_50")
	f.now = f.now.Add(10 * time.Second)
	f.m = send(send(f.m, tea.BlurMsg{}), tea.FocusMsg{})
	f.m = send(f.m, frameMsg(f.m.chart.motion.seq))
	f.rams() // once
}

func TestAMergeSeenAwayWaitsForTheMapAnyLength(t *testing.T) {
	for name, front := range map[string]func(*factory){
		"another view while it merged": func(f *factory) {
			f.m = press(f.m, "b")
			f.m = send(f.m, tea.BlurMsg{})
			f.merge("PVTI_50")
		},
		"another view since it played": func(f *factory) {
			f.m = send(f.m, tea.BlurMsg{})
			f.merge("PVTI_50")
			f.now = f.now.Add(10 * time.Second) // its ram is over before the map is left
			f.m = press(send(f.m, frameMsg(f.m.chart.motion.seq)), "b")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFactory(t, 1, 200, 50)
			front(f)
			f.hourLater()
			f.m = send(f.m, tea.FocusMsg{})
			f.rams()
			f.now = f.now.Add(time.Hour)
			f.m = press(f.m, "b")
			f.rams("PVTI_50")
		})
	}
}

func TestOnlyTheFiveNewestMergesReplay(t *testing.T) {
	f := newFactory(t, 7, 200, 80)
	f.m = send(f.m, tea.BlurMsg{})
	// The last by its name is the first to merge: the age decides, not the name.
	for i := 6; i >= 0; i-- {
		f.merge("PVTI_" + strconv.Itoa(50+i))
	}
	f.hourLater()
	f.m = send(f.m, tea.FocusMsg{})
	f.rams("PVTI_50", "PVTI_51", "PVTI_52", "PVTI_53", "PVTI_54")
}
