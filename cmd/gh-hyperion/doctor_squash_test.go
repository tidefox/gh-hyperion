package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidefox/gh-hyperion/internal/board/boardtest"
)

const squashRulesJSON = `[
	{"type": "pull_request", "ruleset_id": 1, "parameters": {
		"allowed_merge_methods": ["squash"],
		"required_approving_review_count": 1,
		"dismiss_stale_reviews_on_push": true
	}},
	{"type": "required_status_checks", "ruleset_id": 1, "parameters": {
		"required_status_checks": [{"context": "test"}]
	}}
]`

func setupDoctorSquash(t *testing.T, mergeAuto, appRepoJSON, userRepoJSON, rulesJSON string) string {
	t.Helper()
	lane, _, _, fakes := doctorHost(t)
	adapter := doctorAdapter
	if mergeAuto == "" {
		adapter = strings.Replace(adapter, "[merge]\nauto = \"rebase\"\n", "", 1)
	} else {
		adapter = strings.Replace(adapter, `auto = "rebase"`, `auto = "`+mergeAuto+`"`, 1)
	}
	if err := os.WriteFile(filepath.Join(lane, ".hyperion.toml"), []byte(adapter), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/acme/widgets":
			switch bearer {
			case fakeToken:
				w.Write([]byte(appRepoJSON))
				return
			case boardtest.Token:
				w.Write([]byte(userRepoJSON))
				return
			default:
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		case "GET /repos/acme/widgets/rules/branches/main":
			if rulesJSON != "" {
				if bearer != fakeToken {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Write([]byte(rulesJSON))
				return
			}
		}
		fakes.repo.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	old := apiBase
	apiBase = srv.URL
	t.Cleanup(func() { apiBase = old })
	return lane
}

func TestDoctorSquashPassesWithPRTitleAndCommitMessages(t *testing.T) {
	repoJSON := `{
		"default_branch": "main",
		"allow_auto_merge": true,
		"allow_rebase_merge": false,
		"allow_squash_merge": true,
		"allow_merge_commit": false,
		"squash_merge_commit_title": "PR_TITLE",
		"squash_merge_commit_message": "COMMIT_MESSAGES"
	}`
	lane := setupDoctorSquash(t, "squash", repoJSON, repoJSON, squashRulesJSON)
	code, out := doctor(t, lane)
	if code != 0 || len(lines(out, "FAIL")) != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	for _, want := range []string{
		"ok    acme/widgets squash commit title is the pull request title (PR_TITLE)",
		"ok    acme/widgets squash commit message carries the commit messages (COMMIT_MESSAGES)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q\n%s", want, out)
		}
	}
}

func TestDoctorSquashFailsWhenTitleOrMessageDropsTitleOrTrailers(t *testing.T) {
	cases := map[string]struct {
		repoJSON  string
		wantFails []string
		wantFixes []string
	}{
		"title COMMIT_OR_PR_TITLE": {
			repoJSON: `{
				"default_branch": "main",
				"allow_auto_merge": true,
				"allow_rebase_merge": false,
				"allow_squash_merge": true,
				"allow_merge_commit": false,
				"squash_merge_commit_title": "COMMIT_OR_PR_TITLE",
				"squash_merge_commit_message": "COMMIT_MESSAGES"
			}`,
			wantFails: []string{"acme/widgets squash commit title is the pull request title (now: COMMIT_OR_PR_TITLE)"},
			wantFixes: []string{"Pull request title and commit details", "PR_TITLE"},
		},
		"message BLANK": {
			repoJSON: `{
				"default_branch": "main",
				"allow_auto_merge": true,
				"allow_rebase_merge": false,
				"allow_squash_merge": true,
				"allow_merge_commit": false,
				"squash_merge_commit_title": "PR_TITLE",
				"squash_merge_commit_message": "BLANK"
			}`,
			wantFails: []string{"acme/widgets squash commit message carries the commit messages (now: BLANK)"},
			wantFixes: []string{"Pull request title and commit details", "trailers"},
		},
		"message PR_BODY": {
			repoJSON: `{
				"default_branch": "main",
				"allow_auto_merge": true,
				"allow_rebase_merge": false,
				"allow_squash_merge": true,
				"allow_merge_commit": false,
				"squash_merge_commit_title": "PR_TITLE",
				"squash_merge_commit_message": "PR_BODY"
			}`,
			wantFails: []string{"acme/widgets squash commit message carries the commit messages (now: PR_BODY)"},
			wantFixes: []string{"Pull request title and commit details", "trailers"},
		},
		"both wrong": {
			repoJSON: `{
				"default_branch": "main",
				"allow_auto_merge": true,
				"allow_rebase_merge": false,
				"allow_squash_merge": true,
				"allow_merge_commit": false,
				"squash_merge_commit_title": "COMMIT_OR_PR_TITLE",
				"squash_merge_commit_message": "BLANK"
			}`,
			wantFails: []string{
				"acme/widgets squash commit title is the pull request title (now: COMMIT_OR_PR_TITLE)",
				"acme/widgets squash commit message carries the commit messages (now: BLANK)",
			},
			wantFixes: []string{"Pull request title and commit details", "trailers"},
		},
		"squash fields omitted": {
			repoJSON: `{
				"default_branch": "main",
				"allow_auto_merge": true,
				"allow_rebase_merge": false,
				"allow_squash_merge": true,
				"allow_merge_commit": false
			}`,
			wantFails: []string{
				"acme/widgets squash commit title is the pull request title",
				"acme/widgets squash commit message carries the commit messages",
			},
			wantFixes: []string{"could not be read", "squash_merge_commit_title", "squash_merge_commit_message"},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			lane := setupDoctorSquash(t, "squash", tc.repoJSON, tc.repoJSON, squashRulesJSON)
			code, out := doctor(t, lane)
			if code != 1 {
				t.Fatalf("code = %d, want 1\n%s", code, out)
			}
			failing := lines(out, "FAIL")
			if len(failing) != len(tc.wantFails) {
				t.Fatalf("got %d FAIL lines %q, want %d\n%s", len(failing), failing, len(tc.wantFails), out)
			}
			for i, want := range tc.wantFails {
				if !strings.Contains(failing[i], want) {
					t.Errorf("FAIL[%d] = %q, want %q\n%s", i, failing[i], want, out)
				}
			}
			for _, wantFix := range tc.wantFixes {
				if !strings.Contains(out, wantFix) {
					t.Errorf("output missing fix text %q\n%s", wantFix, out)
				}
			}
		})
	}
}

func TestDoctorSquashFallsBackToBoardTokenForSquashFields(t *testing.T) {
	appRepo := `{
		"default_branch": "main",
		"allow_auto_merge": true,
		"allow_rebase_merge": false,
		"allow_squash_merge": true,
		"allow_merge_commit": false
	}`
	userRepo := `{
		"default_branch": "main",
		"allow_auto_merge": true,
		"allow_rebase_merge": false,
		"allow_squash_merge": true,
		"allow_merge_commit": false,
		"squash_merge_commit_title": "PR_TITLE",
		"squash_merge_commit_message": "COMMIT_MESSAGES"
	}`
	lane := setupDoctorSquash(t, "squash", appRepo, userRepo, squashRulesJSON)
	code, out := doctor(t, lane)
	if code != 0 || len(lines(out, "FAIL")) != 0 {
		t.Fatalf("code %d\n%s", code, out)
	}
	if !strings.Contains(out, "ok    acme/widgets squash commit title is the pull request title (PR_TITLE)") ||
		!strings.Contains(out, "ok    acme/widgets squash commit message carries the commit messages (COMMIT_MESSAGES)") {
		t.Fatalf("missing squash ok lines\n%s", out)
	}
}

func TestDoctorSquashSkippedForRebaseMergeAndUnset(t *testing.T) {
	cases := map[string]struct {
		method string
		repo   string
		rules  string
	}{
		"rebase": {
			method: "rebase",
			repo: `{
				"default_branch": "main",
				"allow_auto_merge": true,
				"allow_rebase_merge": true,
				"allow_squash_merge": false,
				"allow_merge_commit": false,
				"squash_merge_commit_title": "COMMIT_OR_PR_TITLE",
				"squash_merge_commit_message": "BLANK"
			}`,
			rules: `[
				{"type": "pull_request", "ruleset_id": 1, "parameters": {
					"allowed_merge_methods": ["rebase"],
					"required_approving_review_count": 1,
					"dismiss_stale_reviews_on_push": true
				}},
				{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
			]`,
		},
		"merge": {
			method: "merge",
			repo: `{
				"default_branch": "main",
				"allow_auto_merge": true,
				"allow_rebase_merge": false,
				"allow_squash_merge": false,
				"allow_merge_commit": true
			}`,
			rules: `[
				{"type": "pull_request", "ruleset_id": 1, "parameters": {
					"allowed_merge_methods": ["merge"],
					"required_approving_review_count": 1,
					"dismiss_stale_reviews_on_push": true
				}},
				{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
			]`,
		},
		"unset": {
			method: "",
			repo: `{
				"default_branch": "main",
				"allow_auto_merge": false,
				"allow_rebase_merge": false,
				"allow_squash_merge": true,
				"allow_merge_commit": false,
				"squash_merge_commit_title": "COMMIT_OR_PR_TITLE",
				"squash_merge_commit_message": "BLANK"
			}`,
			rules: `[
				{"type": "required_status_checks", "ruleset_id": 1, "parameters": {"required_status_checks": [{"context": "test"}]}}
			]`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			lane := setupDoctorSquash(t, tc.method, tc.repo, tc.repo, tc.rules)
			code, out := doctor(t, lane)
			if code != 0 || len(lines(out, "FAIL")) != 0 {
				t.Fatalf("code %d\n%s", code, out)
			}
			if strings.Contains(out, "squash commit title") || strings.Contains(out, "squash commit message") {
				t.Fatalf("doctor checked squash settings for method %q\n%s", tc.method, out)
			}
		})
	}
}
