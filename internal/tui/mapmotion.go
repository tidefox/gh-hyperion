package tui

import (
	"math"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// Movement on the map (docs/ui-design.md, "Map"). It says something: what moves is at work, and
// what waits for the operator stands still. Nothing here changes what the map holds or where a
// click lands; with motion off, as in every test that does not ask for it, the map is drawn at rest.

const (
	glideZoom   = 200 * time.Millisecond // from one level to another
	glidePan    = 160 * time.Millisecond // to another part of the map
	glideCards  = 700 * time.Millisecond // of a card to where its lane is now
	cheerFor    = 2500 * time.Millisecond
	zoomEvery   = 120 * time.Millisecond // a wheel's or a trackpad's burst is one level
	frameGlide  = 16 * time.Millisecond
	frameWork   = 80 * time.Millisecond
	frameIdle   = 250 * time.Millisecond
	scanCells   = 8 // the lit part of a running card's bar
	lightCells  = 6 // the light that runs along a track
	lightGap    = 14
	starsOneIn  = 240
	cheerSparks = 14
)

// mapMotion is what is in movement on the map.
type mapMotion struct {
	on     bool
	seq    int  // of the frame waited for; an older one is dropped
	due    bool // a frame is on its way
	from   mapScene
	began  time.Time
	took   time.Duration // 0 when nothing glides
	zoomed time.Time     // when the wheel last changed the level
	cheers map[string]time.Time
}

// mapScene is the map as laid out, its level and the cell of it that is first on screen.
type mapScene struct {
	l    mapLayout
	zoom mapZoom
	x, y int
}

type frameMsg int

// mapInFront says whether the map itself is on screen with nothing over it.
func (m Model) mapInFront() bool {
	return m.haveV && m.onMap() && !m.entered() && !m.swapped() && m.overlay() == nil
}

// moving says whether the map is drawn in movement.
func (m Model) moving() bool { return m.chart.motion.on && m.mapInFront() }

// beat counts steps of d on the clock.
func (m Model) beat(d time.Duration) int { return int(m.now().UnixMilli() / d.Milliseconds()) }

// sceneAtRest is the map where it is going, sceneShown where it is on its way there.
func (m Model) sceneAtRest() mapScene {
	return mapScene{m.mapLaid(m.mainWidth()), m.chart.zoom, m.chart.x, m.chart.y}
}

func (m Model) sceneShown() mapScene {
	s, mo := m.sceneAtRest(), m.chart.motion
	if !mo.on || mo.took <= 0 {
		return s
	}
	p := float64(m.now().Sub(mo.began)) / float64(mo.took)
	if p < 0 || p >= 1 {
		return s
	}
	p = 1 - math.Pow(1-p, 3)
	between := func(a, b int) int { return a + int(math.Round(p*float64(b-a))) }
	from := mo.from
	s.x, s.y = between(from.x, s.x), between(from.y, s.y)
	for i := range s.l.cols {
		s.l.cols[i] = between(from.l.cols[i], s.l.cols[i])
	}
	s.l.trunk = between(from.l.trunk, s.l.trunk)
	for i := range s.l.cards {
		c := &s.l.cards[i]
		old, ok := from.l.find(c.it.ID)
		if !ok {
			continue
		}
		if from.zoom == s.zoom {
			c.x, c.y = between(old.x, c.x), between(old.y, c.y)
			continue
		}
		// Between two levels a card is its surface and its title: neither level's text fits it.
		ox, ow := old.focus()
		x, w := c.focus()
		c.x, c.w, c.y, c.h = between(ox, x), between(ow, w), between(old.y, c.y), between(old.h, c.h)
		c.steps, c.rows, c.between = nil, nil, true
	}
	return s
}

// glide starts the movement from what was on screen to what the last message made of it. was is
// where the map stood at rest before that message, shown how it was drawn.
func (m *Model) glide(was, shown mapScene, w, h int) {
	mo := &m.chart.motion
	if !m.moving() {
		mo.took = 0
		return
	}
	is, now := m.sceneAtRest(), m.now()
	if m.chart.drag.moved || w != m.w || h != m.h || was.l.w == 0 {
		mo.took = 0 // the map is under the pointer, or another one
		return
	}
	took := time.Duration(0)
	if was.x != is.x || was.y != is.y {
		took = glidePan
	}
	for _, c := range is.l.cards {
		old, ok := was.l.find(c.it.ID)
		if !ok || was.zoom != is.zoom {
			continue
		}
		if old.x != c.x || old.y != c.y {
			took = glideCards
		}
		if c.col == mapMerged && old.col != mapMerged {
			if mo.cheers == nil {
				mo.cheers = map[string]time.Time{}
			}
			mo.cheers[c.it.ID] = now
		}
	}
	if was.zoom != is.zoom {
		took = glideZoom
	}
	if took > 0 {
		mo.from, mo.began, mo.took = shown, now, took
		mo.due = false // not at the pace of the frame that is on its way
	}
}

// nextFrame asks for the next picture, as soon as what moves needs one.
func (m *Model) nextFrame() tea.Cmd {
	mo := &m.chart.motion
	if mo.due || !m.moving() {
		return nil
	}
	now := m.now()
	for id, at := range mo.cheers {
		if now.Sub(at) > cheerFor {
			delete(mo.cheers, id)
		}
	}
	wait := time.Duration(0)
	if m.v.Foreman.Run.State == view.ForemanRunning {
		wait = frameIdle
	}
	if n, _ := m.lanesAtWork(); n > 0 || len(mo.cheers) > 0 {
		wait = frameWork
	}
	if mo.took > 0 {
		if now.Sub(mo.began) < mo.took {
			wait = frameGlide
		} else {
			mo.took, mo.from = 0, mapScene{}
			wait = frameGlide // the picture at rest
		}
	}
	if wait == 0 {
		return nil
	}
	mo.due = true
	mo.seq++
	seq := mo.seq
	return tea.Tick(wait, func(time.Time) tea.Msg { return frameMsg(seq) })
}

// work is what goes on for an item without the operator.
type work int

const (
	workNone work = iota
	workLane      // its lane is in a turn
	workCI        // its checks run on the forge
)

func (m Model) workOn(it view.Item) work {
	f := m.facts[it.ID]
	switch {
	case it.Status != statusWorking && it.Status != statusInReview, f.parked:
		return workNone
	case f.inTurn, f.latest == verifyingNow:
		return workLane
	case f.pathKnown && f.step == stepCI && !f.failed:
		return workCI
	}
	return workNone
}

// lanesAtWork counts the lanes in a turn and the items whose checks run.
func (m Model) lanesAtWork() (lanes, checks int) {
	for _, l := range m.v.Lanes {
		switch m.workOn(m.viewItem(l.Item)) {
		case workLane:
			lanes++
		case workCI:
			checks++
		}
	}
	return lanes, checks
}

// spinner is the mark of what is at work.
func (m Model) spinner() seg {
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	if m.theme.Glyphs.Name == "plain" {
		frames = []rune(`|/-\`)
	}
	return m.theme.blue(string(frames[m.beat(frameWork)%len(frames)]))
}

// lit is the cell at x of a line from one x to another, along which a light runs.
func (m Model) lit(cell seg, x, from, to int) seg {
	head := from + m.beat(frameWork/2)%max(1, to-from+lightGap)
	switch d := head - x; {
	case d == 0:
		return m.theme.text(cell.s).strong()
	case d > 0 && d < lightCells:
		return m.theme.blue(cell.s).strong()
	}
	return cell
}

// drawLine draws a stretch of a track, with the light on it when run is set.
func (m Model) drawLine(g *grid, x, y, n int, cell seg, run bool) {
	if !run {
		cell.s = strings.Repeat(cell.s, max(0, n))
		g.put(x, y, "", cell)
		return
	}
	for i := range max(0, n) {
		g.put(x+i, y, "", m.lit(cell, x+i, x, x+n))
	}
}

// drawScan draws the bar at the foot of a running card: how far a full verify is by the last
// one's time, else a light that goes to and fro.
func (m Model) drawScan(g *grid, it view.Item, x, y, w int, on Colour) {
	t := m.theme
	mark := "\u2581" // ▁
	if t.Glyphs.Name == "plain" {
		mark = "_"
	}
	share := m.cardState(it).share
	n := min(scanCells, w/2)
	at := m.beat(frameWork/2) % max(1, 2*(w-n))
	if at > w-n {
		at = 2*(w-n) - at
	}
	for i := range w {
		cell := t.border(mark)
		if share >= 0 && float64(i) < share*float64(w) || share < 0 && i >= at && i < at+n {
			cell = t.blue(mark)
		}
		g.put(x+i, y, on, cell)
	}
}

// star says how bright a dot of the ground is now, from 0 at rest to 2. They come and go while the
// foreman runs.
func (m Model) star(x, y int) int {
	h := uint32(x)*2654435761 ^ uint32(y)*2246822519
	h ^= h >> 15
	h *= 2654435761
	h ^= h >> 13
	switch (m.beat(frameIdle) + int(h%starsOneIn)) % starsOneIn {
	case 0, 1, 3, 4:
		return 1
	case 2:
		return 2
	}
	return 0
}

// drawCheers draws the sparks around what was just merged.
func (m Model) drawCheers(g *grid, l mapLayout) {
	t := m.theme
	marks := []string{"\u2726", "\u00b7", "+"} // ✦ ·
	if t.Glyphs.Name == "plain" {
		marks = []string{"*", ".", "+"}
	}
	for id, at := range m.chart.motion.cheers {
		c, ok := l.find(id)
		p := float64(m.now().Sub(at)-glideCards/2) / float64(cheerFor-glideCards/2)
		if !ok || p < 0 || p >= 1 {
			continue
		}
		grown := 1 - (1-p)*(1-p)
		for i := range cheerSparks {
			turn := 2 * math.Pi * (float64(i) + .5) / cheerSparks
			far := grown * (1 + .35*float64(i%3))
			x := float64(c.x) + float64(c.w)/2 + math.Cos(turn)*(float64(c.w)/2+7*far)
			y := float64(c.y) + float64(c.h)/2 + math.Sin(turn)*(float64(c.h)/2+2.5*far)
			spark := []seg{t.green(marks[0]), t.blue(marks[1]), t.text(marks[2])}[i%3]
			if p > .7 {
				spark = t.dim(marks[1])
			}
			g.sprinkle(int(math.Round(x)), int(math.Round(y)), spark.strong())
		}
	}
}
