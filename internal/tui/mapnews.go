package tui

import (
	"maps"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
)

// What became of the lanes from one View to another (docs/ui-design.md, "Movement"). A merge does
// not come as one jump from a track into the pile. The foreman sees it up to a tick after GitHub;
// the board may say Done, by GitHub's own automation or the foreman's move, seconds before the
// lane's close is journaled, and until then the item is nowhere on the map. And the map may not be
// in front, or nobody at the terminal. So the lanes are remembered, and a merge waits to be shown.

const (
	newsKept = 10 * time.Minute       // a lane that left the map, and a merge not shown, are remembered
	newsGap  = time.Minute            // reads further apart than this did not go on: a sleeping machine
	ramMost  = 5                      // merges play at once, the newest
	ramWait  = 400 * time.Millisecond // before a merge that waited, for the eye to get there
	ramApart = 350 * time.Millisecond // between two of them
	ramRun   = 30                     // the least way to the screen's edge, in cells
	ramSeen  = 12                     // of the pile's cards on screen, else it is off it
)

// cardAt is where a lane's card was last drawn, and when a View last had the lane.
type cardAt struct {
	at    time.Time // moved on by the time nothing was read, which does not age a lane
	drawn bool
	zoom  mapZoom
	x, y  int
	// unseen is a merge that came or was shown while the terminal had not the focus: it waits to
	// be shown however long that takes.
	unseen bool
}

// mapNews is what is remembered between two Views. Its maps are never changed in place: a Model is
// a value, and shares them with the one before it.
type mapNews struct {
	known   bool      // a View came before
	read    time.Time // when the last one did
	lanes   map[string]cardAt
	claimed map[string]bool   // the lanes the last message brought
	merges  map[string]cardAt // merged and not shown yet; at is when that was seen
	missed  map[string]cardAt // shown while the terminal had not the focus
	away    bool              // it has not
	waited  bool              // the merges are shown later than they came
}

// back is the focus coming back: what was shown meanwhile is shown once more.
func (n *mapNews) back() {
	if n.away && len(n.missed) > 0 {
		n.merges, n.waited = maps.Clone(n.merges), true
		if n.merges == nil {
			n.merges = map[string]cardAt{}
		}
		maps.Copy(n.merges, n.missed)
	}
	n.away, n.missed = false, nil
}

// takeNews compares a new View with what is remembered. shown is the map as it was drawn before.
func (m *Model) takeNews(msg tea.Msg, shown mapScene) {
	n := &m.chart.motion.news
	n.claimed = nil
	if _, ok := msg.(viewMsg); !ok || !m.haveV {
		return
	}
	now := m.now()
	slept := now.Sub(n.read)
	if slept <= newsGap {
		slept = 0
	}
	lanes := map[string]cardAt{}
	for id, c := range n.lanes {
		c.at = c.at.Add(slept)
		if now.Sub(c.at) > newsKept {
			continue
		}
		if s, ok := shown.l.find(id); ok && s.col != mapQueue && s.col != mapMerged {
			c.drawn, c.zoom, c.y = true, shown.zoom, s.y
			c.x, _ = s.focus()
		}
		lanes[id] = c
	}
	for _, it := range m.mapLanes() {
		c, ok := lanes[it.ID]
		if !ok && n.known {
			if n.claimed == nil {
				n.claimed = map[string]bool{}
			}
			n.claimed[it.ID] = true
		}
		c.at = now
		lanes[it.ID] = c
	}
	merges := maps.Clone(n.merges)
	for _, it := range m.mapMergedToday() {
		c, ok := lanes[it.ID]
		if !ok {
			continue // it was merged before the UI was opened, or its ram is over
		}
		delete(lanes, it.ID)
		if !it.Merged {
			continue
		}
		if merges == nil {
			merges = map[string]cardAt{}
		}
		c.at, c.unseen = now, n.away
		merges[it.ID] = c
	}
	if !m.chart.motion.on {
		merges = nil
	}
	n.known, n.read, n.lanes, n.merges = true, now, lanes, merges
}

// playMerges starts the rams of the merges not shown yet, once the map is there to show them on.
func (m *Model) playMerges() {
	mo, now := &m.chart.motion, m.now()
	n := &mo.news
	if len(n.merges) == 0 {
		n.waited = false
		return
	}
	if !m.moving() || m.chart.drag.moved || mo.took > 0 && mo.from.zoom != m.chart.zoom && now.Sub(mo.began) < mo.took {
		n.waited = true
		return
	}
	at := now
	if n.waited {
		at = at.Add(ramWait)
	}
	s, w, rows := m.sceneAtRest(), m.mainWidth(), m.mapRows()
	var ids []string
	for _, c := range s.l.cards { // the pile's are the latest first
		from, ok := n.merges[c.it.ID]
		if ok && c.col == mapMerged && len(ids) < ramMost && (from.unseen || now.Sub(from.at) <= newsKept) {
			ids = append(ids, c.it.ID)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		if c := n.merges[a].at.Compare(n.merges[b].at); c != 0 {
			return c
		}
		if a < b {
			return -1
		}
		return 1
	})
	rams, missed := maps.Clone(mo.rams), maps.Clone(n.missed)
	if rams == nil {
		rams = map[string]ram{}
	}
	if missed == nil {
		missed = map[string]cardAt{}
	}
	for _, id := range ids {
		from := n.merges[id]
		c, _ := s.l.find(id)
		r := ram{at: at, x: s.l.cols[mapYou], y: c.y}
		if from.drawn && from.zoom == s.zoom {
			r.x, r.y = from.x, from.y
		}
		r = r.within(s, c, w, rows)
		rams[id] = r
		x, y := c.x, c.y
		if r.edge {
			x, y = r.toX+c.w, r.toY
		}
		mo.rings = append(slices.Clone(mo.rings), ring{ringMerged, at.Add(ramHits), x, y + c.h/2})
		if n.away {
			from.unseen = true
			missed[id] = from
		}
		at = at.Add(ramApart)
	}
	mo.rams, n.merges, n.missed, n.waited = rams, nil, missed, false
	mo.due = false // not at the pace of the frame that is on its way
}

// within keeps the way of card c on the screen, w by rows cells of the scene s.
func (r ram) within(s mapScene, c mapCard, w, rows int) ram {
	left, right := s.x+1, max(s.x+1, s.x+w-c.w-ramOver-1)
	top, low := s.y, max(s.y, s.y+rows-c.h)
	if min(c.x+c.w, s.x+w)-max(c.x, s.x) < min(ramSeen, c.w) || c.y < top || c.y > low {
		r.edge = true
		r.toX, r.toY = max(left, min(c.x, right)), max(top, min(c.y, low))
		r.x = min(r.x, r.toX-ramRun)
	}
	if r.edge || r.x < left || r.x > right || r.y < top || r.y > low {
		r.x, r.y = max(left, min(r.x, right)), max(top, min(r.y, low))
	}
	return r
}
