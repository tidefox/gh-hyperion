package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The message of a failed test lands in a log, and the recorded environment is this machine's.
func TestAPrintedStartHoldsNoEnvironment(t *testing.T) {
	_, starts, _ := bareEnv(t)
	const token = "acme-made-up-token"
	t.Setenv("ACME_TOKEN", token)
	bare(t)
	if len(*starts) != 1 || !slices.Contains((*starts)[0].env, "ACME_TOKEN="+token) {
		t.Fatalf("starts %d, want one that records the token", len(*starts))
	}
	(*starts)[0].args = []string{"--model", "acme-model"}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		for form, v := range map[string]any{"one": (*starts)[0], "all": *starts, "pointer": starts} {
			// Neither message below holds the text: it may hold the environment.
			got := fmt.Sprintf(verb, v)
			if strings.Contains(got, token) {
				t.Errorf("%s of %s holds the token", verb, form)
			}
			if !strings.Contains(got, "acme-model") {
				t.Errorf("%s of %s does not name the arguments", verb, form)
			}
		}
	}
}
