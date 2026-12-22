package adapter

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// The switch opens the /hyp intercepts, so only a real boolean may turn it on.
func TestLabConversation(t *testing.T) {
	parse := func(extra string) (*Adapter, error) {
		return Parse([]byte(minimal+extra), "/work/acme-widgets/.hyperion.toml")
	}
	for extra, want := range map[string]bool{
		"":                                false,
		"\n[lab]\n":                       false,
		"\n[lab]\nconversation = false\n": false,
		"\n[lab]\nconversation = true\n":  true,
	} {
		a, err := parse(extra)
		if err != nil {
			t.Fatalf("%q: %v", extra, err)
		}
		if a.Lab.Conversation != want {
			t.Errorf("%q: conversation = %v, want %v", extra, a.Lab.Conversation, want)
		}
		// adapter check --json encodes this struct, so false must be shown too.
		out, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		shown := `"conversation":false`
		if want {
			shown = `"conversation":true`
		}
		if !strings.Contains(string(out), shown) {
			t.Errorf("%q: JSON lacks %s: %s", extra, shown, out)
		}
	}
	for _, val := range []string{`"true"`, `"on"`, `1`, `[true]`} {
		_, err := parse("\n[lab]\nconversation = " + val + "\n")
		var es *Errors
		if !errors.As(err, &es) || !strings.Contains(err.Error(), "conversation") {
			t.Errorf("conversation = %s: err = %v, want an error naming the key", val, err)
		}
	}
}
