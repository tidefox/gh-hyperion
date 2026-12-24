package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Moving the map by hand (docs/ui-design.md, "Map"): with shift and the arrows, by dragging it, or on
// the small map. A map moved so stays where it was put until another item is chosen, and it may be
// put past its own edges: a part of it stays on screen.

const (
	panX, panY         = 8, 3  // the cells a key moves the map
	overviewW          = 24    // the small map of the whole, in cells
	overviewH          = 5     //
	overviewFrom       = 80    // the least width and height of a map that has room for it
	overviewFromHeight = 20    //
	keepX, keepY       = 24, 4 // the cells of the map that stay on screen
)

// mapHeld is where the operator put the map, and for which selection and level.
type mapHeld struct {
	on   bool
	sel  string
	zoom mapZoom
}

// mapDrag is a press of the button on the map: where it was, and where the map stood then.
type mapDrag struct {
	on, moved  bool
	open       bool // the press was on the selected card: letting go there opens it
	small      bool // it was on the small map
	x, y       int
	mapX, mapY int
}

func (c mapState) held() bool { return c.hold.on && c.hold.sel == c.sel && c.hold.zoom == c.zoom }

// within is the place nearest to x, y from which a screen of w by h still shows a part of the map.
func (l mapLayout) within(x, y, w, h int) (int, int) {
	kx, ky := min(keepX, w/2, l.w), min(keepY, h/2, l.h)
	return max(kx-w, min(x, l.w-kx)), max(ky-h, min(y, l.h-ky))
}

// panMap moves the screen over the map to x, y.
func (m *Model) panMap(x, y int) {
	w := m.mainWidth()
	m.chart.x, m.chart.y = m.mapLaid(w).within(x, y, w, m.mapRows())
	m.chart.free, m.chart.hold = true, mapHeld{true, m.chart.sel, m.chart.zoom}
}

func (m *Model) panKey(key string) {
	x, y := m.chart.x, m.chart.y
	switch key {
	case "shift+left", "H":
		x -= panX
	case "shift+right", "L":
		x += panX
	case "shift+up", "K":
		y -= panY
	case "shift+down", "J":
		y += panY
	}
	m.panMap(x, y)
}

// overflows says whether the map is larger than the screen it is on.
func (m Model) overflows() bool {
	l := m.mapLaid(m.mainWidth())
	return l.w > m.mainWidth() || l.h > m.mapRows()
}

// fitMap goes to the nearest level at which the whole map is on screen, else the furthest out.
func (m *Model) fitMap() {
	for m.chart.zoom = zoomClose; m.chart.zoom > zoomLines && m.overflows(); m.chart.zoom-- {
	}
	m.chart.free, m.chart.hold = false, mapHeld{}
	m.reveal()
}

// dragMap follows the pointer while the button is down, and ends when it is let go.
func (m *Model) dragMap(msg tea.MouseMsg) tea.Cmd {
	d, at := m.chart.drag, msg.Mouse()
	if !d.on {
		return nil
	}
	if _, up := msg.(tea.MouseReleaseMsg); up {
		m.chart.drag = mapDrag{}
		if d.open && !d.moved && m.focused() == (mapView{}) {
			return m.openMapped()
		}
		return nil
	}
	if at.Button != tea.MouseLeft || m.focused() != (mapView{}) {
		m.chart.drag = mapDrag{}
		return nil
	}
	if at.X != d.x || at.Y != d.y {
		m.chart.drag.moved = true
	}
	if d.small {
		if o, ok := m.overviewOf(m.mapLaid(m.mainWidth())); ok {
			m.overviewTo(o, at.X, at.Y-bodyTop-mapHead)
		}
		return nil
	}
	if m.chart.drag.moved {
		m.panMap(d.mapX+d.x-at.X, d.mapY+d.y-at.Y)
	}
	return nil
}

// smallMap is where the small map is: its first cell on screen, counted from the map's first line, and the
// part of the map it stands for, which holds what is on screen.
type smallMap struct {
	left, top  int
	x, y, w, h int
}

func (o smallMap) holds(x, y int) bool {
	return x >= o.left && x < o.left+overviewW && y >= o.top && y < o.top+overviewH
}

// overviewOf is where the small map is. There is none on a small screen, nor where all of the map is
// on screen. It keeps off the selected card.
func (m Model) overviewOf(l mapLayout) (smallMap, bool) {
	w, h, x, y := m.mainWidth(), m.mapRows(), m.chart.x, m.chart.y
	if w < overviewFrom || m.listHeight() < overviewFromHeight || x <= 0 && y <= 0 && x+w >= l.w && y+h >= l.h {
		return smallMap{}, false
	}
	o := smallMap{left: w - overviewW - 1, top: h - overviewH - 1, x: min(0, x), y: min(0, y)}
	o.w, o.h = max(l.w, x+w)-o.x, max(l.h, y+h)-o.y
	if c, ok := l.find(m.chart.sel); ok {
		cx, cw := c.focus()
		if cx, cy := cx-x, c.y-y; cx < o.left+overviewW && cx+cw > o.left && cy < o.top+overviewH && cy+c.h > o.top {
			o.left = 1
		}
	}
	return o, true
}

// overviewTo puts what the small map has at x, y in the middle of the screen.
func (m *Model) overviewTo(o smallMap, x, y int) {
	m.panMap(o.x+(2*(x-o.left)+1)*o.w/(2*overviewW)-m.mainWidth()/2, o.y+(2*(y-o.top)+1)*o.h/(2*overviewH)-m.mapRows()/2)
}

// drawOverview draws the whole map small in a corner, and the part of it that is on screen, from
// x, y on.
func (m Model) drawOverview(g *grid, l mapLayout, x, y int) {
	o, ok := m.overviewOf(m.mapLaid(g.w))
	if !ok {
		return
	}
	t, w, h := m.theme, g.w, m.mapRows()
	mark, ground := "\u25aa", "\u00b7" // ▪ ·
	if t.Glyphs.Name == "plain" {
		mark, ground = "#", "."
	}
	for j := range overviewH {
		for i := range overviewW {
			// A cell stands for the part of the map from its first cell to the next one's.
			x0, x1 := o.x+i*o.w/overviewW, o.x+max((i+1)*o.w/overviewW, i*o.w/overviewW+1)
			y0, y1 := o.y+j*o.h/overviewH, o.y+max((j+1)*o.h/overviewH, j*o.h/overviewH+1)
			on, s := t.Colours.Panel, t.border(ground)
			if x1 > x && x0 < x+w && y1 > y && y0 < y+h {
				on = t.Colours.Selected
			}
			rank := 0
			for _, c := range l.cards {
				if x0 >= c.x+c.w || x1 <= c.x || y0 >= c.y+c.h || y1 <= c.y {
					continue
				}
				n, d := 1, t.dim(mark)
				switch {
				case m.needOf(c.it) == needBlocked:
					n, d = 5, t.orange(mark).strong()
				case m.needOf(c.it) == needReview:
					n, d = 4, t.orange(mark)
				case c.col == mapMerged:
					n, d = 2, t.green(mark)
				case c.col != mapQueue:
					n, d = 3, t.ran(m.checkedAt(c.it), mark)
				}
				if n > rank {
					rank, s = n, d
				}
			}
			g.put(o.left+i, mapHead+o.top+j, on, s)
		}
	}
}

// trackName is a lane's name over its track in w cells. What else there is room for comes after
// it: the number, then the time and the cost, then whether it has news.
func (m Model) trackName(c mapCard, w int) []seg {
	t := m.theme
	mark, news := m.cardMarks(c.it, c.col)
	name := t.bold(shortTitle(clean(c.it.Title)))
	if n := m.needOf(c.it); n != needNone {
		name = t.orange(name.s).strong()
	}
	out := []seg{mark.strong(), t.text(" "), name}
	for _, s := range []seg{news, t.second(cardNumber(c.it)).strong(), t.dim(m.mapSpent(c.it))} {
		if s.s != "" && segsWidth(out)+2+s.width() <= w {
			out = append(out, t.text(strings.Repeat(" ", 2)), s)
		}
	}
	// The least it says of the crew is the model: a harness alone tells lanes apart too rarely.
	if who := m.crewOf(c.it); who.model != "" {
		if s := who.segs(t, w-segsWidth(out)-2); s != nil {
			out = append(append(out, t.text("  ")), s...)
		}
	}
	return t.cutSegs(out, w)
}
