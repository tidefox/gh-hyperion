package home

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDir(t *testing.T) {
	user := t.TempDir()
	checkout := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(checkout, link); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "hyp-home")
	for name, c := range map[string]struct {
		set  string
		want string // "" is refused
	}{
		"unset":                    {"", filepath.Join(user, ".hyperion")},
		"set":                      {elsewhere, elsewhere},
		"relative":                 {"hyp-home", ""},
		"the checkout":             {checkout, ""},
		"inside the checkout":      {filepath.Join(checkout, "a", "b"), ""},
		"a link into the checkout": {filepath.Join(link, "a"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", user)
			t.Setenv(Env, c.set)
			got, err := Dir(checkout)
			if c.want == "" {
				if err == nil {
					t.Fatalf("got %q, want a refusal", got)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}
