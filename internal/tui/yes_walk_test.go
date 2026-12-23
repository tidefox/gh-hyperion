package tui

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/usage"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// walker drives the whole UI over a made-up state and holds every write to the rule of yes.go: one
// answer runs one command, which was on the screen for a moment before it, under the hint that
// the key runs it.
type walker struct {
	t      *testing.T
	m      Model
	f      *fakeTalker
	w      int
	now    time.Time
	diff   string // what a dry run of a change set says now
	writes [][]string
	seen   map[string]time.Time // each command on screen, since when
	path   []string             // what was done, for the report
	cards  int
}

func newWalker(t *testing.T, w int) *walker {
	t.Helper()
	jr, _ := streamState(t, lanerec.RunnerHeadless)
	appendStream(t, jr, lines(lineEarly))
	needsYouEntry(t, jr, foreman.KindRuling, question)
	k := &walker{t: t, w: w, f: &fakeTalker{}, now: testNow, diff: "~ edit\n    priority: P1 -> P2", seen: map[string]time.Time{}}
	sim, err := json.Marshal(usage.SimReport{})
	if err != nil {
		t.Fatal(err)
	}
	k.m = New(Options{
		Theme: NewTheme(PlainGlyphs()), Now: func() time.Time { return k.now }, Dir: "/work/acme-widgets",
		Lanes: LaneLogs(jr.Root, "acme-widgets"), Talk: k.f, Getenv: func(string) string { return "" },
		Pace: func(time.Time) ([]PacePool, error) { return testPools(), nil },
		Exec: func(args []string) (string, error) {
			switch {
			case args[0] == "pace" && args[1] == "simulate":
				return string(sim), nil
			case args[0] == "board" && !slices.Contains(args, "--yes"):
				return k.diff, nil
			}
			k.writes = append(k.writes, args)
			return "done", nil
		},
	})
	t.Cleanup(k.m.Close)
	k.m.settle = yesAfter
	k.m.conductor.inPlace = func(tea.ExecCommand, tea.ExecCallback) tea.Cmd { return nil }
	k.msg("size", tea.WindowSizeMsg{Width: w, Height: 40})
	k.msg("view", viewMsg{v: boardView(), changed: true})
	return k
}

// texts is the screen as whole lines and as each column alone, without spaces, so that a command
// wrapped in one column is found.
func (k *walker) texts(screen string) (out []string) {
	for _, cut := range [][2]int{{0, k.w}, {listCols, k.w}, {listCols, k.w - teleCols}, {0, k.w - teleCols}} {
		var b strings.Builder
		for _, l := range strings.Split(screen, "\n") {
			if r := []rune(l); cut[0] < cut[1] && cut[1] <= len(r) {
				b.WriteString(string(r[cut[0]:cut[1]]))
			}
		}
		out = append(out, strings.Join(strings.Fields(b.String()), ""))
	}
	return out
}

// commands are the ones that may be waiting for a yes, as the operator would type them.
func (k *walker) commands() (out []string) {
	if k.m.palette.args != nil {
		out = append(out, commandLine(k.m.palette.args))
	}
	for _, d := range k.m.note.drafts {
		out = append(out, commandLine(d.args))
	}
	for _, c := range k.m.talk.cur.cards {
		out = append(out, commandLine(c.p.Command[1:]))
	}
	return out
}

// msg gives the model a message, a second after the last one, and checks what it ran.
func (k *walker) msg(name string, msg tea.Msg) { k.after(time.Second, name, msg) }

func (k *walker) after(d time.Duration, name string, msg tea.Msg) {
	k.t.Helper()
	k.path = append(k.path, name)
	on, before := map[string]time.Time{}, ""
	var texts []string
	for i, c := range k.commands() {
		if i == 0 { // drawing is slow, and with no command there is nothing to look for
			before = plain(k.m)
			texts = k.texts(before)
		}
		if s := strings.Join(strings.Fields(c), ""); slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(t, s) }) {
			on[c] = k.now
			if at, was := k.seen[c]; was {
				on[c] = at
			}
		}
	}
	k.seen = on
	k.now = k.now.Add(d)
	hints, ran := k.m.hints(), len(k.writes)
	next, cmd := k.m.Update(msg)
	k.m = talkDeliver(next.(Model), cmd)
	if len(k.writes) == ran {
		return
	}
	bad := func(why string) {
		k.t.Fatalf("width %d, after %q: %s\nran %q\nbefore it:\n%s", k.w, k.path, why, k.writes[ran:], before)
	}
	line := commandLine(k.writes[ran])
	since, shown := on[line]
	switch {
	case len(k.writes) != ran+1:
		bad("one answer ran several commands")
	case !shown:
		bad("the command was not on screen")
	case k.now.Sub(since) < yesAfter:
		bad("the command had only just come up")
	case !slices.ContainsFunc(hints, func(h hint) bool {
		return h.key == "y" && (h.what == "run" || h.what == "accept") || h.key == "enter" && h.what == "runs it"
	}):
		bad(fmt.Sprintf("the bottom line did not say the key runs it: %v", hints))
	}
}

func (k *walker) keys(keys ...string) {
	k.t.Helper()
	for _, s := range keys {
		k.msg(s, keyMsg(s))
	}
}

// quick types a word as fast as a key repeats.
func (k *walker) quick(s string) {
	k.t.Helper()
	for _, r := range s {
		k.after(20*time.Millisecond, string(r), keyMsg(string(r)))
	}
}

// propose has the conductor end a turn with n more cards.
func (k *walker) propose(n int) {
	k.t.Helper()
	res := TalkResult{Session: "s-1"}
	for range n {
		k.cards++
		res.Proposals = append(res.Proposals, proposalOf(fmt.Sprintf("card%d", k.cards)))
	}
	k.f.results = append(k.f.results, res)
	k.keys("go on", "enter")
}

// without is the board with an item's lane ended, or with the item gone altogether.
func without(id string, gone bool) view.View {
	v := boardView()
	for g := range v.Groups {
		v.Groups[g].Items = slices.Clone(v.Groups[g].Items)
		for i := range v.Groups[g].Items {
			if v.Groups[g].Items[i].ID == id {
				v.Groups[g].Items[i].Lane = ""
			}
		}
		if gone {
			v.Groups[g].Items = slices.DeleteFunc(v.Groups[g].Items, func(it view.Item) bool { return it.ID == id })
		}
	}
	return v
}

// at brings the UI to a state by the keys an operator would use.
var walkStates = []struct {
	name string
	at   func(k *walker)
}{
	{"list", func(k *walker) { k.lane(streamItem) }},
	{"conversation", func(k *walker) { k.lane(streamItem); k.keys("enter") }},
	{"note", func(k *walker) { k.lane(streamItem); k.keys("enter", "m", "mind it") }},
	{"note asked", func(k *walker) { k.lane(streamItem); k.keys("enter", "m", "mind it", "enter") }},
	{"card", func(k *walker) { k.lane("PVTI_n1"); k.keys("enter") }},
	{"card asked", func(k *walker) { k.lane("PVTI_n1"); k.keys("enter", "b") }},
	{"conductor", func(k *walker) { k.keys("c"); k.propose(2) }},
	{"conductor's card", func(k *walker) { k.keys("c"); k.propose(2); k.keys("enter") }},
	{"palette", func(k *walker) { k.lane(streamItem); k.keys("ctrl+p", "stop", "enter") }},
	{"board edit", func(k *walker) { k.lane(streamItem); k.keys("b", "e", "P2", "enter") }},
	{"pacing", func(k *walker) { k.keys("p") }},
	{"pacing asked", func(k *walker) { k.keys("p", "enter") }},
}

func (k *walker) lane(id string) {
	k.t.Helper()
	k.keys("g")
	for i := 0; i < 20; i++ {
		if it, ok := k.m.Selected(); ok && it.ID == id {
			return
		}
		k.keys("down")
	}
	k.t.Fatalf("no %s in the list", id)
}

// What happens to a state without the operator meaning a yes.
var walkEvents = []struct {
	name string
	do   func(k *walker)
}{
	{"nothing", func(*walker) {}},
	{"reload", func(k *walker) { k.msg("reload", viewMsg{v: boardView(), changed: true}) }},
	{"lane ended", func(k *walker) { k.msg("lane ended", viewMsg{v: without(streamItem, false), changed: true}) }},
	{"item gone", func(k *walker) { k.msg("item gone", viewMsg{v: without(streamItem, true), changed: true}) }},
	{"card's item gone", func(k *walker) {
		k.msg("card's item gone", viewMsg{v: without("PVTI_n1", true), changed: true})
	}},
	{"wheel on the left", func(k *walker) {
		for range 6 {
			k.msg("wheel up at the left", tea.MouseWheelMsg{X: 5, Y: 8, Button: tea.MouseWheelUp})
		}
		k.msg("wheel down at the left", tea.MouseWheelMsg{X: 5, Y: 8, Button: tea.MouseWheelDown})
	}},
	{"wheel in the middle", func(k *walker) {
		for range 30 {
			k.after(20*time.Millisecond, "wheel up", tea.MouseWheelMsg{X: 60, Y: 8, Button: tea.MouseWheelUp})
		}
	}},
	{"another board", func(k *walker) { k.path = append(k.path, "another diff"); k.diff += "\n    size: S -> M" }},
	{"a small terminal", func(k *walker) { k.msg("small", tea.WindowSizeMsg{Width: k.w, Height: 9}) }},
	{"paste", func(k *walker) { k.msg("paste", tea.PasteMsg{Content: "policy y"}) }},
}

func TestAYesIsOnlyToWhatIsOnScreen(t *testing.T) {
	answers := []struct {
		name string
		do   func(k *walker)
		once bool // it is one yes at most
	}{
		{"a held key", func(k *walker) { k.quick(strings.Repeat("y", 25)) }, true},
		{"slow presses", func(k *walker) { k.keys("y", "y", "enter", "y") }, false},
		{"words", func(k *walker) { k.quick("specify policy y") }, false},
	}
	// The rule lets a real yes through, from every state that asks.
	asks := []string{"note asked", "card asked", "conductor's card", "palette", "board edit", "pacing asked"}
	for si, s := range walkStates {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			wrote := 0
			for ei, e := range walkEvents {
				for ai, a := range answers {
					w := []int{100, 130, 170}[(si+ei+ai)%3]
					k := newWalker(t, w)
					s.at(k)
					e.do(k)
					a.do(k)
					if a.once && len(k.writes) > 1 {
						t.Fatalf("width %d, %s: %s ran %q", w, e.name, a.name, k.writes)
					}
					wrote += len(k.writes)
				}
			}
			if wrote == 0 && slices.Contains(asks, s.name) {
				t.Error("no yes was taken")
			}
		})
	}
}

func TestARandomWalkNeverWritesUnseen(t *testing.T) {
	keys := []string{"y", "y", "y", "enter", "enter", "n", "e", "m", "esc", "up", "down", "t", "b", "c", "p", "a", "o", "v", "T", "G", "g",
		"x", "1", "tab", "space", "/", "l", "ctrl+p", "stop", "edit", "P2", "say", "please"}
	t.Parallel()
	wrote := 0
	for seed := range 18 {
		r := rand.New(rand.NewSource(int64(seed)))
		k := newWalker(t, []int{100, 130, 170}[seed%3])
		walkStates[r.Intn(len(walkStates))].at(k)
		for range 60 {
			switch n := r.Intn(12); {
			case n == 0:
				walkEvents[r.Intn(len(walkEvents))].do(k)
			case n == 1:
				k.msg("large", tea.WindowSizeMsg{Width: k.w, Height: 40})
			case n == 2:
				k.quick("yy")
			default:
				k.keys(keys[r.Intn(len(keys))])
			}
		}
		wrote += len(k.writes)
	}
	if wrote < 10 {
		t.Errorf("the walks ran only %d commands: they no longer reach the acts", wrote)
	}
}
