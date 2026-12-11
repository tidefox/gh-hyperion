package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestAppCheck(t *testing.T) {
	for _, tc := range []struct {
		name, inst, slug string
		code             int
		fails            []string
	}{
		{name: "good", slug: "acme-hyperion"},
		{name: "good, no slug given"},
		{name: "wrong app", slug: "other-hyperion", code: 1, fails: []string{"key belongs"}},
		{name: "all repositories", code: 1, fails: []string{"selected repositories"},
			inst: `{"id": 7, "app_slug": "acme-hyperion", "repository_selection": "all", "permissions": {"contents": "write"}}`},
		{name: "workflows", code: 1, fails: []string{"no workflows"},
			inst: `{"id": 7, "app_slug": "acme-hyperion", "repository_selection": "selected", "permissions": {"contents": "write", "workflows": "write"}}`},
		{name: "administration", code: 1, fails: []string{"no workflows"},
			inst: `{"id": 7, "app_slug": "acme-hyperion", "repository_selection": "selected", "permissions": {"administration": "read"}}`},
		// An error must fail every rule: a response with no permissions in it is not
		// "no workflows permission".
		{name: "not installed", inst: "404", code: 1, fails: []string{"key belongs", "selected repositories", "no workflows"}},
		{name: "no permissions in response", code: 1, fails: []string{"no workflows"},
			inst: `{"id": 7, "app_slug": "acme-hyperion", "repository_selection": "selected"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lane, _, api := setup(t)
			api.inst = tc.inst
			args := []string{"app", "check", "-C", lane}
			if tc.slug != "" {
				args = append(args, "--slug", tc.slug)
			}
			var out, errb bytes.Buffer
			if code := run(args, &out, &errb); code != tc.code {
				t.Fatalf("code %d, want %d\nout: %s\nerr: %s", code, tc.code, &out, &errb)
			}
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			if len(lines) != 3 {
				t.Fatalf("want 3 lines, got %q", lines)
			}
			for _, l := range lines {
				failing := false
				for _, f := range tc.fails {
					failing = failing || strings.Contains(l, f)
				}
				if failing != strings.HasPrefix(l, "FAIL ") {
					t.Errorf("line %q: want FAIL %v", l, failing)
				}
			}
		})
	}
}
