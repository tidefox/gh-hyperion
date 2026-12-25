package main

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/journal"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// pushRun runs hyp push and returns its exit code and both streams.
func pushRun(args ...string) (code int, out, errb string) {
	var o, e bytes.Buffer
	code = run(append([]string{"push"}, args...), &o, &e)
	return code, o.String(), e.String()
}

// A pull request hyp push opens is armed the way hyp automerge arms it, with the method
// merge.auto names on the default branch, and the push says so.
func TestPushArmsAutoMergeOnANewPullRequest(t *testing.T) {
	for method, enum := range map[string]string{"squash": "SQUASH", "merge": "MERGE", "rebase": "REBASE"} {
		t.Run(method, func(t *testing.T) {
			dir, api, gql := automergeProject(t, `auto = "`+method+`"`)
			code, out, errb := pushRun("-C", dir)
			if code != 0 {
				t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
			}
			if want := []map[string]any{{"id": "PR_kwDOacme5", "method": enum}}; !reflect.DeepEqual(gql.armed, want) {
				t.Fatalf("armed %v, want %v", gql.armed, want)
			}
			if !strings.Contains(out, "opened #5") || !strings.Contains(out, "acme/widgets#5: auto-merge is on ("+method+")") {
				t.Errorf("out %q", out)
			}
			// The adapter is read with the token that opened the pull request; only the arm
			// needs contents write, so it is the one extra token.
			wantPerms := []map[string]any{
				{"contents": "write", "pull_requests": "read", "metadata": "read"},
				{"pull_requests": "write", "contents": "read", "metadata": "read"},
				automergePerms[0],
			}
			if !reflect.DeepEqual(api.perms, wantPerms) || api.revoked != 3 {
				t.Errorf("tokens %v revoked %d, want %v and 3", api.perms, api.revoked, wantPerms)
			}
			if strings.Contains(out+errb, fakeToken) {
				t.Fatal("the token reached the output")
			}
		})
	}
}

// With merge.auto unset, or no adapter on the default branch, nothing is armed, no token
// that can merge is minted and nothing is reported as an error.
func TestPushArmsNothingWithoutMergeAuto(t *testing.T) {
	for name, merge := range map[string]string{"unset": "", "no adapter": noAdapter} {
		t.Run(name, func(t *testing.T) {
			dir, api, gql := automergeProject(t, merge)
			code, out, errb := pushRun("-C", dir)
			if code != 0 || errb != "" {
				t.Fatalf("code %d\nout: %s\nerr: %q", code, out, errb)
			}
			if len(gql.armed) != 0 || gql.queries != 0 {
				t.Errorf("armed %v after %d queries", gql.armed, gql.queries)
			}
			if len(api.perms) != 2 || api.revoked != 2 {
				t.Errorf("tokens %v revoked %d, want the push's two", api.perms, api.revoked)
			}
			if strings.Contains(out, "automerge") {
				t.Errorf("out %q", out)
			}
		})
	}
}

// GitHub's refusal is printed and does not fail the push.
func TestPushArmFailureIsReportedAndPushStands(t *testing.T) {
	dir, api, gql := automergeProject(t, `auto = "squash"`)
	gql.reject = "Auto merge is not allowed for this repository"
	code, out, errb := pushRun("-C", dir)
	if code != 0 {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
	}
	if !strings.Contains(out, "opened #5") {
		t.Errorf("out %q", out)
	}
	if !strings.Contains(errb, "push: warning: auto-merge was not armed on #5") || !strings.Contains(errb, gql.reject) {
		t.Errorf("err %q", errb)
	}
	if len(gql.armed) != 0 || api.revoked != len(api.perms) {
		t.Errorf("armed %v, minted %d tokens, revoked %d", gql.armed, len(api.perms), api.revoked)
	}
}

// A default-branch adapter that does not parse is a warning too, not a refusal to push.
func TestPushArmWarnsOnAnInvalidAdapter(t *testing.T) {
	dir, _, gql := automergeProject(t, `auto = "squash"`)
	// TOML that does not decode refuses the push before this (push_deny_test.go).
	gql.adapter = "[merge]\nauto = \"squash\"\n" // no board and no verify
	code, out, errb := pushRun("-C", dir)
	if code != 0 || !strings.Contains(out, "opened #5") || !strings.Contains(errb, "auto-merge was not armed on #5") {
		t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
	}
	if len(gql.armed) != 0 {
		t.Errorf("armed %v", gql.armed)
	}
}

// --no-automerge opens the pull request and leaves it unarmed, without reading anything for
// it: the one read of the adapter is for push.deny_list.
func TestPushNoAutomergeSkipsArming(t *testing.T) {
	dir, api, gql := automergeProject(t, `auto = "squash"`)
	code, out, errb := pushRun("-C", dir, "--no-automerge")
	if code != 0 || errb != "" || !strings.Contains(out, "opened #5") {
		t.Fatalf("code %d\nout: %s\nerr: %q", code, out, errb)
	}
	if len(gql.armed) != 0 || gql.queries != 0 || len(gql.refs) != 1 || len(api.perms) != 2 {
		t.Errorf("armed %v, queries %d, adapter reads %v, tokens %v", gql.armed, gql.queries, gql.refs, api.perms)
	}
}

// A push that updates an open pull request does not arm it: only a new one is armed, and a
// pull request someone disarmed stays that way.
func TestPushArmsOnlyWhenItOpens(t *testing.T) {
	dir, api, gql := automergeProject(t, `auto = "squash"`)
	if code, _, errb := pushRun("-C", dir); code != 0 || len(gql.armed) != 1 {
		t.Fatalf("first push: code %d, armed %v, err %s", code, gql.armed, errb)
	}
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "fix: another commit")
	gql.armed, gql.queries = nil, 0
	minted := len(api.perms)
	code, out, errb := pushRun("-C", dir)
	if code != 0 || !strings.Contains(out, "updated #5") || errb != "" {
		t.Fatalf("second push: code %d\nout: %s\nerr: %q", code, out, errb)
	}
	// The push's own two tokens, and none that can merge.
	if len(gql.armed) != 0 || gql.queries != 0 || len(api.perms)-minted != 2 {
		t.Errorf("armed %v after %d queries, %d tokens", gql.armed, gql.queries, len(api.perms)-minted)
	}
}

// The foreman arms a pull request after hyp push has: GitHub says it is already on, which is
// said and is not an error.
func TestAutomergeAfterPushArmedIt(t *testing.T) {
	dir, _, gql := automergeProject(t, `auto = "squash"`)
	if code, _, errb := pushRun("-C", dir); code != 0 || len(gql.armed) != 1 {
		t.Fatalf("push: code %d, armed %v, err %s", code, gql.armed, errb)
	}
	gql.pr = mergePR("OPEN", botPR, "Bot", "acme/widgets", true)
	var out, errb bytes.Buffer
	if code := run([]string{"automerge", "-C", dir, "--item", "PVTI_x", "5"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "already on") {
		t.Fatalf("code %d, out %q, err %q", code, &out, &errb)
	}
	if len(gql.armed) != 1 {
		t.Errorf("armed %v, want only the push's", gql.armed)
	}
}

// In a lane the arm is journaled as hyp automerge --item journals it, which is what keeps the
// foreman from arming again, and a failure is journaled as automerge_failed.
func TestPushJournalsTheArm(t *testing.T) {
	for _, c := range []struct {
		name, reject, kind string
	}{
		{"armed", "", lanerec.KindAutoMerge},
		{"refused", "Auto merge is not allowed", lanerec.KindAutoMergeFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			laneDir, _, api := scanLane(t, "")
			gql := &fakeMerge{pr: mergePR("OPEN", botPR, "Bot", "acme/widgets", false), adapter: defaultAdapter(`auto = "squash"`), reject: c.reject}
			serveMerge(t, api, gql)
			if code, out, errb := pushRun("-C", laneDir); code != 0 {
				t.Fatalf("code %d\nout: %s\nerr: %s", code, out, errb)
			}
			jr, _ := journal.New("")
			es, err := jr.Read("acme-widgets", "PVTI_x")
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, e := range nonVerifyEntries(es) {
				kinds = append(kinds, e.Kind)
				if e.Kind == c.kind && e.Fields["pr"] != float64(5) {
					t.Errorf("entry %+v", e)
				}
			}
			slices.Sort(kinds)
			if want := []string{c.kind, lanerec.KindPush}; !slices.Equal(kinds, want) {
				t.Fatalf("journal kinds %v, want %v", kinds, want)
			}
		})
	}
}
