package tui

import (
	"fmt"
	"math"
)

// minContrast is the WCAG contrast every text colour reaches on each surface it is drawn on.
const minContrast = 4.5

// rgb is an sRGB colour, 8 bits a channel.
type rgb struct{ r, g, b uint8 }

var (
	black = rgb{}
	white = rgb{255, 255, 255}
)

func (c rgb) hex() Colour {
	return Colour(fmt.Sprintf("#%02x%02x%02x", c.r, c.g, c.b))
}

// linear is one sRGB channel as linear light, 0 to 1.
func linear(v uint8) float64 {
	f := float64(v) / 255
	if f <= 0.04045 {
		return f / 12.92
	}
	return math.Pow((f+0.055)/1.055, 2.4)
}

// encode is the inverse of linear, clipped to the range of a channel.
func encode(f float64) uint8 {
	if f <= 0.0031308 {
		f *= 12.92
	} else {
		f = 1.055*math.Pow(f, 1/2.4) - 0.055
	}
	return uint8(math.Round(255 * max(0, min(f, 1))))
}

func luminance(c rgb) float64 {
	return 0.2126*linear(c.r) + 0.7152*linear(c.g) + 0.0722*linear(c.b)
}

// contrast is the WCAG contrast ratio of two colours, 1 to 21.
func contrast(a, b rgb) float64 {
	x, y := luminance(a), luminance(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// mix is a with the share t (0 to 1) of b in it.
func mix(a, b rgb, t float64) rgb {
	f := func(x, y uint8) uint8 { return uint8(math.Round(float64(x)*(1-t) + float64(y)*t)) }
	return rgb{f(a.r, b.r), f(a.g, b.g), f(a.b, b.b)}
}

func oklab(c rgb) (l, a, b float64) {
	r, g, bl := linear(c.r), linear(c.g), linear(c.b)
	x := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*bl)
	y := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*bl)
	z := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*bl)
	return 0.2104542553*x + 0.7936177850*y - 0.0040720468*z,
		1.9779984951*x - 2.4285922050*y + 0.4505937099*z,
		0.0259040371*x + 0.7827717662*y - 0.8086757660*z
}

func fromOklab(l, a, b float64) rgb {
	cube := func(v float64) float64 { return v * v * v }
	x := cube(l + 0.3963377774*a + 0.2158037573*b)
	y := cube(l - 0.1055613458*a - 0.0638541728*b)
	z := cube(l - 0.0894841775*a - 1.2914855480*b)
	return rgb{
		encode(4.0767416621*x - 3.3077115913*y + 0.2309699292*z),
		encode(-1.2684380046*x + 2.6097574011*y - 0.3413193965*z),
		encode(-0.0041960863*x - 0.7034186147*y + 1.7076147010*z),
	}
}

// halfOklab is the colour half way from a to b in OKLab.
func halfOklab(a, b rgb) rgb { return mixOklab(a, b, 0.5) }

// mixOklab is the colour the share t (0 to 1) of the way from a to b in OKLab.
func mixOklab(a, b rgb, t float64) rgb {
	l1, a1, b1 := oklab(a)
	l2, a2, b2 := oklab(b)
	at := func(x, y float64) float64 { return x*(1-t) + y*t }
	return fromOklab(at(l1, l2), at(a1, a2), at(b1, b2))
}

// towards moves c in small steps to end until ok holds, and returns end if it never does.
func towards(c, end rgb, ok func(rgb) bool) rgb {
	for i := 0; i < 100; i++ {
		if m := mix(c, end, float64(i)/100); ok(m) {
			return m
		}
	}
	return end
}

// termColours is what the terminal reports: its background, its foreground and ANSI colours
// 1 to 6 (ansi[0] is unused).
type termColours struct {
	bg, fg rgb
	ansi   [7]rgb
}

// derive mixes the design's colours from the terminal's (docs/ui-design.md, "Colour"). The
// shares of each mix follow Tidefox Blue's surfaces, which are far enough apart to be told apart
// on any screen (surfaces_test.go). A surface is kept far enough from white
// (on a dark background) or black (on a light one) for text to reach minContrast on it, and a
// text colour that does not is moved towards that end until it does on all its surfaces.
func derive(t termColours) Palette {
	bg := t.bg
	end, other := white, black
	if contrast(black, bg) > contrast(white, bg) {
		end, other = black, white
	}
	// apart is the contrast with the background that a colour is mixed on to, up to twice its
	// share: the same share shows less on a light background than on a dark one.
	mixed := func(c rgb, share, apart float64) rgb {
		s := share
		for s < 2*share && contrast(mix(bg, c, s), bg) < apart {
			s += 0.005
		}
		return mix(bg, c, s)
	}
	surface := func(c rgb, share, apart float64) rgb {
		return towards(mixed(c, share, apart), other, func(s rgb) bool { return contrast(end, s) >= minContrast })
	}
	red, green, yellow, blue, magenta, cyan := t.ansi[1], t.ansi[2], t.ansi[3], t.ansi[4], t.ansi[5], t.ansi[6]
	orange := halfOklab(red, yellow)
	violet := mixOklab(magenta, blue, 0.35) // many a magenta is a pink, too near to red and orange

	panel := surface(t.fg, 0.07, 1.16)
	raised := surface(t.fg, 0.14, 1.42)
	selected := surface(blue, 0.26, 1.45)
	needsYou := surface(orange, 0.24, 1.42)
	added := surface(green, 0.20, 1.3)
	removed := surface(red, 0.18, 1.2)

	plain := []rgb{bg, panel, raised, selected}
	text := func(c rgb, extra ...rgb) Colour {
		on := append(append([]rgb(nil), plain...), extra...)
		return towards(c, end, func(f rgb) bool {
			for _, s := range on {
				if contrast(f, s) < minContrast {
					return false
				}
			}
			return true
		}).hex()
	}
	// The pairs here are the ones drawnOn lists.
	return Palette{
		Background: bg.hex(), Panel: panel.hex(), Raised: raised.hex(), Selected: selected.hex(),
		NeedsYouSurface: needsYou.hex(), Added: added.hex(), Removed: removed.hex(),
		Border:    mixed(t.fg, 0.32, 2.2).hex(),
		Text:      text(t.fg, needsYou, added, removed),
		Secondary: text(mix(t.fg, bg, 0.11), needsYou, added, removed),
		Dim:       text(mix(t.fg, bg, 0.41), needsYou),
		Blue:      text(blue),
		Orange:    text(orange, needsYou),
		Green:     text(green, needsYou, added),
		Red:       text(red, needsYou, removed),
		Local:     text(cyan, needsYou),
		Cloud:     text(violet, needsYou),
	}
}
