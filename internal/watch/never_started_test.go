package watch

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// edited answers every query with testdata/pr_never_started.json after the replacements.
type edited struct {
	t    *testing.T
	with *strings.Replacer
}

func (e edited) GraphQL(_ context.Context, _ string, _ map[string]any, out any) error {
	b, err := os.ReadFile("testdata/pr_never_started.json")
	if err != nil {
		e.t.Fatal(err)
	}
	var env struct{ Data json.RawMessage }
	if err := json.Unmarshal([]byte(e.with.Replace(string(b))), &env); err != nil {
		e.t.Fatal(err)
	}
	return json.Unmarshal(env.Data, out)
}

func neverStartedVerdict(t *testing.T, oldnew ...string) Verdict {
	t.Helper()
	s, err := Fetch(context.Background(), edited{t, strings.NewReplacer(oldnew...)}, "acme", "widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	return Evaluate(s, limits, Since{Time: t0, Source: "push"}, t0.Add(time.Minute))
}

func TestAJobThatNeverStartedIsInfrastructure(t *testing.T) {
	v := neverStartedVerdict(t)
	if v.Verdict != Red || v.Kind != KindCIInfra || len(v.Failing) != 2 {
		t.Fatalf("verdict %+v", v)
	}
	want := "CI did not run: The job was not started because recent account payments have failed"
	if !strings.HasPrefix(v.Reason, want) || !strings.HasSuffix(v.Reason, "(build, lint)") || len(v.Reason) > 200 {
		t.Errorf("reason %q", v.Reason)
	}
	for _, f := range v.Failing {
		if f.Kind != KindCIInfra || f.Log != "" || f.JobID != 0 || f.NeverStarted == "" {
			t.Errorf("failing %+v", f)
		}
	}
}

func TestAFailureThatIsNotANeverStartedJobStaysCIFailed(t *testing.T) {
	for name, oldnew := range map[string][]string{
		"it has steps":       {`"totalCount": 0`, `"totalCount": 3`},
		"steps not reported": {`"steps": {"totalCount": 0},`, ``},
		"another app":        {`"github-actions"`, `"acme-ci"`},
		"no app":             {`{"app": {"slug": "github-actions"}}`, `{"app": null}`},
		"another annotation": {"The job was not started", "Process completed with exit code 1"},
		"timed out":          {`"FAILURE"`, `"TIMED_OUT"`},
	} {
		if v := neverStartedVerdict(t, oldnew...); v.Verdict != Red || v.Kind != KindCIFailed {
			t.Errorf("%s: %s %s", name, v.Verdict, v.Kind)
		}
	}
	s := Snapshot{State: "open", Checks: []Check{statusCheck("ci/build", "failure", "", "The job was not started", t0, false)}}
	if v := Evaluate(s, limits, Since{Time: t0}, t0); v.Kind != KindCIFailed {
		t.Errorf("a commit status: %+v", v)
	}
}

func TestAFailedJobBesideNeverStartedOnesIsStillCIFailed(t *testing.T) {
	never := Check{Name: "build", Source: "check_run", Status: "completed", Conclusion: "failure", NeverStarted: "The job was not started because of billing"}
	failed := Check{Name: "test", Source: "check_run", Status: "completed", Conclusion: "failure"}
	cancelled := Check{Name: "docs", Source: "check_run", Status: "completed", Conclusion: "cancelled"}
	for _, c := range []struct {
		name   string
		checks []Check
		kind   string
	}{
		{"never started first", []Check{never, failed}, KindCIFailed},
		{"failed first", []Check{failed, never}, KindCIFailed},
		{"with a cancelled one", []Check{never, cancelled}, KindCIInfra},
	} {
		v := Evaluate(Snapshot{State: "open", Checks: c.checks}, limits, Since{Time: t0}, t0)
		if v.Kind != c.kind {
			t.Errorf("%s: kind %s, want %s", c.name, v.Kind, c.kind)
		}
	}
}

// The annotation is GitHub's text, but still data: one line, no control characters, cut short.
func TestTheAnnotationIsCutToOneLine(t *testing.T) {
	v := neverStartedVerdict(t, "Please check", `\n\u001b[31mPlease\u0007 check `+strings.Repeat("x", 500))
	got := v.Failing[0].NeverStarted
	if strings.ContainsAny(got, "\n\x1b\x07") || len([]rune(got)) > 140 {
		t.Errorf("annotation %q", got)
	}
}
