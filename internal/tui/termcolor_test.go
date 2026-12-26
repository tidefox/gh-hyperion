package tui

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/charmbracelet/colorprofile"
)

const fullAnswer = "\x1b]10;rgb:cccc/cccc/cccc\x07\x1b]11;rgb:1010/1212/1616\x1b\\" +
	"\x1b]4;1;rgb:ff/00/00\x07\x1b]4;2;rgb:00/ff/00\x07\x1b]4;3;rgb:ff/ff/00\x07" +
	"\x1b]4;4;rgb:00/00/ff\x07\x1b]4;5;#ff00ff\x07\x1b]4;6;rgb:0000/ffff/ffff\x07\x1b[?62;22c"

// fakeTerm is an input the test types into; chunks arrive in the order sent.
func fakeTerm(t *testing.T) (*termInput, func(string)) {
	t.Helper()
	r, w := io.Pipe()
	queue := make(chan string, 16)
	go func() {
		for s := range queue {
			_, _ = w.Write([]byte(s))
		}
		w.Close()
	}()
	t.Cleanup(func() { close(queue) })
	return newTermInput(r), func(s string) { queue <- s }
}

// keys reads what reaches the UI until want bytes have come.
func keys(t *testing.T, in *termInput, want int) string {
	t.Helper()
	var got []byte
	buf := make([]byte, 256)
	for len(got) < want {
		n, err := in.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, buf[:n]...)
	}
	return string(got)
}

// answering is the terminal's output side: it sends its answer when asked.
type answering struct {
	send   func(string)
	answer string
}

func (a answering) Write(p []byte) (int, error) {
	if a.answer != "" {
		a.send(a.answer)
	}
	return len(p), nil
}

func TestAskReadsTheAnswerAndKeepsTypedKeys(t *testing.T) {
	in, send := fakeTerm(t)
	c, ok := in.ask(answering{send, "j" + fullAnswer + "k"}, 5*time.Second)
	if !ok {
		t.Fatal("no answer")
	}
	if c.bg != (rgb{16, 18, 22}) || c.fg != (rgb{204, 204, 204}) || c.ansi[5] != (rgb{255, 0, 255}) || c.ansi[6] != (rgb{0, 255, 255}) {
		t.Errorf("got %+v", c)
	}
	if got := keys(t, in, 2); got != "jk" {
		t.Errorf("keys %q, want jk", got)
	}
}

func TestAskGivesUp(t *testing.T) {
	for name, answer := range map[string]string{
		"nothing":  "",
		"partial":  "\x1b]10;rgb:cccc/cccc/cccc\x07\x1b]11;rgb:10",
		"DA1 only": "\x1b[?62c",
	} {
		// In a bubble the clock moves only when every goroutine waits, so what passes on it
		// is what ask waited, however late the machine runs one.
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				in, send := fakeTerm(t)
				start := time.Now()
				if _, ok := in.ask(answering{send, answer}, colourTimeout); ok {
					t.Error("an answer")
				}
				if d := time.Since(start); d > colourTimeout {
					t.Errorf("waited %v", d)
				}
			})
		})
	}
}

func TestLateAndPartialRepliesAreNotKeys(t *testing.T) {
	for name, chunks := range map[string][]string{
		"late":                  {fullAnswer},
		"cut inside":            {"\x1b]11;rgb:10", "10/1212/1616\x07"},
		"cut after ESC":         {"\x1b", "]11;rgb:1010/1212/1616\x07"},
		"cut in the number":     {"\x1b]1", "1;rgb:1010/1212/1616\x07"},
		"cut in the terminator": {"\x1b]11;rgb:1010/1212/1616\x1b", "\\"},
		"cut in DA1":            {"\x1b[?6", "2;22c"},
		"never finished":        {"\x1b]11;rgb:10"},
		"cut short by the next": {"\x1b]11;rgb:10\x1b[?62c"},
	} {
		// In a bubble the clock moves only when every goroutine waits, so the chunks arrive
		// within their grace however late the machine runs one.
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				in, send := fakeTerm(t)
				typed := make(chan struct{})
				go func() {
					defer close(typed)
					for _, c := range chunks {
						send(c)
						time.Sleep(10 * time.Millisecond)
					}
					if name == "never finished" {
						time.Sleep(replyGrace + 200*time.Millisecond)
					}
					send("q")
				}()
				if got := keys(t, in, 1); got != "q" {
					t.Errorf("the UI read %q, want q", got)
				}
				<-typed
			})
		})
	}
}

func TestKeysThatLookLikeRepliesPass(t *testing.T) {
	for _, k := range []string{"\x1b", "\x1b]", "\x1b[", "\x1b[A", "\x1b[<0;1;1M", "\x1b]x", "hello"} {
		in, send := fakeTerm(t)
		send(k)
		if got := keys(t, in, len(k)); got != k {
			t.Errorf("sent %q, read %q", k, got)
		}
	}
}

// Bubbletea cannot interrupt a read of an input that is not a file; quitting must not wait
// for one.
func TestRunQuitsReadingThroughTheFilter(t *testing.T) {
	in, send := fakeTerm(t)
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), Options{}, in, io.Discard) }()
	send(fullAnswer + "q")
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("q did not quit")
	}
}

func TestSettleTheme(t *testing.T) {
	env := func(noColor string) func(string) string {
		return func(k string) string {
			return map[string]string{"TERM": "xterm-256color", "NO_COLOR": noColor}[k]
		}
	}
	auto := NewTheme(PlainGlyphs())
	auto.Auto = true

	const profile = colorprofile.TrueColor
	in, send := fakeTerm(t)
	if got := settleTheme(auto, in, answering{send, fullAnswer}, env(""), profile); got.Colours.Background != "#101216" {
		t.Errorf("answered: %+v", got.Colours)
	}
	in, send = fakeTerm(t)
	if got := settleTheme(auto, in, answering{send, ""}, env(""), profile); got.Colours != ansiPalette() {
		t.Errorf("no answer: %+v", got.Colours)
	}

	named, err := NamedTheme("tidefox-blue", PlainGlyphs())
	if err != nil {
		t.Fatal(err)
	}
	for name, th := range map[string]Theme{"auto": auto, "named": named} {
		got := settleTheme(th, nil, io.Discard, env("1"), profile)
		fg, bg := themeColours(got)
		if len(fg)+len(bg) != 0 || got.Paint || got.Colours != (Palette{}) {
			t.Errorf("NO_COLOR, %s: colours %v %v", name, fg, bg)
		}
		if s := got.Selected.Render("x"); s != "\x1b[1mx\x1b[m" {
			t.Errorf("NO_COLOR, %s: the selection is %q, want bold only", name, s)
		}
	}
}

func TestPaintSetsTheBaseAfterEveryReset(t *testing.T) {
	got := paint("a\x1b[0mb\nc", "B")
	if want := "Ba\x1b[0mBb\x1b[0m\nBc\x1b[0m"; got != want || strings.Count(got, "B") != 3 {
		t.Errorf("got %q", got)
	}
}
