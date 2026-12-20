package main

import (
	"strings"
	"testing"
)

func TestDoctorNamesProviderKeysSetAndNeverTheirValues(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY"} {
		t.Setenv(k, "")
	}
	t.Setenv("OPENAI_API_KEY", "sk-secret-value")
	code, out := doctor(t, lane)
	if code != 0 || !strings.Contains(out, "OPENAI_API_KEY") || strings.Contains(out, "ANTHROPIC_API_KEY") {
		t.Fatalf("code %d\n%s", code, out)
	}
	if strings.Contains(out, "sk-secret-value") {
		t.Fatalf("doctor printed a key value\n%s", out)
	}
}
