package view

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board"
)

func TestWorkOf(t *testing.T) {
	for _, c := range []struct{ tool, command, want string }{
		{"Read", "", WorkRead},
		{"Grep", "", WorkRead},
		{"Edit", "", WorkEdit},
		{"Write", "", WorkEdit},
		{"Skill", "", WorkRun},
		{"Bash", "cd widget; grep -rn 'a > b; go test' . 2>/dev/null | head -5", WorkRead},
		{"Bash", "git diff --stat", WorkRead},
		{"Bash", "go test ./widget 2>&1 | grep FAIL", WorkTest},
		{"Bash", "env -u REX_BLOCK GOFLAGS=-count=1 go test ./widget", WorkTest},
		{"Bash", "npm run lint", WorkTest},
		{"Bash", "cat > a.go <<'EOF'\ngo test ./...\nEOF\n", WorkRun},
		{"Bash", "cat > a.go <<'EOF'\nx\nEOF\ngo vet ./...", WorkTest},
		{"Bash", "git commit -m 'test: go test'", WorkRun},
		{"Bash", "sed -i s/a/b/ a.go", WorkRun},
	} {
		if got := workOf(c.tool, c.command, false); got != c.want {
			t.Errorf("%s %q is %s, want %s", c.tool, c.command, got, c.want)
		}
	}
	if got := workOf("Bash", "./check.sh", true); got != WorkTest {
		t.Errorf("the verify command is %s", got)
	}
}

func TestRunsCommit(t *testing.T) {
	for command, want := range map[string]bool{
		"git add -A && git commit -m \"feat: a row\n\nper widget\"":   true,
		"git -c core.hooksPath=x commit -F - <<'EOF'\nfeat: a\nEOF\n": true,
		"git log --grep commit":                 false,
		"echo 'then git commit'":                false,
		"cat > n <<EOF\ngit commit -m x\nEOF\n": false,
	} {
		if got := runsCommit(command); got != want {
			t.Errorf("runsCommit(%q) = %v", command, got)
		}
	}
}

func TestWorkStaysParallelToCallsPastTheCut(t *testing.T) {
	l := newVerifyLane(t, board.InProgress, verifyBlock)
	var b strings.Builder
	for i := range maxCalls + 1 {
		b.WriteString(bashCall("10:00", fmt.Sprint("r", i), "ls") + "\n")
	}
	b.WriteString(bashCall("11:00", "t1", "go test ./widget"))
	l.stream(b.String())
	r := factsItem(t, l.view(), "PVTI_a").Telemetry
	if len(r.Calls) != maxCalls || len(r.Work) != maxCalls {
		t.Fatalf("%d calls, %d kinds of work, want %d of both", len(r.Calls), len(r.Work), maxCalls)
	}
	if got, want := r.Work[maxCalls-2:], []string{WorkRead, WorkTest}; !reflect.DeepEqual(got, want) {
		t.Errorf("last work %q, want %q", got, want)
	}
}
