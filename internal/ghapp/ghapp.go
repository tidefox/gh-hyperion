// Package ghapp acts as a GitHub App: it signs the App's JWT, finds the App's installation
// on a repository, and mints installation tokens narrowed to one repository and the
// permissions one act needs (docs/adr/0003-agent-credentials.md). A token is never logged,
// never put in a URL or a command line, and is revoked when the act is done.
package ghapp

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// DefaultAPI is GitHub's REST API.
const DefaultAPI = "https://api.github.com"

// apiVersion pins the REST API version the requests are written against.
const apiVersion = "2026-03-10"

// LoadKey reads the App's private key: PKCS#1, as GitHub downloads it, or PKCS#8.
func LoadKey(path string) (*rsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("app key: %w", err)
	}
	return ParseKey(b)
}

// ParseKey parses a PEM-encoded RSA private key, PKCS#1 or PKCS#8.
func ParseKey(b []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("app key: no PEM block")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("app key: not an RSA private key in PKCS#1 or PKCS#8")
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("app key: not an RSA key")
	}
	return rk, nil
}

// App is a GitHub App, identified by its App ID and private key.
type App struct {
	ID   string
	Key  *rsa.PrivateKey
	API  string       // REST base URL; DefaultAPI when empty
	HTTP *http.Client // http.DefaultClient when nil
	Now  func() time.Time
}

func (a *App) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// JWT signs a token that authenticates as the App itself, valid for nine minutes (GitHub
// allows ten) and dated a minute back to absorb clock drift.
func (a *App) JWT() (string, error) {
	if a.ID == "" || a.Key == nil {
		return "", errors.New("app: ID and key are required")
	}
	now := a.now()
	header := b64json(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims := b64json(map[string]any{
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": a.ID,
	})
	signed := header + "." + claims
	sum := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.Key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("app: sign JWT: %w", err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func b64json(v any) string {
	b, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Installed is one of the App's installations: on which account, on all its repositories or
// selected ones, and with which permissions.
type Installed struct {
	ID          int64             `json:"id"`
	AppSlug     string            `json:"app_slug"`
	Selection   string            `json:"repository_selection"`
	Permissions map[string]string `json:"permissions"`
	Account     struct {
		Login string `json:"login"`
	} `json:"account"`
}

// Explain says which App the key belongs to and where it is installed, for an operator
// whose installation lookup failed. Neither is secret.
func (a *App) Explain(ctx context.Context) string {
	jwt, err := a.JWT()
	if err != nil {
		return err.Error()
	}
	c := a.client(jwt)
	var me struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
	}
	if err := c.do(ctx, http.MethodGet, "/app", nil, &me); err != nil {
		return fmt.Sprintf("the key and App ID %s were not accepted: %v", a.ID, err)
	}
	var inst []Installed
	if err := c.do(ctx, http.MethodGet, "/app/installations", nil, &inst); err != nil {
		return fmt.Sprintf("App %s (ID %d): installations: %v", me.Slug, me.ID, err)
	}
	if len(inst) == 0 {
		return fmt.Sprintf("App %s (ID %d) is not installed anywhere: install it from the App's settings page", me.Slug, me.ID)
	}
	var where []string
	for _, i := range inst {
		where = append(where, fmt.Sprintf("%s (%s repositories)", i.Account.Login, i.Selection))
	}
	return fmt.Sprintf("App %s (ID %d) is installed on: %s; add the repository to its installation",
		me.Slug, me.ID, strings.Join(where, ", "))
}

// Installation returns the ID of the App's installation that covers owner/repo.
func (a *App) Installation(ctx context.Context, owner, repo string) (int64, error) {
	in, err := a.InstallationOn(ctx, owner, repo)
	return in.ID, err
}

// InstallationOn describes the App's installation that covers owner/repo.
func (a *App) InstallationOn(ctx context.Context, owner, repo string) (Installed, error) {
	var in Installed
	jwt, err := a.JWT()
	if err != nil {
		return in, err
	}
	if err := a.client(jwt).do(ctx, http.MethodGet, "/repos/"+esc(owner)+"/"+esc(repo)+"/installation", nil, &in); err != nil {
		return in, fmt.Errorf("app installation on %s/%s: %w", owner, repo, err)
	}
	if in.ID == 0 {
		return in, fmt.Errorf("app installation on %s/%s: no installation in the response", owner, repo)
	}
	return in, nil
}

// Mint asks for an installation token limited to one repository (a bare name, not
// owner/repo) and the given permissions, such as {"contents": "write"}, and returns a
// Client that carries it. The token's value never leaves the Client.
func (a *App) Mint(ctx context.Context, installation int64, repo string, perms map[string]string) (*Client, error) {
	c, _, err := a.MintExpiring(ctx, installation, repo, perms)
	return c, err
}

// MintExpiring is Mint that also returns when GitHub says the token expires, for a caller
// that keeps the token for a while (internal/tokencache). The time is the zero Time when the
// response gave none or one that does not parse, which a caller reads as "do not keep it".
func (a *App) MintExpiring(ctx context.Context, installation int64, repo string, perms map[string]string) (*Client, time.Time, error) {
	if repo == "" || strings.Contains(repo, "/") {
		return nil, time.Time{}, fmt.Errorf("app token: repository must be a bare name, got %q", repo)
	}
	if len(perms) == 0 {
		return nil, time.Time{}, errors.New("app token: name the permissions the act needs")
	}
	jwt, err := a.JWT()
	if err != nil {
		return nil, time.Time{}, err
	}
	body := map[string]any{"repositories": []string{repo}, "permissions": perms}
	var out struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	path := fmt.Sprintf("/app/installations/%d/access_tokens", installation)
	if err := a.client(jwt).do(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, time.Time{}, fmt.Errorf("app token: %w", err)
	}
	if out.Token == "" {
		return nil, time.Time{}, errors.New("app token: empty token in response")
	}
	expires, _ := time.Parse(time.RFC3339, out.ExpiresAt)
	return a.client(out.Token), expires, nil
}

func (a *App) client(bearer string) *Client {
	api := a.API
	if api == "" {
		api = DefaultAPI
	}
	h := a.HTTP
	if h == nil {
		h = http.DefaultClient
	}
	return &Client{api: strings.TrimRight(api, "/"), http: h, bearer: bearer}
}

// Client calls the REST API with one token. Its String method never shows the token.
type Client struct {
	api    string
	http   *http.Client
	bearer string
}

func (c *Client) String() string { return "ghapp.Client{token: redacted}" }

// NewClient returns a Client that carries a token the caller already holds, such as a user's,
// for the reads and writes that need no installation token. api is the REST base URL,
// DefaultAPI when empty. The token never leaves the Client.
func NewClient(api, token string, h *http.Client) *Client {
	if api == "" {
		api = DefaultAPI
	}
	if h == nil {
		h = http.DefaultClient
	}
	return &Client{api: strings.TrimRight(api, "/"), http: h, bearer: token}
}

// GraphQL runs one query against the API's /graphql endpoint, which sits beside the REST
// base on api.github.com, and decodes its data into out. A response with errors is an error
// whatever else it holds: a partial answer is never read as a whole one.
func (c *Client) GraphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	_, err := c.graphQL(ctx, query, vars, out)
	return err
}

func (c *Client) graphQL(ctx context.Context, query string, vars map[string]any, out any) (http.Header, error) {
	var resp struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	header, err := c.exchange(ctx, http.MethodPost, "/graphql", map[string]any{"query": query, "variables": vars}, &resp)
	if err != nil {
		return header, err
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, len(resp.Errors))
		for i, e := range resp.Errors {
			msgs[i] = e.Message
		}
		return header, fmt.Errorf("POST /graphql: %s", strings.Join(msgs, "; "))
	}
	if out == nil {
		return header, nil
	}
	return header, json.Unmarshal(resp.Data, out)
}

// Comment adds a comment to an issue or pull request.
func (c *Client) Comment(ctx context.Context, owner, repo string, number int, body string) error {
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/comments", esc(owner), esc(repo), number)
	return c.do(ctx, http.MethodPost, path, map[string]string{"body": body}, nil)
}

// GitAuthHeader is the HTTP header git sends to authenticate a push with this token.
func (c *Client) GitAuthHeader() string {
	return "AUTHORIZATION: basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+c.bearer))
}

// Token is the token's value, for the callers that hand it to another process: `hyp gh` (one
// child), `hyp token` and `hyp credential` (standard output, for a process the host trusts with
// the App's permissions). Anything else uses the Client's methods; never print the value or
// put it in an argument list.
func (c *Client) Token() string { return c.bearer }

// Revoke ends the token now instead of at its expiry.
func (c *Client) Revoke(ctx context.Context) error {
	if err := c.do(ctx, http.MethodDelete, "/installation/token", nil, nil); err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	return nil
}

// Repo is the part of a repository's description Hyperion needs.
type Repo struct {
	DefaultBranch string `json:"default_branch"`
}

// Repo describes owner/repo (metadata: read, which every installation token has).
func (c *Client) Repo(ctx context.Context, owner, repo string) (Repo, error) {
	var r Repo
	err := c.do(ctx, http.MethodGet, "/repos/"+esc(owner)+"/"+esc(repo), nil, &r)
	return r, err
}

// ErrNotFound is what a read of something that is not there (HTTP 404) wraps.
var ErrNotFound = errors.New("not found")

// FileAt reads one file of a repository as it is at ref (a branch, tag or commit), from the
// contents API: contents read, which a token for the repository may hold. A file that is not
// there is an error that wraps ErrNotFound. The file is read whole up to 1 MiB.
func (c *Client) FileAt(ctx context.Context, owner, repo, path, ref string) ([]byte, error) {
	segs := strings.Split(path, "/")
	for i, s := range segs {
		segs[i] = esc(s)
	}
	where := "/repos/" + esc(owner) + "/" + esc(repo) + "/contents/" + strings.Join(segs, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.api+where+"?ref="+url.QueryEscape(ref), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("Authorization", "Bearer "+c.bearer)
	resp, data, err := c.send(req, 1<<20+1, false)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", where, err)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("GET %s at %s: %w", where, ref, ErrNotFound)
	case resp.StatusCode/100 != 2:
		return nil, fmt.Errorf("GET %s: %s: %s", where, resp.Status, apiError(data))
	case len(data) > 1<<20:
		return nil, fmt.Errorf("GET %s: the file is over 1 MiB", where)
	}
	return data, nil
}

// JobLog opens the plain-text log of one Actions job (actions: read). GitHub answers with a
// redirect to a signed address on another host; the HTTP client follows it and, as it does for
// any redirect to another host, leaves the Authorization header behind. The caller reads the
// body as a stream, since a log can run to megabytes, and closes it. A job whose log is gone
// (expired, or still running) is an error that says what GitHub answered.
func (c *Client) JobLog(ctx context.Context, owner, repo string, job int64) (io.ReadCloser, error) {
	where := fmt.Sprintf("/repos/%s/%s/actions/jobs/%d/logs", esc(owner), esc(repo), job)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.api+where, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("Authorization", "Bearer "+c.bearer)
	resp, data, err := c.send(req, 1<<16, true)
	// An error answer whose body broke off is still reported by its status.
	if resp == nil {
		return nil, fmt.Errorf("GET %s: %w", where, err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("GET %s: %s: %s", where, resp.Status, apiError(data))
	}
	return resp.Body, nil
}

// PR is the part of a pull request Hyperion needs.
type PR struct {
	Number   int    `json:"number"`
	URL      string `json:"html_url"`
	State    string `json:"state"`
	MergedAt string `json:"merged_at"`
	Body     string `json:"body"`
	User     struct {
		Login string `json:"login"`
	} `json:"user"`
}

// Author is the login of the pull request's author, as REST gives it: a bot has the
// "[bot]" suffix. Empty when the response did not say.
func (p PR) Author() string { return p.User.Login }

// Merged reports whether the pull request was merged.
func (p PR) Merged() bool { return p.MergedAt != "" }

// OpenPR returns the open pull request from branch in owner/repo, or nil if there is none.
func (c *Client) OpenPR(ctx context.Context, owner, repo, branch string) (*PR, error) {
	q := url.Values{"head": {owner + ":" + branch}, "state": {"open"}}
	var prs []PR
	if err := c.do(ctx, http.MethodGet, "/repos/"+esc(owner)+"/"+esc(repo)+"/pulls?"+q.Encode(), nil, &prs); err != nil {
		return nil, err
	}
	if len(prs) == 0 {
		return nil, nil
	}
	return &prs[0], nil
}

// BranchPRs lists every pull request whose head is branch in owner/repo, open, closed or
// merged, across all pages.
func (c *Client) BranchPRs(ctx context.Context, owner, repo, branch string) ([]PR, error) {
	var all []PR
	for page := 1; page <= 10; page++ {
		q := url.Values{
			"head":     {owner + ":" + branch},
			"state":    {"all"},
			"per_page": {"100"},
			"page":     {fmt.Sprintf("%d", page)},
		}
		var got []PR
		if err := c.do(ctx, http.MethodGet, "/repos/"+esc(owner)+"/"+esc(repo)+"/pulls?"+q.Encode(), nil, &got); err != nil {
			return nil, err
		}
		all = append(all, got...)
		if len(got) < 100 {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s/%s has more than 1000 pull requests for branch %s", owner, repo, branch)
}

// RequestReviewers asks users (by login) and teams (by slug) to review a pull request. One
// who already reviewed is asked again. GitHub refuses the pull request's author and anyone
// who cannot be asked, and says so in the error.
func (c *Client) RequestReviewers(ctx context.Context, owner, repo string, number int, users, teams []string) error {
	in := map[string][]string{}
	if len(users) > 0 {
		in["reviewers"] = users
	}
	if len(teams) > 0 {
		in["team_reviewers"] = teams
	}
	if len(in) == 0 {
		return errors.New("request reviewers: name a user or a team")
	}
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/requested_reviewers", esc(owner), esc(repo), number)
	return c.do(ctx, http.MethodPost, path, in, nil)
}

// CreatePR opens a pull request from branch into base.
func (c *Client) CreatePR(ctx context.Context, owner, repo, branch, base, title, body string) (*PR, error) {
	in := map[string]any{"head": branch, "base": base, "title": title, "body": body}
	var pr PR
	if err := c.do(ctx, http.MethodPost, "/repos/"+esc(owner)+"/"+esc(repo)+"/pulls", in, &pr); err != nil {
		return nil, err
	}
	return &pr, nil
}

// EditPRBody replaces the body of a pull request.
func (c *Client) EditPRBody(ctx context.Context, owner, repo string, number int, body string) error {
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d", esc(owner), esc(repo), number)
	return c.do(ctx, http.MethodPatch, path, map[string]any{"body": body}, nil)
}

// Issue is the part of an issue Hyperion reports back.
type Issue struct {
	Number int    `json:"number"`
	URL    string `json:"html_url"`
}

// NewIssue is an issue to open. Labels are names (GitHub makes one that does not exist);
// Milestone is a milestone number, 0 for none.
type NewIssue struct {
	Title     string
	Body      string
	Labels    []string
	Milestone int
}

// CreateIssue opens an issue.
func (c *Client) CreateIssue(ctx context.Context, owner, repo string, n NewIssue) (*Issue, error) {
	in := map[string]any{"title": n.Title}
	if n.Body != "" {
		in["body"] = n.Body
	}
	if len(n.Labels) > 0 {
		in["labels"] = n.Labels
	}
	if n.Milestone > 0 {
		in["milestone"] = n.Milestone
	}
	var out Issue
	if err := c.do(ctx, http.MethodPost, "/repos/"+esc(owner)+"/"+esc(repo)+"/issues", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// IssuePatch is a change to an issue; a field left zero is left alone. Labels are changed
// with AddLabels and RemoveLabel, so the ones already there are never replaced.
type IssuePatch struct {
	Title       *string
	Body        *string
	State       string // "open" or "closed"
	StateReason string // "completed", "not_planned" or "reopened"
	Milestone   int    // a milestone number
	NoMilestone bool   // take the milestone off
}

func (p IssuePatch) payload() map[string]any {
	in := map[string]any{}
	if p.Title != nil {
		in["title"] = *p.Title
	}
	if p.Body != nil {
		in["body"] = *p.Body
	}
	if p.State != "" {
		in["state"] = p.State
	}
	if p.StateReason != "" {
		in["state_reason"] = p.StateReason
	}
	switch {
	case p.NoMilestone:
		in["milestone"] = nil
	case p.Milestone > 0:
		in["milestone"] = p.Milestone
	}
	return in
}

// EditIssue changes an issue, or a pull request, by its number.
func (c *Client) EditIssue(ctx context.Context, owner, repo string, number int, p IssuePatch) error {
	in := p.payload()
	if len(in) == 0 {
		return errors.New("edit issue: nothing to change")
	}
	return c.do(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/%s/issues/%d", esc(owner), esc(repo), number), in, nil)
}

// AddLabels adds labels to an issue; the ones it has stay.
func (c *Client) AddLabels(ctx context.Context, owner, repo string, number int, labels []string) error {
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/labels", esc(owner), esc(repo), number)
	return c.do(ctx, http.MethodPost, path, map[string][]string{"labels": labels}, nil)
}

// RemoveLabel takes one label off an issue. A label the issue does not have is GitHub's 404.
func (c *Client) RemoveLabel(ctx context.Context, owner, repo string, number int, label string) error {
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/labels/%s", esc(owner), esc(repo), number, esc(label))
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// Milestone is a milestone's number and title.
type Milestone struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
}

// OpenMilestones lists the repository's open milestones, all pages.
func (c *Client) OpenMilestones(ctx context.Context, owner, repo string) ([]Milestone, error) {
	var all []Milestone
	for page := 1; page <= 10; page++ {
		var got []Milestone
		path := fmt.Sprintf("/repos/%s/%s/milestones?state=open&per_page=100&page=%d", esc(owner), esc(repo), page)
		if err := c.do(ctx, http.MethodGet, path, nil, &got); err != nil {
			return nil, err
		}
		all = append(all, got...)
		if len(got) < 100 {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%s/%s has more than 1000 open milestones; give the milestone's number", owner, repo)
}

// MergeState is what arming auto-merge needs to know about a pull request.
type MergeState struct {
	ID          string // the GraphQL node ID
	State       string // OPEN, CLOSED or MERGED
	Author      string // the author's login, as GraphQL gives it: a bot has no "[bot]" suffix
	AuthorIsBot bool
	HeadRepo    string // owner/name of the head's repository; empty when it was deleted
	AutoMerge   bool   // auto-merge is already on
}

const mergeStateQuery = `query($owner:String!,$name:String!,$number:Int!){
  repository(owner:$owner,name:$name){
    pullRequest(number:$number){ id state author{login __typename} headRepository{nameWithOwner} autoMergeRequest{enabledAt} }
  }
}`

// MergeState reads a pull request's node ID, state, author, head repository and whether
// auto-merge is on, for the one repository the token is for.
func (c *Client) MergeState(ctx context.Context, owner, repo string, number int) (MergeState, error) {
	var out struct {
		Repository struct {
			PullRequest *struct {
				ID     string `json:"id"`
				State  string `json:"state"`
				Author *struct {
					Login    string `json:"login"`
					Typename string `json:"__typename"`
				} `json:"author"`
				HeadRepository *struct {
					NameWithOwner string `json:"nameWithOwner"`
				} `json:"headRepository"`
				AutoMergeRequest *struct {
					EnabledAt string `json:"enabledAt"`
				} `json:"autoMergeRequest"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	vars := map[string]any{"owner": owner, "name": repo, "number": number}
	if err := c.GraphQL(ctx, mergeStateQuery, vars, &out); err != nil {
		return MergeState{}, err
	}
	pr := out.Repository.PullRequest
	if pr == nil || pr.ID == "" {
		return MergeState{}, fmt.Errorf("pull request #%d not found in %s/%s", number, owner, repo)
	}
	s := MergeState{ID: pr.ID, State: pr.State, AutoMerge: pr.AutoMergeRequest != nil}
	if pr.Author != nil {
		s.Author, s.AuthorIsBot = pr.Author.Login, pr.Author.Typename == "Bot"
	}
	if pr.HeadRepository != nil {
		s.HeadRepo = pr.HeadRepository.NameWithOwner
	}
	return s, nil
}

// PRCommit is one commit on a pull request.
type PRCommit struct {
	SHA         string
	AuthorName  string
	AuthorEmail string
	Message     string
}

const prCommitsQuery = `query($owner:String!,$name:String!,$number:Int!,$after:String){
  repository(owner:$owner,name:$name){
    pullRequest(number:$number){
      commits(first:100,after:$after){
        pageInfo{ hasNextPage endCursor }
        nodes{ commit{ oid message author{ name email } } }
      }
    }
  }
}`

// PRCommits lists every commit on pull request number in owner/repo, in commit order,
// across all pages.
func (c *Client) PRCommits(ctx context.Context, owner, repo string, number int) ([]PRCommit, error) {
	var all []PRCommit
	var after any
	for page := 1; page <= 10; page++ {
		var out struct {
			Repository struct {
				PullRequest *struct {
					Commits struct {
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
						Nodes []struct {
							Commit struct {
								OID     string `json:"oid"`
								Message string `json:"message"`
								Author  *struct {
									Name  string `json:"name"`
									Email string `json:"email"`
								} `json:"author"`
							} `json:"commit"`
						} `json:"nodes"`
					} `json:"commits"`
				} `json:"pullRequest"`
			} `json:"repository"`
		}
		vars := map[string]any{"owner": owner, "name": repo, "number": number, "after": after}
		if err := c.GraphQL(ctx, prCommitsQuery, vars, &out); err != nil {
			return nil, err
		}
		pr := out.Repository.PullRequest
		if pr == nil {
			return nil, fmt.Errorf("pull request #%d not found in %s/%s", number, owner, repo)
		}
		for _, n := range pr.Commits.Nodes {
			cm := PRCommit{SHA: n.Commit.OID, Message: n.Commit.Message}
			if n.Commit.Author != nil {
				cm.AuthorName, cm.AuthorEmail = n.Commit.Author.Name, n.Commit.Author.Email
			}
			all = append(all, cm)
		}
		if !pr.Commits.PageInfo.HasNextPage {
			return all, nil
		}
		if pr.Commits.PageInfo.EndCursor == "" {
			return nil, fmt.Errorf("pull request #%d in %s/%s: pagination cursor missing", number, owner, repo)
		}
		after = pr.Commits.PageInfo.EndCursor
	}
	return nil, fmt.Errorf("pull request #%d in %s/%s has more than 1000 commits", number, owner, repo)
}

// mergeMethods maps the adapter's merge methods to GitHub's enum.
var mergeMethods = map[string]string{"squash": "SQUASH", "merge": "MERGE", "rebase": "REBASE"}

const enableAutoMergeMutation = `mutation($id:ID!,$method:PullRequestMergeMethod!){
  enablePullRequestAutoMerge(input:{pullRequestId:$id,mergeMethod:$method}){ pullRequest{ autoMergeRequest{ enabledAt mergeMethod } } }
}`

const enableAutoMergeWithBodyMutation = `mutation($id:ID!,$method:PullRequestMergeMethod!,$body:String!){
  enablePullRequestAutoMerge(input:{pullRequestId:$id,mergeMethod:$method,commitBody:$body}){ pullRequest{ autoMergeRequest{ enabledAt mergeMethod } } }
}`

// EnableAutoMerge asks GitHub to merge a pull request (by node ID) with method, squash,
// merge or rebase, once its branch rules are met. When commitBody is non-empty it is sent
// as the merge commit's body; the headline stays GitHub's default. The merge is GitHub's;
// this only asks.
func (c *Client) EnableAutoMerge(ctx context.Context, id, method, commitBody string) error {
	m, ok := mergeMethods[method]
	if !ok {
		return fmt.Errorf("auto-merge: unknown merge method %q", method)
	}
	if commitBody == "" {
		return c.GraphQL(ctx, enableAutoMergeMutation, map[string]any{"id": id, "method": m}, nil)
	}
	return c.GraphQL(ctx, enableAutoMergeWithBodyMutation, map[string]any{"id": id, "method": m, "body": commitBody}, nil)
}

func esc(s string) string { return url.PathEscape(s) }

// apiError is GitHub's message for a failed request, with the details a 422 carries: each
// error's own message, or its field and code.
func apiError(data []byte) string {
	var e struct {
		Message string `json:"message"`
		Errors  []struct {
			Field   string `json:"field"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	_ = json.Unmarshal(data, &e)
	msg := e.Message
	for _, d := range e.Errors {
		switch {
		case d.Message != "":
			msg += "; " + d.Message
		case d.Field != "":
			msg += "; " + d.Field + " " + d.Code
		}
	}
	return msg
}

// StatusError is GitHub answering a request with a status outside 2xx. It carries the status
// and GitHub's message, never the token.
type StatusError struct {
	Method, Path string
	Code         int    // 404
	Status       string // "404 Not Found"
	Message      string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: %s: %s", e.Method, e.Path, e.Status, e.Message)
}

// do sends one request, a GET more than once if it fails (see send). Errors carry the status
// and GitHub's message, never the token.
func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	_, err := c.exchange(ctx, method, path, in, out)
	return err
}

// exchange is do that also returns the answer's headers, nil when there was no answer.
func (c *Client) exchange(ctx context.Context, method, path string, in, out any) (http.Header, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.api+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("Authorization", "Bearer "+c.bearer)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, data, err := c.send(req, 1<<20, false)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, strings.SplitN(path, "?", 2)[0], err)
	}
	if resp.StatusCode/100 != 2 {
		return resp.Header, &StatusError{Method: method, Path: strings.SplitN(path, "?", 2)[0], Code: resp.StatusCode, Status: resp.Status, Message: apiError(data)}
	}
	if out == nil || len(data) == 0 {
		return resp.Header, nil
	}
	return resp.Header, json.Unmarshal(data, out)
}
