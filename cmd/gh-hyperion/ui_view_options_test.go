package main

import (
	"testing"

	"github.com/tidefox/gh-hyperion/internal/adapter"
)

// The view tells a lane's verify by the command the lane was told to run, {root} expanded.
func TestUIViewOptionsCarryTheExpandedVerify(t *testing.T) {
	root := t.TempDir()
	a := &adapter.Adapter{}
	a.Project.Name, a.Commands.Verify = "acme-widgets", "{root}/check.sh all"
	want, err := adapter.ExpandRoot(a.Commands.Verify, root)
	if err != nil {
		t.Fatal(err)
	}
	if o := uiViewOptions(a, root); o.Project != "acme-widgets" || o.Verify != want || want == a.Commands.Verify {
		t.Errorf("options = %+v, want verify %q", o, want)
	}
}
