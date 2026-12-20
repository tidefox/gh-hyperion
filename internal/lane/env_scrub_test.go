package lane

import (
	"slices"
	"testing"
)

func TestLaunchDropsProviderAPIKeys(t *testing.T) {
	look := func(string) (string, error) { return "/bin/x", nil }
	for _, h := range []string{"claude", "agy"} {
		i, err := Harness([]string{h}, "m", Info{Session: "s", Settings: "x"}, "hyp", look)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "GH_TOKEN"} {
			if !slices.Contains(i.Launch.Drop, k) {
				t.Errorf("%s launch does not unset %s: %v", h, k, i.Launch.Drop)
			}
		}
	}
}
