package agentctx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	defaultAPIBase = "https://api.github.com"
	apiVersion     = "2026-03-10"
	maxPages       = 10
	maxFileBytes   = 1 << 20  // 1 MiB for .hyperion.toml and CODEOWNERS
	maxTreeBytes   = 16 << 20 // 16 MiB for recursive git tree
	maxJSONBytes   = 4 << 20  // 4 MiB for commit/PR/review JSON pages
)

// ErrNotFound wraps HTTP 404 responses from FileAt.
var ErrNotFound = errors.New("not found")

// RepoInfo is the repository metadata needed for default branch and personal-owner checks.
type RepoInfo struct {
	DefaultBranch string
	OwnerLogin    string
	OwnerType     string // "User" or "Organization"
}

// TreeEntry is one entry in a recursive GitHub git tree response.
type TreeEntry struct {
	Path string
	Mode string
	Type string // "blob", "tree", "commit"
	SHA  string
}

// Tree is a GitHub git tree response.
type Tree struct {
	SHA       string
	Truncated bool
	Entries   []TreeEntry
}

// Commit is the commit metadata needed for provenance verification.
type Commit struct {
	SHA                string
	CommitterLogin     string
	CommitterType      string
	Verified           bool
	VerificationKnown  bool
	VerificationReason string
	Parents            []string
}

// PullRequest is a pull request associated with a commit.
type PullRequest struct {
	Number         int
	MergedAt       string
	BaseRef        string
	BaseSHA        string
	BaseRepo       string
	HeadSHA        string
	MergeCommitSHA string
	AuthorLogin    string
}

// Review is one pull request review.
type Review struct {
	UserLogin string
	UserType  string
	State     string // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED, PENDING
	CommitID  string
}

// API is the read-only GitHub REST surface used by Verify.
type API interface {
	Repo(ctx context.Context, owner, repo string) (RepoInfo, error)
	BranchHead(ctx context.Context, owner, repo, branch string) (string, error)
	Tree(ctx context.Context, owner, repo, sha string) (Tree, error)
	FileAt(ctx context.Context, owner, repo, relPath, ref string) ([]byte, error)
	LastCommitForPath(ctx context.Context, owner, repo, ref, relPath string) (Commit, error)
	Commit(ctx context.Context, owner, repo, sha string) (Commit, error)
	CommitPulls(ctx context.Context, owner, repo, sha string) ([]PullRequest, error)
	PullReviews(ctx context.Context, owner, repo string, number int) ([]Review, error)
	TeamMember(ctx context.Context, org, team, login string) (bool, error)
}

// RESTClient implements API against GitHub's REST API using GET requests only.
type RESTClient struct {
	api    string
	token  string
	client *http.Client
}

// NewRESTClient creates a read-only REST client for apiBase (default https://api.github.com).
func NewRESTClient(apiBase, token string, client *http.Client) *RESTClient {
	if apiBase == "" {
		apiBase = defaultAPIBase
	}
	if client == nil {
		client = http.DefaultClient
	}
	return &RESTClient{
		api:    strings.TrimRight(apiBase, "/"),
		token:  token,
		client: client,
	}
}

func (c *RESTClient) String() string { return "agentctx.RESTClient{token: redacted}" }

func escPath(rel string) string {
	segs := strings.Split(rel, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func (c *RESTClient) Repo(ctx context.Context, owner, repo string) (RepoInfo, error) {
	where := fmt.Sprintf("/repos/%s/%s", url.PathEscape(owner), url.PathEscape(repo))
	var raw struct {
		DefaultBranch string `json:"default_branch"`
		Owner         *struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	}
	if err := c.getJSON(ctx, where, maxJSONBytes, &raw); err != nil {
		return RepoInfo{}, err
	}
	info := RepoInfo{DefaultBranch: raw.DefaultBranch}
	if raw.Owner != nil {
		info.OwnerLogin = raw.Owner.Login
		info.OwnerType = raw.Owner.Type
	}
	return info, nil
}

func (c *RESTClient) BranchHead(ctx context.Context, owner, repo, branch string) (string, error) {
	where := fmt.Sprintf("/repos/%s/%s/branches/%s", url.PathEscape(owner), url.PathEscape(repo), escPath(branch))
	var raw struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.getJSON(ctx, where, maxJSONBytes, &raw); err != nil {
		return "", err
	}
	if raw.Commit.SHA == "" {
		return "", fmt.Errorf("GET %s: missing commit.sha", where)
	}
	return raw.Commit.SHA, nil
}

func (c *RESTClient) Tree(ctx context.Context, owner, repo, sha string) (Tree, error) {
	where := fmt.Sprintf("/repos/%s/%s/git/trees/%s?recursive=1", url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(sha))
	var raw struct {
		SHA       string `json:"sha"`
		Truncated bool   `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Mode string `json:"mode"`
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"tree"`
	}
	if err := c.getJSON(ctx, where, maxTreeBytes, &raw); err != nil {
		return Tree{}, err
	}
	entries := make([]TreeEntry, len(raw.Tree))
	for i, e := range raw.Tree {
		entries[i] = TreeEntry{Path: e.Path, Mode: e.Mode, Type: e.Type, SHA: e.SHA}
	}
	return Tree{SHA: raw.SHA, Truncated: raw.Truncated, Entries: entries}, nil
}

func (c *RESTClient) FileAt(ctx context.Context, owner, repo, relPath, ref string) ([]byte, error) {
	where := fmt.Sprintf("/repos/%s/%s/contents/%s", url.PathEscape(owner), url.PathEscape(repo), escPath(relPath))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.api+where+"?ref="+url.QueryEscape(ref), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", where, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", where, err)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("GET %s at %s: %w", where, ref, ErrNotFound)
	case resp.StatusCode/100 != 2:
		return nil, fmt.Errorf("GET %s: %s: %s", where, resp.Status, apiErrorMsg(data))
	case len(data) > maxFileBytes:
		return nil, fmt.Errorf("GET %s: file exceeds %d bytes", where, maxFileBytes)
	}
	return data, nil
}

type rawCommit struct {
	SHA    string `json:"sha"`
	Commit struct {
		Verification *struct {
			Verified bool   `json:"verified"`
			Reason   string `json:"reason"`
		} `json:"verification"`
	} `json:"commit"`
	Committer *struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"committer"`
	Parents []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
}

func (r rawCommit) toCommit() Commit {
	out := Commit{SHA: r.SHA}
	if r.Commit.Verification != nil {
		out.VerificationKnown = true
		out.Verified = r.Commit.Verification.Verified
		out.VerificationReason = r.Commit.Verification.Reason
	}
	if r.Committer != nil {
		out.CommitterLogin = r.Committer.Login
		out.CommitterType = r.Committer.Type
	}
	for _, p := range r.Parents {
		if p.SHA != "" {
			out.Parents = append(out.Parents, p.SHA)
		}
	}
	return out
}

func (c *RESTClient) LastCommitForPath(ctx context.Context, owner, repo, ref, relPath string) (Commit, error) {
	q := url.Values{"sha": {ref}, "path": {relPath}, "per_page": {"1"}}
	where := fmt.Sprintf("/repos/%s/%s/commits?%s", url.PathEscape(owner), url.PathEscape(repo), q.Encode())
	var raw []rawCommit
	if err := c.getJSON(ctx, where, maxJSONBytes, &raw); err != nil {
		return Commit{}, err
	}
	if len(raw) == 0 || raw[0].SHA == "" {
		return Commit{}, fmt.Errorf("GET /repos/%s/%s/commits for %q at %s: no commits returned", owner, repo, relPath, ref)
	}
	return raw[0].toCommit(), nil
}

func (c *RESTClient) Commit(ctx context.Context, owner, repo, sha string) (Commit, error) {
	where := fmt.Sprintf("/repos/%s/%s/commits/%s", url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(sha))
	var raw rawCommit
	if err := c.getJSON(ctx, where, maxJSONBytes, &raw); err != nil {
		return Commit{}, err
	}
	if raw.SHA == "" {
		return Commit{}, fmt.Errorf("GET %s: empty commit SHA", where)
	}
	return raw.toCommit(), nil
}

func (c *RESTClient) CommitPulls(ctx context.Context, owner, repo, sha string) ([]PullRequest, error) {
	var all []PullRequest
	for page := 1; page <= maxPages; page++ {
		q := url.Values{"per_page": {"100"}, "page": {fmt.Sprintf("%d", page)}}
		where := fmt.Sprintf("/repos/%s/%s/commits/%s/pulls?%s", url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(sha), q.Encode())
		var raw []struct {
			Number         int    `json:"number"`
			MergedAt       string `json:"merged_at"`
			MergeCommitSHA string `json:"merge_commit_sha"`
			User           *struct {
				Login string `json:"login"`
			} `json:"user"`
			Base struct {
				Ref  string `json:"ref"`
				SHA  string `json:"sha"`
				Repo *struct {
					FullName string `json:"full_name"`
				} `json:"repo"`
			} `json:"base"`
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
		}
		if err := c.getJSON(ctx, where, maxJSONBytes, &raw); err != nil {
			return nil, err
		}
		for _, p := range raw {
			pr := PullRequest{
				Number:         p.Number,
				MergedAt:       p.MergedAt,
				BaseRef:        p.Base.Ref,
				BaseSHA:        p.Base.SHA,
				HeadSHA:        p.Head.SHA,
				MergeCommitSHA: p.MergeCommitSHA,
			}
			if p.User != nil {
				pr.AuthorLogin = p.User.Login
			}
			if p.Base.Repo != nil {
				pr.BaseRepo = p.Base.Repo.FullName
			}
			all = append(all, pr)
		}
		if len(raw) < 100 {
			return all, nil
		}
	}
	return nil, fmt.Errorf("commit %s has more than %d associated pull requests", sha, maxPages*100)
}

func (c *RESTClient) PullReviews(ctx context.Context, owner, repo string, number int) ([]Review, error) {
	var all []Review
	for page := 1; page <= maxPages; page++ {
		q := url.Values{"per_page": {"100"}, "page": {fmt.Sprintf("%d", page)}}
		where := fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews?%s", url.PathEscape(owner), url.PathEscape(repo), number, q.Encode())
		var raw []struct {
			State    string `json:"state"`
			CommitID string `json:"commit_id"`
			User     *struct {
				Login string `json:"login"`
				Type  string `json:"type"`
			} `json:"user"`
		}
		if err := c.getJSON(ctx, where, maxJSONBytes, &raw); err != nil {
			return nil, err
		}
		for _, r := range raw {
			rev := Review{State: r.State, CommitID: r.CommitID}
			if r.User != nil {
				rev.UserLogin = r.User.Login
				rev.UserType = r.User.Type
			}
			all = append(all, rev)
		}
		if len(raw) < 100 {
			return all, nil
		}
	}
	return nil, fmt.Errorf("pull request #%d has more than %d reviews", number, maxPages*100)
}

func (c *RESTClient) TeamMember(ctx context.Context, org, team, login string) (bool, error) {
	where := fmt.Sprintf("/orgs/%s/teams/%s/memberships/%s", url.PathEscape(org), url.PathEscape(team), url.PathEscape(login))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.api+where, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("GET %s: %w", where, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes+1))
	if err != nil {
		return false, fmt.Errorf("GET %s: %w", where, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode/100 != 2 {
		return false, fmt.Errorf("GET %s: %s: %s (org team CODEOWNERS require members: read)", where, resp.Status, apiErrorMsg(data))
	}
	var out struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return false, fmt.Errorf("GET %s: %w", where, err)
	}
	return strings.EqualFold(out.State, "active"), nil
}

func (c *RESTClient) getJSON(ctx context.Context, path string, maxBytes int64, out any) error {
	cleanPath := strings.SplitN(path, "?", 2)[0]
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.api+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", cleanPath, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return fmt.Errorf("GET %s: %w", cleanPath, err)
	}
	if int64(len(data)) > maxBytes {
		return fmt.Errorf("GET %s: response exceeds %d bytes", cleanPath, maxBytes)
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("GET %s: %s: %s", cleanPath, resp.Status, apiErrorMsg(data))
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("GET %s: %w", cleanPath, err)
	}
	return nil
}

func apiErrorMsg(data []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &e)
	return e.Message
}
