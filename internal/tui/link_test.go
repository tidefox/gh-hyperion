package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A link says where it goes, unless its words are where it goes.
func TestALinkCannotNameAnotherPage(t *testing.T) {
	th := NewTheme(PlainGlyphs())
	for in, want := range map[string]string{
		"[https://reddit.com/login](https://t.com/x)":                                          "https://reddit.com/login (https://t.com/x)",
		"[https://github.com/acme/widgets/pull/12](https://github.com/evil/widgets/pull/12)":   "https://github.com/acme/widgets/pull/12 (https://github.com/evil/widgets/pull/12)",
		"[github.com/acme/widgets](https://github.com/evil/widgets)":                           "github.com/acme/widgets (https://github.com/evil/widgets)",
		"[see https://github.com/acme](https://github.com/evil)":                               "see https://github.com/acme (https://github.com/evil)",
		"[https://github.com](https://github.com@t.com)":                                       "https://github.com (https://github.com@t.com)",
		"[github.com](https://github.com/evil)":                                                "github.com (github.com)",
		"[the guide](https://example.com/a)":                                                   "the guide (example.com)",
		"[widget/store.go](https://example.com/a)":                                             "widget/store.go (example.com)",
		"[https://example.com/a](https://example.com/a) and <https://example.com/b>":           "https://example.com/a and https://example.com/b",
		"[example.com/a/](https://example.com/a), [example.com](https://example.com/) and `x`": "example.com/a/, example.com and `x`",
		"[http://example.com/a](https://example.com/a)":                                        "http://example.com/a (https://example.com/a)",
	} {
		if got := strings.TrimSpace(ansi.Strip(strings.Join(markdown(th, in, 120), " "))); strings.Join(strings.Fields(got), " ") != want {
			t.Errorf("%s\n got %q\nwant %q", in, got, want)
		}
	}
}
