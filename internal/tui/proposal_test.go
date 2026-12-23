package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/tidefox/gh-hyperion/internal/view"
)

// cardOf is a conversation whose one card is of the change set.
func cardOf(t *testing.T, w, h int, set, diff string) Model {
	t.Helper()
	p := proposalOf("aaaa")
	p.Set, p.Diff = []byte(set), diff
	f := &fakeTalker{results: []TalkResult{{Session: "s-1", Proposals: []TalkProposal{p}}}}
	m := talking(t, w, h, f, nil, Options{})
	v := testView()
	v.Groups[3].Items[0].Priority, v.Groups[3].Items[0].Size = "P2", "S"
	return do(send(m, viewMsg{v: v, changed: true}), "c", "do it", "enter")
}

func TestACardSaysEveryKindOfChange(t *testing.T) {
	m := cardOf(t, 100, 60, `{"changes":[
 {"op":"split","item":"#13","close":true,"parts":[{"key":"small","title":"small sizes","size":"S"},{"title":"large sizes"}]},
 {"op":"edit","item":"#15","title":"docs: the guide","priority":"P1","size":"M","body":"new words"},
 {"op":"block","item":"#15","by":"#14"},
 {"op":"unblock","item":"PVTI_w2","by":"#12"},
 {"op":"promote","item":"small"}
]}`, "~ edit\n! possible duplicate: \"small sizes\" looks like \"sizes\"")
	has(t, plain(m), []string{
		"2 to add, 1 to split, 2 to change, 1 to promote", "[Y  Apply it all]",
		"~ feat: widget sizes  #13", "Splits into slice 2, slice 3", "Moves to    Done",
		"+ small sizes", "Files       not said", "+ large sizes", "Stays in    Inbox",
		"~ docs: the guide  #15", "Renamed     from docs: widget guide", "Priority    P2 to P1", "Size        S to M",
		"Text        rewritten", "Waits on    #14",
		"~ feat: widget colours  #14", "Freed from  #12",
		`! possible duplicate: "small sizes" looks like "sizes"`,
	}, []string{"~ edit"})
	// The whole diff is one key away.
	m.level = detailVerbose
	has(t, plain(m), []string{"~ edit"}, nil)
}

func TestAPromotionOfAnItemOnTheBoard(t *testing.T) {
	m := cardOf(t, 100, 40, `{"changes":[{"op":"promote","item":"#15"}]}`, "")
	has(t, plain(m), []string{"1 to promote", "~ docs: widget guide  #15", "Moves to    Ready", "[Y  Promote]"}, []string{"not said", "to add"})
}

// A set the card cannot read is shown as its diff, so that a yes is never to nothing.
func TestACardThatCannotBeReadShowsItsDiff(t *testing.T) {
	m := cardOf(t, 100, 40, `[]`, "+ add new:show in Inbox\n    size: S\x1b[31m")
	has(t, plain(m), []string{"+ add new:show in Inbox", "      size: S", "[Y  Apply it]"}, nil)
}

func TestACardThatFailedSaysWhy(t *testing.T) {
	m, _ := proposed(t, 100, 40, nil)
	m.exec = func([]string) (string, error) {
		return "wrote 1 of 3\x1b[2J\nboard refused", errors.New("exit status 1")
	}
	m = do(m, "y", "enter")
	has(t, plain(m), []string{"x Change the board", "refused or it failed", "wrote 1 of 3", "board refused", "exit status 1"}, []string{"[Y  Add]", "y accept"})
	if strings.Contains(m.View().Content, "\x1b[2J") {
		t.Error("an escape of the command's reached the screen")
	}
}

// Text of a change set is a model's: no escape in it reaches the screen, and a long title and a
// long command are wrapped, never cut.
func TestACardKeepsUntrustedAndLongTextWhole(t *testing.T) {
	title := strings.Repeat("a long title ", 12) + "END"
	m := cardOf(t, 60, 60, `{"changes":[{"op":"add","title":"\u001b]0;x\u0007`+title+`","priority":"P1","size":"S"}]}`, "")
	c := m.talk.cur.cards[0]
	c.p.CommandLine = "/bin/hyp board apply -C " + strings.Repeat("/long/directory", 12) + " --yes /state/end.json"
	if strings.Contains(m.View().Content, "\x1b]0;") {
		t.Error("an escape of the title's reached the screen")
	}
	var text []string
	for _, w := range []int{57, 36, 20} {
		lines, must := m.cardLines(c, true, w)
		text = nil
		for _, l := range lines[len(lines)-must:] {
			if n := ansi.StringWidth(l); n != w {
				t.Errorf("a line of %d cells at %d", n, w)
			}
			text = append(text, strings.TrimSpace(ansi.Strip(l)))
		}
		if got := strings.Join(text, ""); !strings.Contains(got, strings.ReplaceAll(c.p.CommandLine, " ", "")) && !strings.Contains(strings.ReplaceAll(got, " ", ""), strings.ReplaceAll(c.p.CommandLine, " ", "")) {
			t.Errorf("at %d the command is cut: %q", w, text)
		}
	}
	has(t, plain(m), []string{"END", "P1  S"}, nil)
}

func TestSlicesStandAfterWhatTheyWaitOn(t *testing.T) {
	in := []slice{{key: "c", after: []string{"b"}}, {key: "b", after: []string{"a"}}, {key: "a"}, {key: "x", after: []string{"y"}}, {key: "y", after: []string{"x"}}}
	var keys []string
	for _, s := range ordered(in) {
		keys = append(keys, s.key)
	}
	if !slices.Equal(keys, []string{"a", "b", "c", "x", "y"}) { // x and y wait on each other
		t.Errorf("order %q", keys)
	}
}

func TestAnAppliedCardFindsItsNewItemAmongTheNewOnes(t *testing.T) {
	m, _ := proposed(t, 100, 40, &ran{})
	twin := view.Item{ID: "PVTI_old", Ref: "acme/widgets#9", Title: "feat(widgets): store sizes", Status: "Inbox"}
	v := testView()
	v.Groups[4].Items = append(v.Groups[4].Items, twin)
	m = do(send(m, viewMsg{v: v, changed: true}), "y", "enter")
	has(t, plain(m), []string{"foreman's next look"}, []string{"#9"})
}
