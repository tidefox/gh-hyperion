package repo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The Lua cannot be run without Rex, so this holds the shape that matters: log() still prints,
// also appends to foreman.log in the state directory, and a write failure is reported once and
// drops the file instead of stopping the foreman. `rex do rex/foreman.lua once=true dry=true`
// shows the file being written.
func TestForemanAppendsLogToStateDirectory(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("rex", "foreman.lua"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "local function log(...)")
	j := strings.Index(src, "local function die(")
	if i < 0 || j < i {
		t.Fatal("no log() before die() in rex/foreman.lua")
	}
	body := src[i:j]
	for _, want := range []string{"print(line)", "log_file:write(", "pcall(", "log_file_failed", "log_file = nil"} {
		if !strings.Contains(body, want) {
			t.Errorf("log() must contain %q", want)
		}
	}
	if strings.Count(body, "cannot write foreman.log") != 1 {
		t.Error("log() must print the write failure in one place, once")
	}
	if strings.Index(body, "print(line)") > strings.Index(body, "log_file:write(") {
		t.Error("log() must print before it writes the file")
	}
	for _, want := range []string{`"mkdir", "-p"`, `"/foreman.log", "a"`, "XDG_STATE_HOME", "setup_log_file()"} {
		if !strings.Contains(src, want) {
			t.Errorf("rex/foreman.lua must contain %q", want)
		}
	}
}

func TestDocsNameForemanLog(t *testing.T) {
	for _, f := range []string{"docs/adapter.md", "docs/exit-test.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "foreman.log") {
			t.Errorf("%s must name foreman.log", f)
		}
	}
}
