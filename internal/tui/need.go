package tui

import (
	"fmt"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/view"
)

// What an item wants of the operator (docs/ui-design.md, "Blocked and Review"), in the same two
// words and marks on every view. This only words it: which items raise an alarm is the View's
// Needs you group (ADR 0027, rule 4).

type need int

const (
	needNone    need = iota
	needReview       // the work is done and its checks passed: approve it
	needBlocked      // the lane cannot go on without an answer or a decision
)

func (n need) word() string { return [...]string{"", "Review", "Blocked"}[n] }

// needOf is what the item wants of the operator.
func (m Model) needOf(it view.Item) need {
	f := m.facts[it.ID]
	atReview := f.pathKnown && f.step == stepApproval
	switch it.Status {
	case view.GroupNeedsYou:
		kind := f.kind
		if k, _, ok := strings.Cut(it.Waits, ": "); ok || k != "" {
			kind = k
		}
		if kind == foreman.KindGate || kind == "" && atReview {
			return needReview
		}
		return needBlocked
	case statusWorking, statusInReview:
		if atReview && !f.failed || !f.pathKnown && it.Status == statusInReview && m.ciOf(it).state == ciPassed {
			return needReview
		}
	}
	return needNone
}

// needing is every item that wants something of the operator, the blocked ones first.
func (m Model) needing() []view.Item {
	var blocked, review []view.Item
	for _, name := range []string{view.GroupNeedsYou, view.GroupWorking, view.GroupInReview} {
		g, _ := m.v.Group(name)
		for _, it := range g.Items {
			switch m.needOf(it) {
			case needBlocked:
				blocked = append(blocked, it)
			case needReview:
				review = append(review, it)
			}
		}
	}
	return append(blocked, review...)
}

// needs counts the items of each kind.
func (m Model) needs(items []view.Item) (blocked, review int) {
	for _, it := range items {
		switch m.needOf(it) {
		case needBlocked:
			blocked++
		case needReview:
			review++
		}
	}
	return blocked, review
}

// needMark is the mark of a need: filled for Blocked, open for Review.
func (t Theme) needMark(n need) seg {
	if n == needBlocked {
		return t.orange(t.Glyphs.NeedsYou).strong()
	}
	return t.orange(t.Glyphs.Review)
}

// needWord is the need's word in its look: Blocked is bold, Review is not.
func (t Theme) needWord(n need) seg {
	s := t.orange(n.word())
	s.bold = n == needBlocked
	return s
}

// needCounts is how many are blocked and how many are to review, each with its mark, in at most w
// cells: without the words where they do not fit.
func (t Theme) needCounts(blocked, review, w int) []seg {
	draw := func(words bool) (out []seg) {
		for _, c := range []struct {
			need need
			n    int
		}{{needBlocked, blocked}, {needReview, review}} {
			if c.n == 0 {
				continue
			}
			if len(out) > 0 {
				out = append(out, t.text("  "))
			}
			s := t.needWord(c.need)
			s.s = " " + fmt.Sprint(c.n)
			if words {
				s.s += " " + strings.ToLower(c.need.word())
			}
			out = append(out, t.needMark(c.need), s)
		}
		return out
	}
	if out := draw(true); segsWidth(out) <= w {
		return out
	}
	return draw(false)
}

// needSays is why an item waits for the operator, after the word for its need: the question, the
// reason, or what to do; "" when no reason is known.
func (m Model) needSays(it view.Item) string {
	f := m.facts[it.ID]
	if m.needOf(it) == needReview {
		if p := it.PR; p != nil && p.PR > 0 {
			return fmt.Sprintf("approve PR #%d", p.PR)
		}
		return "ready to approve"
	}
	kind, reason := f.kind, f.asks
	if kind == "" && reason == "" { // no journal read: the View says why it waits
		if k, r, ok := strings.Cut(it.Waits, ": "); ok {
			kind, reason = k, oneLineText(r)
		} else {
			kind = it.Waits
		}
	}
	switch {
	case kind == foreman.KindRuling:
		ask, _ := parseChoices(reason)
		return orElse(oneLineText(ask), "needs your answer")
	case reason != "":
		return oneLineText(reason)
	case kind != "":
		return strings.ReplaceAll(clean(kind), "_", " ")
	}
	return ""
}

// needLine is the need's word and why, as one line.
func (m Model) needLine(it view.Item) string {
	word := m.needOf(it).word()
	if says := m.needSays(it); says != "" {
		return word + ": " + says
	}
	return word
}

// asksRuling says whether what blocks the item is a question.
func (m Model) asksRuling(it view.Item) bool {
	kind := m.facts[it.ID].kind
	if k, _, ok := strings.Cut(it.Waits, ": "); ok && kind == "" {
		kind = k
	}
	return kind == foreman.KindRuling
}
