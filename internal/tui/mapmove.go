package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// Moving the map by hand (docs/ui-design.md, "Map"): with shift and the arrows, or by dragging it.
// A map moved so stays where it was put until another item is chosen or the level changes.

const (
	panX, panY         = 8, 3 // the cells a key moves the map
	overviewW          = 24   // the small map of the whole, in cells
	overviewH          = 5    //
	overviewFrom       = 80   // the least width and height of a map that has room for it
	overviewFromHeight = 20   //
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
	x, y       int
	mapX, mapY int
}

func (c mapState) held() bool { return c.hold.on && c.hold.sel == c.sel && c.hold.zoom == c.zoom }

// panMap moves the screen over the map to x, y, as far as there is map.
func (m *Model) panMap(x, y int) {
	w, h := m.mainWidth(), max(1, m.listHeight()-mapHead)
	l := m.mapLaid(w)
	m.chart.x, m.chart.y = max(0, min(x, l.w-w)), max(0, min(y, l.h-h))
	m.chart.hold = mapHeld{true, m.chart.sel, m.chart.zoom}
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
	return l.w > m.mainWidth() || l.h > max(1, m.listHeight()-mapHead)
}

// fitMap goes to the nearest level at which the whole map is on screen, else the furthest out.
func (m *Model) fitMap() {
	for m.chart.zoom = zoomClose; m.chart.zoom > zoomLines && m.overflows(); m.chart.zoom-- {
	}
	m.chart.hold = mapHeld{}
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
	if m.chart.drag.moved {
		m.panMap(d.mapX+d.x-at.X, d.mapY+d.y-at.Y)
	}
	return nil
}

// drawOverview draws the whole map small in a corner, and the part of it that is on screen, when
// that is not all of it. It keeps off the selected card.
func (m Model) drawOverview(g *grid, l mapLayout) {
	w, h := g.w, g.h-mapHead
	if w < overviewFrom || g.h < overviewFromHeight || l.w <= w && l.h <= h {
		return
	}
	t := m.theme
	mark, ground := "\u25aa", "\u00b7" // ▪ ·
	if t.Glyphs.Name == "plain" {
		mark, ground = "#", "."
	}
	left, top := w-overviewW-1, g.h-overviewH-1
	if c, ok := l.find(m.chart.sel); ok {
		x, cw := c.focus()
		x, y := x-m.chart.x, c.y-m.chart.y+mapHead
		if x < left+overviewW && x+cw > left && y < top+overviewH && y+c.h > top {
			left = 1
		}
	}
	// A cell stands for the part of the map from its first cell to the next one's.
	mapW, mapH := max(l.w, w), max(l.h, h)
	for j := range overviewH {
		for i := range overviewW {
			x0, x1 := i*mapW/overviewW, max((i+1)*mapW/overviewW, i*mapW/overviewW+1)
			y0, y1 := j*mapH/overviewH, max((j+1)*mapH/overviewH, j*mapH/overviewH+1)
			on, s := t.Colours.Panel, t.border(ground)
			if x1 > m.chart.x && x0 < m.chart.x+w && y1 > m.chart.y && y0 < m.chart.y+h {
				on = t.Colours.Selected
			}
			rank := 0
			for _, c := range l.cards {
				if x0 >= c.x+c.w || x1 <= c.x || y0 >= c.y+c.h || y1 <= c.y {
					continue
				}
				n, d := 1, t.dim(mark)
				switch {
				case c.it.Status == view.GroupNeedsYou:
					n, d = 4, t.orange(mark)
				case c.col == mapMerged:
					n, d = 2, t.green(mark)
				case c.col != mapQueue:
					n, d = 3, t.blue(mark)
				}
				if n > rank {
					rank, s = n, d
				}
			}
			g.put(left+i, top+j, on, s)
		}
	}
}

// trackName is a lane's name over its track in w cells. What else there is room for comes after
// it: the number, then the time and the cost, then whether it has news.
func (m Model) trackName(c mapCard, w int) []seg {
	t := m.theme
	mark, news := m.cardMarks(c.it, c.col)
	name := t.bold(shortTitle(clean(c.it.Title)))
	if c.it.Status == view.GroupNeedsYou {
		name = t.orange(name.s).strong()
	}
	out := []seg{mark.strong(), t.text(" "), name}
	for _, s := range []seg{news, t.dim(cardNumber(c.it)), t.dim(m.mapSpent(c.it))} {
		if s.s != "" && segsWidth(out)+2+s.width() <= w {
			out = append(out, t.text(strings.Repeat(" ", 2)), s)
		}
	}
	return t.cutSegs(out, w)
}
