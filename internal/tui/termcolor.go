package tui

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/muesli/cancelreader"
)

// The terminal is asked for its colours with OSC 10, 11 and 4, then for its device attributes
// (DA1), which every terminal answers. Replies come in order, so DA1's reply says that no
// colour reply is still coming.
const colourQuery = "\x1b]10;?\x07\x1b]11;?\x07" +
	"\x1b]4;1;?\x07\x1b]4;2;?\x07\x1b]4;3;?\x07\x1b]4;4;?\x07\x1b]4;5;?\x07\x1b]4;6;?\x07" +
	"\x1b[c"

const (
	colourTimeout = 200 * time.Millisecond // how long Run waits for the answer, in all
	keyGrace      = 100 * time.Millisecond // how long a cut sequence waits for its rest
	replyGrace    = 500 * time.Millisecond // the same while a reply is still expected
	maxReply      = 128
	allColours    = 0xff
)

// termInput reads the terminal and takes the replies to colourQuery out of what it reads, so
// that one that comes late, or only in part, never reaches the UI as key presses. It reads for
// as long as the UI runs, but while the terminal is let go of. One goroutine at a time may
// call its methods; letGo and takeBack are for another, the one that runs the harness.
type termInput struct {
	src    io.Reader
	raw    func(on bool) error // sets the terminal's mode; nil where it is not ours
	chunks chan []byte
	err    error // set before chunks is closed

	mu     sync.Mutex    // held by Read
	stop   chan struct{} // closed by letGo
	done   chan struct{} // closed when the reading goroutine has ended
	cancel func() bool   // interrupts its read; false when it cannot
	shut   func() error  // frees what cancel needs, once the goroutine has ended

	ready     []byte // key presses not yet read
	held      []byte // the start of what may be a reply
	confirmed bool   // held is certainly a reply, not keys

	colours termColours
	got     uint8 // a bit for each colour answered: 0 foreground, 1 to 6 ANSI, 7 background
	waiting bool  // the terminal was asked and DA1's reply has not come
}

func newTermInput(r io.Reader) *termInput {
	t := &termInput{src: r, chunks: make(chan []byte, 16)}
	t.start()
	return t
}

// start begins reading src.
func (t *termInput) start() {
	r, cancel, shut := t.src, func() bool { return false }, func() error { return nil }
	if c, err := cancelreader.NewReader(t.src); err == nil {
		r, cancel, shut = c, c.Cancel, c.Close
	}
	stop, done := make(chan struct{}), make(chan struct{})
	t.stop, t.done, t.cancel, t.shut = stop, done, cancel, shut
	go func() {
		defer close(done)
		buf := make([]byte, 256)
		for {
			n, err := r.Read(buf)
			if errors.Is(err, cancelreader.ErrCanceled) {
				return
			}
			if n > 0 {
				select {
				case t.chunks <- bytes.Clone(buf[:n]):
				case <-stop:
					return
				}
			}
			if err != nil {
				t.err = err
				close(t.chunks)
				return
			}
		}
	}()
}

// letGo stops reading, so that another process gets every key, and gives the terminal its own
// mode back. A Read that waits returns cancelreader.ErrCanceled, which ends Bubbletea's read
// loop: it cannot interrupt one itself.
func (t *termInput) letGo() error {
	close(t.stop)
	if t.cancel() {
		<-t.done
		_ = t.shut()
	}
	t.mu.Lock()
	t.ready, t.held, t.confirmed = nil, nil, false
	t.mu.Unlock()
	if t.raw != nil {
		return t.raw(false)
	}
	return nil
}

// takeBack reads again after letGo.
func (t *termInput) takeBack() error {
	var err error
	if t.raw != nil {
		err = t.raw(true)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.start()
	return err
}

// ask writes colourQuery to w and waits at most timeout for the answer. ok is false unless
// all eight colours came.
func (t *termInput) ask(w io.Writer, timeout time.Duration) (termColours, bool) {
	deadline := time.After(timeout)
	t.waiting = true
	if _, err := io.WriteString(w, colourQuery); err != nil {
		return termColours{}, false
	}
wait:
	for t.waiting {
		select {
		case c, open := <-t.chunks:
			if !open {
				break wait
			}
			t.feed(c)
		case <-deadline:
			break wait
		}
	}
	return t.colours, t.got == allColours
}

// Read returns key presses: everything the terminal sends but the replies.
func (t *termInput) Read(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	stop := t.stop
	for len(t.ready) == 0 {
		select {
		case <-stop:
			return 0, cancelreader.ErrCanceled
		default:
		}
		var grace <-chan time.Time
		if len(t.held) > 0 {
			d := keyGrace
			if t.waiting {
				d = replyGrace
			}
			grace = time.After(d)
		}
		select {
		case <-stop:
			return 0, cancelreader.ErrCanceled
		case c, open := <-t.chunks:
			if open {
				t.feed(c)
				continue
			}
			t.release()
			if len(t.ready) == 0 {
				return 0, t.err
			}
		case <-grace:
			t.release()
		}
	}
	n := copy(p, t.ready)
	t.ready = t.ready[n:]
	return n, nil
}

// release gives up on the rest of a held sequence: keys such as esc or alt+] are passed on,
// a part of a reply is dropped.
func (t *termInput) release() {
	if !t.confirmed {
		t.ready = append(t.ready, t.held...)
	}
	t.held, t.confirmed = nil, false
}

// feed takes the replies out of what is held and c, and keeps a cut one for later.
func (t *termInput) feed(c []byte) {
	b := append(t.held, c...)
	t.held, t.confirmed = nil, false
	for len(b) > 0 {
		i := bytes.IndexByte(b, 0x1b)
		if i < 0 {
			t.ready = append(t.ready, b...)
			return
		}
		t.ready = append(t.ready, b[:i]...)
		b = b[i:]
		n, partial, confirmed := t.reply(b)
		switch {
		case partial:
			if len(b) <= maxReply {
				t.held, t.confirmed = bytes.Clone(b), confirmed
			}
			return
		case n > 0:
			b = b[n:]
		default:
			t.ready = append(t.ready, b[0])
			b = b[1:]
		}
	}
}

// reply looks for a reply at the start of b, which begins with ESC. n is the length of a
// whole or broken one, to be dropped; partial says b ends before it can be told, and
// confirmed that it can only be a reply.
func (t *termInput) reply(b []byte) (n int, partial, confirmed bool) {
	if len(b) < 2 {
		return 0, true, false
	}
	switch b[1] {
	case '[': // DA1: ESC [ ? digits and semicolons c
		if len(b) < 3 {
			return 0, true, false
		}
		if b[2] != '?' {
			return 0, false, false
		}
		for i := 3; i < len(b); i++ {
			switch {
			case b[i] == 'c':
				t.waiting = false
				return i + 1, false, false
			case b[i] != ';' && (b[i] < '0' || b[i] > '9'):
				return 0, false, false
			}
		}
		return 0, true, true
	case ']':
		body := string(b[2:])
		for _, p := range []string{"10;", "11;", "4;"} {
			if len(body) < len(p) && strings.HasPrefix(p, body) {
				return 0, true, false
			}
			if strings.HasPrefix(body, p) {
				return t.colourReply(b, 2+len(p))
			}
		}
	}
	return 0, false, false
}

// colourReply reads on from b[from], inside an OSC colour reply, to its end.
func (t *termInput) colourReply(b []byte, from int) (n int, partial, confirmed bool) {
	for i := from; i < len(b); i++ {
		switch {
		case b[i] == 0x07:
			t.record(string(b[2:i]))
			return i + 1, false, false
		case b[i] == 0x1b:
			if i+1 == len(b) {
				return 0, true, true
			}
			if b[i+1] != '\\' {
				return i, false, false // cut short by what follows
			}
			t.record(string(b[2:i]))
			return i + 2, false, false
		case !strings.ContainsRune("0123456789abcdefABCDEFrg:/;#", rune(b[i])):
			return i, false, false
		}
	}
	return 0, true, true
}

// record keeps the colour of one OSC reply: "10;spec", "11;spec" or "4;n;spec".
func (t *termInput) record(body string) {
	f := strings.Split(body, ";")
	c, ok := parseColour(f[len(f)-1])
	if !ok {
		return
	}
	switch {
	case len(f) == 2 && f[0] == "10":
		t.colours.fg = c
		t.got |= 1 << 0
	case len(f) == 2 && f[0] == "11":
		t.colours.bg = c
		t.got |= 1 << 7
	case len(f) == 3 && f[0] == "4":
		if n, err := strconv.Atoi(f[1]); err == nil && n >= 1 && n <= 6 {
			t.colours.ansi[n] = c
			t.got |= 1 << n
		}
	}
}

// parseColour reads rgb:R/G/B (or rgba:), each channel 1 to 4 hex digits, or #RRGGBB.
func parseColour(s string) (rgb, bool) {
	var parts []string
	if h, ok := strings.CutPrefix(s, "#"); ok && len(h) == 6 {
		parts = []string{h[:2], h[2:4], h[4:]}
	} else if v, ok := strings.CutPrefix(s, "rgb:"); ok {
		parts = strings.Split(v, "/")
	} else if v, ok := strings.CutPrefix(s, "rgba:"); ok {
		if parts = strings.Split(v, "/"); len(parts) == 4 {
			parts = parts[:3]
		}
	}
	if len(parts) != 3 {
		return rgb{}, false
	}
	var c [3]uint8
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 16, 16)
		if err != nil || len(p) > 4 {
			return rgb{}, false
		}
		full := uint64(1)<<(4*len(p)) - 1
		c[i] = uint8((v*255 + full/2) / full)
	}
	return rgb{c[0], c[1], c[2]}, true
}
