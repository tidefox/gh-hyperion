package adapter

import (
	"strings"
	"testing"
)

func TestBriefHabitsDefaultsToAB(t *testing.T) {
	a, err := Parse([]byte(minimal), "/work/acme-widgets/.hyperion.toml")
	if err != nil {
		t.Fatal(err)
	}
	if a.Brief.Habits != "ab" {
		t.Errorf("brief.habits = %q, want ab", a.Brief.Habits)
	}
}

func TestBriefHabitsAcceptsOnOffAndRejectsTheRest(t *testing.T) {
	for _, v := range []string{"ab", "on", "off"} {
		a, err := Parse([]byte(minimal+"\n[brief]\nhabits = \""+v+"\"\n"), "/x/.hyperion.toml")
		if err != nil || a.Brief.Habits != v {
			t.Errorf("habits = %q: got %v, %v", v, a, err)
		}
	}
	_, err := Parse([]byte(minimal+"\n[brief]\nhabits = \"sometimes\"\n"), "/x/.hyperion.toml")
	if err == nil || !strings.Contains(err.Error(), "brief.habits") {
		t.Errorf("err = %v, want one naming brief.habits", err)
	}
}
