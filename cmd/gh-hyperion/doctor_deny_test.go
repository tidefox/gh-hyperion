package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// doctor says whether the list applies and whether it can be read, and never a word of it.
func TestDoctorSaysWhetherTheDenyListApplies(t *testing.T) {
	const applies = "the deny list applies to this project and can be read"
	for name, c := range map[string]struct {
		onMain string
		list   func(t *testing.T)
		want   string // the start of the line, then a part of it
		part   string
		code   int
	}{
		"off, and the list is not read": {
			onMain: denyOffAdapter,
			list:   func(t *testing.T) { t.Setenv("HYPERION_DENY", "relative.txt") },
			want:   "info", part: "the deny list does not apply",
		},
		"on": {
			onMain: denyAdapter,
			list:   func(t *testing.T) { denyList(t, deniedWord+"\n") },
			want:   "ok", part: applies,
		},
		"on, no list": {
			onMain: denyAdapter,
			list: func(t *testing.T) {
				t.Setenv("HYPERION_DENY", filepath.Join(t.TempDir(), "none.txt"))
			},
			want: "FAIL", part: applies, code: 1,
		},
		"on, an empty list": {
			onMain: denyAdapter,
			list:   func(t *testing.T) { denyList(t, "# "+deniedWord+"\n") },
			want:   "FAIL", part: applies, code: 1,
		},
		"cannot be told": {
			onMain: "[push\n",
			list:   func(t *testing.T) {},
			want:   "FAIL", part: "whether the deny list applies to this project is known", code: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			lane, _, _, _ := doctorHost(t)
			defaultBranchHas(t, c.onMain)
			c.list(t)
			code, out := doctor(t, lane)
			found := false
			for _, l := range lines(out, c.want) {
				found = found || strings.Contains(l, c.part)
			}
			if code != c.code || !found {
				t.Errorf("code %d, want %d and a %s line with %q\n%s", code, c.code, c.want, c.part, out)
			}
			if strings.Contains(strings.ToLower(out), deniedWord) {
				t.Errorf("a word of the list is printed:\n%s", out)
			}
		})
	}
}
