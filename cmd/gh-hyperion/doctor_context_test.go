package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorNamesAgyConfigInheritanceAsKnownLimit(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	code, out := doctor(t, lane)
	if code != 0 || len(lines(out, "FAIL")) != 0 {
		t.Fatalf("known limit must never fail doctor: code %d\n%s", code, out)
	}
	var agyLimits, claudeLimits []string
	for _, l := range lines(out, "info") {
		if strings.Contains(l, "cannot be isolated") {
			if strings.HasPrefix(l, "info  agy: ") {
				agyLimits = append(agyLimits, l)
			}
			if strings.HasPrefix(l, "info  claude: ") {
				claudeLimits = append(claudeLimits, l)
			}
		}
	}
	if len(agyLimits) != 1 {
		t.Fatalf("want one agy isolation-limit info line, got %q\n%s", agyLimits, out)
	}
	for _, want := range []string{"known limit", "~/.gemini", "cannot be isolated"} {
		if !strings.Contains(agyLimits[0], want) {
			t.Errorf("agy limit line %q does not contain %q", agyLimits[0], want)
		}
	}
	if len(claudeLimits) != 0 {
		t.Errorf("claude must not report an isolation limit: %q", claudeLimits)
	}
}

func TestDoctorOmitsAgyKnownLimitWhenAgyIsNotOrdered(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	adapter := strings.Replace(doctorAdapter, `["claude", "agy"]`, `["claude"]`, 1)
	if err := os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(adapter), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := doctor(t, lane)
	if code != 0 || len(lines(out, "FAIL")) != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	info := strings.Join(lines(out, "info"), "\n")
	if strings.Contains(info, "agy:") || strings.Contains(info, "cannot be isolated") {
		t.Fatalf("reported agy limit when agy is not in harness.order\n%s", out)
	}
}

func TestDoctorNamesAgyKnownLimitWhenOnlyAgyIsOrdered(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	adapter := strings.Replace(doctorAdapter, `["claude", "agy"]`, `["agy"]`, 1)
	if err := os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(adapter), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := doctor(t, lane)
	if code != 0 || len(lines(out, "FAIL")) != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	var found bool
	for _, l := range lines(out, "info") {
		if strings.HasPrefix(l, "info  claude: ") {
			t.Errorf("unexpected claude info line %q", l)
		}
		if strings.HasPrefix(l, "info  agy: ") && strings.Contains(l, "~/.gemini") && strings.Contains(l, "cannot be isolated") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing agy known-limit line\n%s", out)
	}
}

func TestDoctorNamesAgyKnownLimitWhenOrderedByHostOverlay(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	adapter := strings.Replace(doctorAdapter, `["claude", "agy"]`, `["claude"]`, 1)
	if err := os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(adapter), 0o644); err != nil {
		t.Fatal(err)
	}
	overlayFor(t, lane, "[harness]\norder = [\"agy\"]\n")
	code, out := doctor(t, lane)
	if code != 0 || len(lines(out, "FAIL")) != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	if !strings.Contains(out, "info  agy: known limit:") || !strings.Contains(out, "~/.gemini") || !strings.Contains(out, "cannot be isolated") {
		t.Fatalf("missing agy known-limit line when overlay orders agy\n%s", out)
	}
}
