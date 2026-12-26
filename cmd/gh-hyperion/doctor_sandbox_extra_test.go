package main

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDoctorFailsForAnExtraPathThatShowsTheCheckout(t *testing.T) {
	lane, _, _, _ := doctorHost(t)
	extra := filepath.Join(lane, "docs")
	overlayFor(t, lane, "[host]\nsandbox = \"bubblewrap\"\nsandbox_read_only = ["+strconv.Quote(extra)+"]\n")
	fakeBwrap(t, "exit 0")
	code, out := doctor(t, lane)
	failing := lines(out, "FAIL")
	if code != 1 || len(failing) != 1 || !strings.Contains(failing[0], "the sandbox runs a trial") ||
		!strings.Contains(out, extra) || !strings.Contains(out, "the project's main checkout") {
		t.Fatalf("code %d\n%s", code, out)
	}
}
