package tui

import (
	"math"
	"slices"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// The map is space, and Hyperion is a ship (docs/ui-design.md, "Movement"). A lane's card flies its
// track on an engine, a merged one rams the pile of today's, and what happens sends a ring through
// the ground's dots. As with all movement, none of it changes what the map holds or where a click
// lands, and what waits for the operator stands still once its ring is gone.

const (
	ramFor    = 1100 * time.Millisecond // of a merged card, from its track to rest in the pile
	ramBack   = 250 * time.Millisecond  // ...of which it draws back this long
	ramHits   = 600 * time.Millisecond  // ...and hits the pile then
	shakeFor  = 200 * time.Millisecond
	ringFor   = 1300 * time.Millisecond
	igniteFor = 1200 * time.Millisecond // a lane just claimed burns longer
	frameRing = 40 * time.Millisecond

	ramDraws  = 3  // the cells it draws back
	ramOver   = 3  // ...and goes too far
	ringReach = 64 // how far a ring gets, in cells
	ringWide  = 5
	flameLong = 4
	puffGap   = 9 // the cells between two puffs behind an engine

	cometEvery = 23 * time.Second
	cometFor   = 1100 * time.Millisecond
	cometTail  = 14

	cruiseEvery = 60 * time.Second
	cruiseFor   = 16 * time.Second
	flybyFor    = 2600 * time.Millisecond
)

// ram is a card on its way from its track into the pile: where it was, and since when. Where the
// pile is off the screen it hits the screen's edge, at toX, toY, and goes on to its place.
type ram struct {
	at       time.Time
	x, y     int
	edge     bool
	toX, toY int
}

type ringKind int

const (
	ringMerged ringKind = iota
	ringClaimed
	ringNeedsYou
	ringBroke
)

// ring is a wave through the ground from a place on the map.
type ring struct {
	kind ringKind
	at   time.Time
	x, y int
}

// happened notes what became of the cards between two layouts of one level, and says whether that
// is something to see.
func (mo *mapMotion) happened(was, is mapLayout, now time.Time) bool {
	any := false
	wave := func(k ringKind, at time.Time, x, y int) {
		mo.rings, any = append(mo.rings, ring{k, at, x, y}), true
	}
	for _, c := range is.cards {
		if c.col == mapMerged || c.col == mapQueue { // a merge is playMerges'
			continue
		}
		old, ok := was.find(c.it.ID)
		x, w := c.focus()
		midX, midY := x+w/2, c.y+c.h/2
		switch {
		case ok && old.col == mapQueue, !ok && mo.news.claimed[c.it.ID]:
			if !ok { // it was on no View as Ready
				old = mapCard{x: c.x, y: c.y, h: c.h}
			}
			if mo.lit == nil {
				mo.lit = map[string]time.Time{}
			}
			mo.lit[c.it.ID] = now
			wave(ringClaimed, now, old.x+old.w, old.y+old.h/2)
		case !ok:
		case c.it.Status == view.GroupNeedsYou && old.it.Status != view.GroupNeedsYou:
			wave(ringNeedsYou, now, midX, midY)
		case c.broke && !old.broke:
			wave(ringBroke, now, midX, midY)
		}
	}
	return any
}

// settle forgets what is over, and says how soon what is not wants its next picture; 0 is not at all.
func (mo *mapMotion) settle(now time.Time) time.Duration {
	wait := time.Duration(0)
	for id, r := range mo.rams {
		switch d := now.Sub(r.at); {
		case d > max(cheerFor, ramHits+flybyFor):
			delete(mo.rams, id)
		case d <= ramFor+frameGlide:
			wait = frameGlide
		case wait == 0:
			wait = frameWork
		}
	}
	for id, at := range mo.lit {
		if now.Sub(at) > igniteFor {
			delete(mo.lit, id)
		}
	}
	kept := mo.rings[:0:0]
	for _, r := range mo.rings {
		if now.Sub(r.at) < ringFor {
			kept = append(kept, r)
		}
	}
	mo.rings = kept
	if len(kept) > 0 && wait != frameGlide {
		wait = frameRing
	}
	return wait
}

// bounce goes from 0 to 1 as u does, past it and back, less each time.
func bounce(u float64) float64 {
	if u <= 0 {
		return 0
	}
	if u >= 1 {
		return 1
	}
	return 1 - math.Exp(-5*u)*math.Cos(3*math.Pi*u)
}

// ramming moves the cards that are on their way into the pile, and the pile when they hit it.
func (mo mapMotion) ramming(s *mapScene, now time.Time) {
	shake, rest := false, slices.Clone(s.l.cards)
	for i := range s.l.cards {
		c := &s.l.cards[i]
		r, ok := mo.rams[c.it.ID]
		d := now.Sub(r.at)
		if !ok || c.col != mapMerged || d >= ramFor {
			continue
		}
		d = max(d, 0) // one that is yet to start stands on its track
		hit := bounce(float64(d-ramHits) / float64(ramFor-ramHits))
		// The pile stands where it was until it is hit: without the line this card takes in it.
		room := 0
		for _, o := range rest {
			if d := o.y - rest[i].y; o.col == mapMerged && d > 0 && (room == 0 || d < room) {
				room = d
			}
		}
		for j := range s.l.cards {
			o := &s.l.cards[j]
			if other, on := mo.rams[o.it.ID]; o.col != mapMerged || j <= i || on && now.Sub(other.at) < ramFor {
				continue
			}
			o.y -= int(math.Round((1 - hit) * float64(room)))
			if d > ramHits {
				o.x += int(math.Round(2 * math.Abs(1-hit)))
			}
		}
		x, y := float64(c.x), float64(c.y)
		if r.edge {
			x, y = float64(r.toX), float64(r.toY)
		}
		switch {
		case d < ramBack:
			back := math.Sin(float64(d) / float64(ramBack) * math.Pi / 2)
			x, y = float64(r.x)-ramDraws*back, float64(r.y)
		case d < ramHits:
			q := float64(d-ramBack) / float64(ramHits-ramBack)
			x = float64(r.x) - ramDraws + q*q*(x+ramOver-float64(r.x)+ramDraws)
			y = float64(r.y) + q*(y-float64(r.y))
		default:
			x += (float64(c.x)-x)*hit + ramOver*(1-hit)
			y += (float64(c.y) - y) * hit
		}
		c.x, c.y, c.rams = int(math.Round(x)), int(math.Round(y)), d < ramHits
		shake = shake || d >= ramHits && d < ramHits+shakeFor
	}
	if shake {
		s.x += 1 - 2*int(now.UnixMilli()/50%2)
	}
}

// hash scatters two numbers.
func hash(x, y int) uint32 {
	h := uint32(x)*2654435761 ^ uint32(y)*2246822519
	h ^= h >> 15
	h *= 2654435761
	return h ^ h>>13
}

// space is what the ground shows at one moment, worked out once a picture. Its places are the map's.
type space struct {
	t     Theme
	rings []spaceRing
	warp  int  // the cells a dot is drawn out over, 0 at rest
	tall  bool // ...downwards
	stars bool
	beat  int
	ship  *spaceShip
}

type spaceRing struct {
	x, y, r float64
	edge    seg
	fades   bool
}

func (m Model) spaceNow(s mapScene, rows int) space {
	t, mo, now := m.theme, m.chart.motion, m.now()
	sp := space{t: t, stars: m.v.Foreman.Run.State == view.ForemanRunning, beat: m.beat(frameIdle)}
	for _, r := range mo.rings {
		p := float64(now.Sub(r.at)) / float64(ringFor)
		if p < 0 || p >= 1 {
			continue
		}
		edge := t.green("")
		switch r.kind {
		case ringClaimed:
			edge = t.blue("")
		case ringNeedsYou:
			edge = t.orange("")
		case ringBroke:
			edge = t.red("")
		}
		sp.rings = append(sp.rings, spaceRing{float64(r.x), float64(r.y), ringReach * (1 - (1-p)*(1-p)), edge, p > .6})
	}
	if p := float64(now.Sub(mo.began)) / float64(max(1, mo.took)); mo.took > 0 && p >= 0 && p < 1 {
		rest := m.sceneAtRest()
		dx, dy := math.Abs(float64(rest.x-mo.from.x)), math.Abs(float64(rest.y-mo.from.y))
		far := max(dx, 2*dy)
		if mo.from.zoom != rest.zoom {
			far, dx = max(far, 24), max(dx, 2*dy) // all of it comes nearer
		}
		if far >= 6 {
			sp.warp, sp.tall = 1+min(dotsX-2, int((1-p)*far/8)), 2*dy > dx
		}
	}
	sp.ship = m.shipNow(s, rows)
	return sp
}

// dot is what the ground has at a place of its lattice.
func (sp space) dot(x, y int) seg {
	t, plain := sp.t, sp.t.Glyphs.Name == "plain"
	mark := func(s seg, nerd, ascii string) seg {
		if s.s = nerd; plain {
			s.s = ascii
		}
		return s
	}
	if n := sp.ship.at(x, y); n > 0 {
		if n == 1 { // its tail
			return mark(t.dim(""), "\u2022", "o") // •
		}
		return mark(t.blue(""), "\u25cf", "O").strong() // ●
	}
	for _, r := range sp.rings {
		d := math.Hypot(float64(x)-r.x, 2*(float64(y)-r.y)) // a line is about two cells high
		switch d = r.r - d; {
		case d < 0 || d > 2*ringWide:
		case d <= ringWide && !r.fades:
			return mark(r.edge, "\u25cf", "O").strong()
		default:
			return mark(r.edge, "\u2022", "o")
		}
	}
	if sp.warp > 0 {
		if sp.tall {
			return mark(t.border(""), "\u2502", "|") // │
		}
		return mark(t.border(""), strings.Repeat("\u2500", sp.warp), strings.Repeat("-", sp.warp)) // ─
	}
	if sp.stars {
		switch (sp.beat + int(hash(x, y)%starsOneIn)) % starsOneIn {
		case 0, 1, 3, 4:
			return mark(t.blue(""), "\u00b7", ".")
		case 2:
			return mark(t.second(""), "\u2022", ".")
		}
	}
	return mark(t.dim(""), "\u00b7", ".") // ·
}

// Hyperion, as the ground's dots show it: each mark is one of them.
var hyperionShape = []string{
	"###...........",
	".#####........",
	"..#########...",
	"##############",
	"..#########...",
	".#####........",
	"###...........",
}

const shipTail = 5 // the dots its engine reaches at most

// spaceShip is Hyperion on the ground: the lattice place of its first mark.
type spaceShip struct{ x, y, beat int }

// at is what the ship lights at a place of the map: 2 for its hull, 1 for its tail, else 0.
func (s *spaceShip) at(x, y int) int {
	if s == nil {
		return 0
	}
	i, j := floorDiv(x, dotsX)-s.x, floorDiv(y, dotsY)-s.y
	if j < 0 || j >= len(hyperionShape) || i >= len(hyperionShape[0]) {
		return 0
	}
	if i >= 0 {
		if hyperionShape[j][i] == '#' {
			return 2
		}
		return 0
	}
	if (j == 2 || j == 3 || j == 4) && -i <= 1+int(hash(s.beat, j)%shipTail) {
		return 1
	}
	return 0
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

// shipNow is where Hyperion is: it flies by after a merge, and cruises now and then while the
// foreman runs and no lane works. It keeps under the cards where there is room.
func (m Model) shipNow(s mapScene, rows int) *spaceShip {
	p, now := -1.0, m.now()
	for _, r := range m.chart.motion.rams {
		if q := float64(now.Sub(r.at)-ramHits) / float64(flybyFor); q >= 0 && q < 1 {
			p = max(p, q)
		}
	}
	if p < 0 {
		if q, ok := m.cruising(); ok {
			p = q
		}
	}
	if p < 0 {
		return nil
	}
	high := len(hyperionShape) * dotsY
	top := s.y + max(0, (rows-high)/2)
	if low := s.l.h + 2; low >= s.y && low+high <= s.y+rows {
		top = low + (s.y+rows-low-high)/2
	}
	from, to := floorDiv(s.x, dotsX)-len(hyperionShape[0]), floorDiv(s.x+m.mainWidth(), dotsX)+shipTail
	return &spaceShip{from + int(math.Round(p*float64(to-from))), floorDiv(top, dotsY), m.beat(frameWork)}
}

// cruising is how far Hyperion is on a cruise, and whether it is on one.
func (m Model) cruising() (float64, bool) {
	if m.v.Foreman.Run.State != view.ForemanRunning {
		return 0, false
	}
	if n, c := m.lanesAtWork(); n+c > 0 {
		return 0, false
	}
	d := time.Duration(m.now().UnixMilli()%cruiseEvery.Milliseconds()) * time.Millisecond
	return float64(d) / float64(cruiseFor), d < cruiseFor
}

// comet is how far a comet is on its way, and which one it is.
func (m Model) comet() (p float64, which int, on bool) {
	if m.v.Foreman.Run.State != view.ForemanRunning {
		return 0, 0, false
	}
	ms := m.now().UnixMilli()
	d := time.Duration(ms%cometEvery.Milliseconds()) * time.Millisecond
	return float64(d) / float64(cometFor), int(ms / cometEvery.Milliseconds()), d < cometFor
}

// drawComet draws it over the ground of the screen, which starts at x, y of the map, before
// anything else is.
func (m Model) drawComet(g *grid, x, y int) {
	p, n, on := m.comet()
	t := m.theme
	if !on || t.Colours.Dim == "" {
		return
	}
	h := hash(n, 7)
	rows := g.end - g.top
	from, slope := int(h%uint32(max(1, g.w/2))), .12+float64(h>>8%8)/50
	head := p * float64(g.w/2+cometTail)
	for i := range cometTail {
		d := head - float64(i)
		if d < 0 {
			break
		}
		s := t.dim("\u2500") // ─
		switch {
		case i == 0:
			s = t.text("\u2726").strong() // ✦
		case i < 5:
			s = t.blue("\u2501") // ━
		}
		if t.Glyphs.Name == "plain" {
			if s.s = "-"; i == 0 {
				s.s = "*"
			}
		}
		g.sprinkle(x+from+int(d), y+int(h>>16%uint32(max(1, rows/2)))+int(d*slope), s)
	}
}

// drawEngine draws what drives a working lane's card: the flame at its back, and puffs that drift
// off along the track from from. A lane just claimed burns longer.
func (m Model) drawEngine(g *grid, c mapCard, from, y int) {
	t := m.theme
	beat := m.beat(frameWork)
	id := int(hash(len(c.it.ID), int(c.it.ID[len(c.it.ID)-1])))
	long := 2 + int(hash(beat, id)%(flameLong-1))
	if at, ok := m.chart.motion.lit[c.it.ID]; ok {
		if left := 1 - float64(m.now().Sub(at))/float64(igniteFor); left > 0 {
			long += int(math.Ceil(10 * left))
		}
	}
	marks, puff := []string{"\u2593", "\u2592", "\u2591"}, "\u2022" // ▓▒░ •
	if t.Glyphs.Name == "plain" {
		marks, puff = []string{"#", "=", "-"}, "o"
	}
	for x := c.x - long - 1; x >= from; x-- {
		if (c.x-x-beat)%puffGap == 0 {
			g.put(x, y, "", t.blue(puff))
		}
	}
	for i := range long {
		x := c.x - 1 - i
		if x < from {
			break
		}
		s := t.blue(marks[min(len(marks)-1, i*len(marks)/long)])
		if i == 0 {
			s = t.text(s.s)
		}
		g.put(x, y, "", s.strong())
	}
	if beat%2 == 0 && c.x-1 >= from {
		for _, dy := range []int{-1, 1} {
			g.sprinkle(c.x-1, y+dy, t.blue(marks[len(marks)-1]))
		}
	}
}

// drawTrail draws what a ramming card leaves behind it.
func (m Model) drawTrail(g *grid, c mapCard) {
	r, ok := m.chart.motion.rams[c.it.ID]
	if !ok || !c.rams || m.now().Sub(r.at) < ramBack {
		return
	}
	t := m.theme
	mark := "\u2501" // ━
	if t.Glyphs.Name == "plain" {
		mark = "="
	}
	for i := range min(c.x-r.x, 28) {
		for y := range c.h {
			if hash(i/3+c.x, y)%3 == 0 {
				continue
			}
			s := t.dim(mark)
			if i < 9 {
				s = t.green(mark)
			}
			g.sprinkle(c.x-1-i, c.y+y, s)
		}
	}
}

// drawHull draws the outline of a ramming card, whose ground is the map's: the cards it hits have
// a surface, or nothing around them. Without empty lines around its text it has only its sides.
func (m Model) drawHull(g *grid, c mapCard, pad int) {
	t := m.theme
	box := []string{"\u250f", "\u2501", "\u2513", "\u2503", "\u2517", "\u251b"} // ┏━┓┃┗┛
	if t.Glyphs.Name == "plain" {
		box = []string{"+", "=", "+", "|", "+", "+"}
	}
	put := func(x, y int, s string) { g.put(x, y, t.Colours.Background, t.green(s).strong()) }
	for y := range c.h {
		put(c.x, c.y+y, box[3])
		put(c.x+c.w-1, c.y+y, box[3])
	}
	if pad > 0 {
		side := strings.Repeat(box[1], c.w-2)
		put(c.x, c.y, box[0]+side+box[2])
		put(c.x, c.y+c.h-1, box[4]+side+box[5])
	}
}
