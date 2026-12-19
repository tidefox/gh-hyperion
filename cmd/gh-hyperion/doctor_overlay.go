package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/adapter"
)

// hostOverlay prints one info line naming the host overlay file doctor's adapter read and the
// host keys it set (ADR 0019). It prints nothing when the host has no overlay, and never
// fails the run: a bad overlay already fails "the adapter loads", with the key named.
func hostOverlay(a *adapter.Adapter, stdout io.Writer) {
	if a.Overlay == "" {
		return
	}
	fmt.Fprintf(stdout, "info  host overlay: %s sets %s\n", a.Overlay, strings.Join(a.OverlayKeys(), ", "))
}
