package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// serveBaseRules replaces the GET /rules/branches/main response on apiBase with raw JSON
// while forwarding every other request to fakes.repo.
func serveBaseRules(t *testing.T, fakes *doctorFakes, rulesJSON string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/repos/acme/widgets/rules/branches/main" {
			if r.Header.Get("Authorization") != "Bearer "+fakeToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Write([]byte(rulesJSON))
			return
		}
		fakes.repo.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
}

func TestDoctorReviewFailsWithoutRequiredReview(t *testing.T) {
	t.Run("pull request rule with zero approvals and no code owner review", func(t *testing.T) {
		lane, _, _, fakes := doctorHost(t)
		serveBaseRules(t, fakes, `[
			{"type": "pull_request", "ruleset_id": 1, "parameters": {
				"allowed_merge_methods": ["rebase"],
				"required_approving_review_count": 0,
				"require_code_owner_review": false,
				"dismiss_stale_reviews_on_push": true,
				"require_last_push_approval": false
			}},
			{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
		]`)

		code, out := doctor(t, lane)
		if code != 1 {
			t.Fatalf("code %d, want 1\n%s", code, out)
		}
		failing := lines(out, "FAIL")
		if len(failing) != 1 || !strings.Contains(failing[0], "main requires a pull request review") {
			t.Fatalf("want only review rule to fail, got %q\n%s", failing, out)
		}
		after := out[strings.Index(out, failing[0]):]
		for _, want := range []string{
			"fix:",
			"0 approving reviews",
			"code owner review",
			"at least 1 approving review",
			"Rulesets",
		} {
			if !strings.Contains(after, want) {
				t.Errorf("fix under %q does not name %q\n%s", failing[0], want, out)
			}
		}
		if !strings.Contains(out, "ok    main requires fresh approval after new commits (dismiss stale reviews on push)") {
			t.Errorf("expected stale-approval rule to pass\n%s", out)
		}
	})

	t.Run("no pull request rule on base branch", func(t *testing.T) {
		lane, _, _, fakes := doctorHost(t)
		serveBaseRules(t, fakes, `[
			{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
		]`)

		code, out := doctor(t, lane)
		if code != 1 {
			t.Fatalf("code %d, want 1\n%s", code, out)
		}
		failing := lines(out, "FAIL")
		if len(failing) != 2 {
			t.Fatalf("want both review and stale-approval rules to fail, got %q\n%s", failing, out)
		}
		if !strings.Contains(failing[0], "main requires a pull request review") {
			t.Errorf("first failure = %q, want review rule\n%s", failing[0], out)
		}
		if !strings.Contains(failing[1], "main requires fresh approval after new commits") {
			t.Errorf("second failure = %q, want stale-approval rule\n%s", failing[1], out)
		}
		if !strings.Contains(out, "no pull request rule") {
			t.Errorf("fix should report that no pull request rule was found\n%s", out)
		}
	})
}

func TestDoctorReviewFailsWithoutStaleApprovalRule(t *testing.T) {
	lane, _, _, fakes := doctorHost(t)
	serveBaseRules(t, fakes, `[
		{"type": "pull_request", "ruleset_id": 1, "parameters": {
			"allowed_merge_methods": ["rebase"],
			"required_approving_review_count": 1,
			"require_code_owner_review": false,
			"dismiss_stale_reviews_on_push": false,
			"require_last_push_approval": false
		}},
		{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
	]`)

	code, out := doctor(t, lane)
	if code != 1 {
		t.Fatalf("code %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "ok    main requires a pull request review (1 approving review)") {
		t.Errorf("expected required review rule to pass\n%s", out)
	}
	failing := lines(out, "FAIL")
	if len(failing) != 1 || !strings.Contains(failing[0], "main requires fresh approval after new commits") {
		t.Fatalf("want only stale-approval rule to fail, got %q\n%s", failing, out)
	}
	after := out[strings.Index(out, failing[0]):]
	for _, want := range []string{
		"fix:",
		"neither enabled",
		"Dismiss stale pull request approvals when new commits are pushed",
		"Require approval of the most recent reviewable push",
	} {
		if !strings.Contains(after, want) {
			t.Errorf("fix under %q does not name %q\n%s", failing[0], want, out)
		}
	}
}

func TestDoctorReviewPassesWhenBothRulesPresent(t *testing.T) {
	for name, tc := range map[string]struct {
		rules      string
		wantReview string
		wantStale  string
	}{
		"approving review and dismiss stale": {
			rules: `[
				{"type": "pull_request", "ruleset_id": 1, "parameters": {
					"allowed_merge_methods": ["rebase"],
					"required_approving_review_count": 1,
					"dismiss_stale_reviews_on_push": true
				}},
				{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
			]`,
			wantReview: "ok    main requires a pull request review (1 approving review)",
			wantStale:  "ok    main requires fresh approval after new commits (dismiss stale reviews on push)",
		},
		"code owner review and last push approval": {
			rules: `[
				{"type": "pull_request", "ruleset_id": 1, "parameters": {
					"allowed_merge_methods": ["rebase"],
					"required_approving_review_count": 0,
					"require_code_owner_review": true,
					"require_last_push_approval": true
				}},
				{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
			]`,
			wantReview: "ok    main requires a pull request review (code owner review)",
			wantStale:  "ok    main requires fresh approval after new commits (require approval of the most recent push)",
		},
		"multiple approvals, code owner, and both stale-approval options": {
			rules: `[
				{"type": "pull_request", "ruleset_id": 1, "parameters": {
					"allowed_merge_methods": ["rebase"],
					"required_approving_review_count": 2,
					"require_code_owner_review": true,
					"dismiss_stale_reviews_on_push": true,
					"require_last_push_approval": true
				}},
				{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
			]`,
			wantReview: "ok    main requires a pull request review (2 approving reviews, code owner review)",
			wantStale:  "ok    main requires fresh approval after new commits (dismiss stale reviews on push, require approval of the most recent push)",
		},
		"satisfied across separate pull request rulesets": {
			rules: `[
				{"type": "pull_request", "ruleset_id": 1, "parameters": {
					"allowed_merge_methods": ["rebase"],
					"required_approving_review_count": 1
				}},
				{"type": "pull_request", "ruleset_id": 2, "parameters": {
					"require_last_push_approval": true
				}},
				{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
			]`,
			wantReview: "ok    main requires a pull request review (1 approving review)",
			wantStale:  "ok    main requires fresh approval after new commits (require approval of the most recent push)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			lane, _, _, fakes := doctorHost(t)
			serveBaseRules(t, fakes, tc.rules)

			code, out := doctor(t, lane)
			if code != 0 || len(lines(out, "FAIL")) != 0 {
				t.Fatalf("code %d\n%s", code, out)
			}
			if !strings.Contains(out, tc.wantReview) {
				t.Errorf("missing %q\n%s", tc.wantReview, out)
			}
			if !strings.Contains(out, tc.wantStale) {
				t.Errorf("missing %q\n%s", tc.wantStale, out)
			}
		})
	}
}

func TestDoctorReviewSkippedWhenMergeAutoUnset(t *testing.T) {
	lane, _, _, fakes := doctorHost(t)
	noAuto := strings.Replace(doctorAdapter, "[merge]\nauto = \"rebase\"\n", "", 1)
	if err := os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(noAuto), 0o644); err != nil {
		t.Fatal(err)
	}
	serveBaseRules(t, fakes, `[
		{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
	]`)

	code, out := doctor(t, lane)
	if code != 0 || len(lines(out, "FAIL")) != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	for _, forbidden := range []string{
		"requires a pull request review",
		"requires fresh approval",
	} {
		if strings.Contains(out, forbidden) {
			t.Errorf("doctor checked review rules with merge.auto unset: found %q\n%s", forbidden, out)
		}
	}
}
