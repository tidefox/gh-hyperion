package agentctx

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/adapter"
)

// maxRebaseWalk bounds how far back Verify walks parent commits to find the base before a
// rebase-merged pull request. Exceeding it fails closed.
const maxRebaseWalk = 250

// FileDiff describes one agent-context file that differs between project.base and the
// repository's default branch on GitHub.
type FileDiff struct {
	Path        string
	Kind        string // "modified", "added_on_base", "missing_on_base"
	BaseSHA     string
	DefaultSHA  string
	BaseMode    string
	DefaultMode string
}

// BaseMismatchError is returned when project.base's agent-context files differ from the
// default branch's on GitHub (ADR 0017 ruling 1). Claims must refuse before any change on
// GitHub.
type BaseMismatchError struct {
	DefaultBranch string
	DefaultHead   string
	BaseRef       string
	BaseSHA       string
	Diffs         []FileDiff
}

func (e *BaseMismatchError) Error() string {
	parts := make([]string, len(e.Diffs))
	for i, d := range e.Diffs {
		switch d.Kind {
		case "added_on_base":
			parts[i] = d.Path + " (present on base, absent on default branch)"
		case "missing_on_base":
			parts[i] = d.Path + " (missing on base, present on default branch)"
		default:
			parts[i] = d.Path + " (differs from default branch)"
		}
	}
	return fmt.Sprintf("agent-context files on %s differ from default branch %s (%s): %s; run `hyp fetch` or update project.base",
		e.BaseRef, e.DefaultBranch, shortSHA(e.DefaultHead), strings.Join(parts, ", "))
}

// ProvenanceError is returned when an agent-context file's last commit on the default branch
// satisfies neither the reviewed nor the owner-signed provenance rule (ADR 0017 ruling 5).
type ProvenanceError struct {
	File   string
	Commit string
	Reason string
}

func (e *ProvenanceError) Error() string {
	return fmt.Sprintf("agent-context file %s at commit %s is not trusted: %s", e.File, e.Commit, e.Reason)
}

// VerifyInput supplies the GitHub API client, local base tree, and state-directory cache path
// for Verify.
type VerifyInput struct {
	API       API
	Owner     string
	Repo      string
	BaseRef   string
	BaseSHA   string
	BaseTree  map[string]FileBlob // full blob map of BaseSHA from local git ls-tree
	CachePath string              // path in state directory, e.g. <state>/<project>/agentctx-cache.json
}

// Result summarizes a passing agent-context trust verification.
type Result struct {
	DefaultBranch string
	DefaultHead   string
	CacheHit      bool
	Files         map[string]FileBlob
	Verdicts      map[string]ProvenanceVerdict
}

// Verify checks rulings 1, 3 and 5 of ADR 0017:
//   - reads [context] extra from .hyperion.toml on the default branch through GitHub;
//   - refuses with *BaseMismatchError if project.base's agent-context files differ from the
//     default branch's;
//   - checks provenance for each agent-context file's last commit on the default branch
//     (reviewed merged PR with CODEOWNERS approval on final head, or owner-signed commit,
//     never web-flow), caching verified commits and heads in CachePath;
//   - fails closed on any API error.
func Verify(ctx context.Context, in VerifyInput) (Result, error) {
	if in.API == nil {
		return Result{}, errors.New("agent-context check: GitHub API client is required")
	}
	if in.Owner == "" || in.Repo == "" {
		return Result{}, errors.New("agent-context check: repository owner and name are required")
	}
	cache := LoadCache(in.CachePath)

	repoInfo, err := in.API.Repo(ctx, in.Owner, in.Repo)
	if err != nil {
		return Result{}, fmt.Errorf("read repository %s/%s: %w", in.Owner, in.Repo, err)
	}
	if repoInfo.DefaultBranch == "" {
		return Result{}, fmt.Errorf("repository %s/%s has no default branch", in.Owner, in.Repo)
	}
	if repoInfo.OwnerLogin == "" {
		repoInfo.OwnerLogin = in.Owner
	}

	headSHA, err := in.API.BranchHead(ctx, in.Owner, in.Repo, repoInfo.DefaultBranch)
	if err != nil {
		return Result{}, fmt.Errorf("read default branch %s of %s/%s: %w", repoInfo.DefaultBranch, in.Owner, in.Repo, err)
	}

	repoKey := strings.ToLower(in.Owner + "/" + in.Repo + "@" + repoInfo.DefaultBranch)
	prevHead, hasPrevHead := cache.Heads[repoKey]

	// Steady state: default branch head is unchanged since the last verified check.
	if hasPrevHead && prevHead.HeadSHA == headSHA {
		if matcher, err := NewMatcher(prevHead.Extra); err == nil && matcher.Fingerprint() == prevHead.Fingerprint {
			baseFiles := filterTree(in.BaseTree, matcher)
			if diffs := diffFiles(baseFiles, prevHead.Files); len(diffs) > 0 {
				return Result{}, &BaseMismatchError{
					DefaultBranch: repoInfo.DefaultBranch,
					DefaultHead:   headSHA,
					BaseRef:       in.BaseRef,
					BaseSHA:       in.BaseSHA,
					Diffs:         diffs,
				}
			}
			return Result{
				DefaultBranch: repoInfo.DefaultBranch,
				DefaultHead:   headSHA,
				CacheHit:      true,
				Files:         prevHead.Files,
			}, nil
		}
	}

	// Read [context] extra from .hyperion.toml on the default branch through GitHub.
	var extra []string
	rawAdapter, err := in.API.FileAt(ctx, in.Owner, in.Repo, adapter.FileName, headSHA)
	switch {
	case errors.Is(err, ErrNotFound):
		extra = nil
	case err != nil:
		return Result{}, fmt.Errorf("read %s on default branch %s: %w", adapter.FileName, repoInfo.DefaultBranch, err)
	default:
		parsed, perr := adapter.Parse(rawAdapter, "/"+in.Repo+"/"+adapter.FileName)
		if perr != nil {
			return Result{}, fmt.Errorf("invalid %s on default branch %s: %w", adapter.FileName, repoInfo.DefaultBranch, perr)
		}
		extra = parsed.Context.Extra
	}

	matcher, err := NewMatcher(extra)
	if err != nil {
		return Result{}, err
	}

	tree, err := in.API.Tree(ctx, in.Owner, in.Repo, headSHA)
	if err != nil {
		return Result{}, fmt.Errorf("read tree of %s/%s at %s: %w", in.Owner, in.Repo, shortSHA(headSHA), err)
	}
	if tree.Truncated {
		return Result{}, fmt.Errorf("git tree of %s/%s at %s was truncated by GitHub; cannot verify agent-context files", in.Owner, in.Repo, shortSHA(headSHA))
	}

	defaultFiles := map[string]FileBlob{}
	for _, e := range tree.Entries {
		if e.Type == "tree" {
			continue
		}
		if matcher.Match(e.Path) {
			defaultFiles[e.Path] = FileBlob{SHA: e.SHA, Mode: e.Mode}
		}
	}

	// Ruling 1: compare base's agent-context files with the default branch's before provenance.
	baseFiles := filterTree(in.BaseTree, matcher)
	if diffs := diffFiles(baseFiles, defaultFiles); len(diffs) > 0 {
		return Result{}, &BaseMismatchError{
			DefaultBranch: repoInfo.DefaultBranch,
			DefaultHead:   headSHA,
			BaseRef:       in.BaseRef,
			BaseSHA:       in.BaseSHA,
			Diffs:         diffs,
		}
	}

	// Ruling 5: check provenance for every matched file whose blob changed since prevHead.
	v := &verifier{
		api:            in.API,
		owner:          in.Owner,
		repo:           in.Repo,
		repoInfo:       repoInfo,
		cache:          cache,
		codeownersMemo: map[string]*Codeowners{},
		pullsMemo:      map[string][]PullRequest{},
		reviewsMemo:    map[int][]Review{},
		commitMemo:     map[string]Commit{},
		teamMemo:       map[string]bool{},
	}

	paths := make([]string, 0, len(defaultFiles))
	for p := range defaultFiles {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	verdicts := map[string]ProvenanceVerdict{}
	cacheDirty := false
	for _, relPath := range paths {
		if hasPrevHead && prevHead.HeadSHA != "" {
			if prevBlob, ok := prevHead.Files[relPath]; ok && prevBlob == defaultFiles[relPath] {
				continue
			}
		}
		c, err := in.API.LastCommitForPath(ctx, in.Owner, in.Repo, headSHA, relPath)
		if err != nil {
			return Result{}, fmt.Errorf("last commit for %s on %s: %w", relPath, repoInfo.DefaultBranch, err)
		}
		if cached, ok := cache.getCommit(c.SHA, relPath); ok && cached.Trusted {
			verdicts[relPath] = cached
			continue
		}
		verdict, err := v.checkFileCommit(ctx, relPath, c)
		if err != nil {
			if cacheDirty {
				_ = SaveCache(in.CachePath, cache)
			}
			return Result{}, err
		}
		cache.setCommit(c.SHA, relPath, verdict)
		cacheDirty = true
		verdicts[relPath] = verdict
	}

	cache.Heads[repoKey] = HeadCache{
		HeadSHA:     headSHA,
		Fingerprint: matcher.Fingerprint(),
		Extra:       extra,
		Files:       defaultFiles,
	}
	if err := SaveCache(in.CachePath, cache); err != nil {
		return Result{}, fmt.Errorf("save agent-context cache: %w", err)
	}
	return Result{
		DefaultBranch: repoInfo.DefaultBranch,
		DefaultHead:   headSHA,
		Files:         defaultFiles,
		Verdicts:      verdicts,
	}, nil
}

func filterTree(tree map[string]FileBlob, m *Matcher) map[string]FileBlob {
	out := map[string]FileBlob{}
	for p, blob := range tree {
		if m.Match(p) {
			out[p] = blob
		}
	}
	return out
}

func diffFiles(baseFiles, defaultFiles map[string]FileBlob) []FileDiff {
	seen := map[string]bool{}
	var paths []string
	for p := range baseFiles {
		seen[p] = true
		paths = append(paths, p)
	}
	for p := range defaultFiles {
		if !seen[p] {
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)

	var diffs []FileDiff
	for _, p := range paths {
		b, inBase := baseFiles[p]
		d, inDef := defaultFiles[p]
		switch {
		case inBase && !inDef:
			diffs = append(diffs, FileDiff{Path: p, Kind: "added_on_base", BaseSHA: b.SHA, BaseMode: b.Mode})
		case !inBase && inDef:
			diffs = append(diffs, FileDiff{Path: p, Kind: "missing_on_base", DefaultSHA: d.SHA, DefaultMode: d.Mode})
		case b != d:
			diffs = append(diffs, FileDiff{Path: p, Kind: "modified", BaseSHA: b.SHA, DefaultSHA: d.SHA, BaseMode: b.Mode, DefaultMode: d.Mode})
		}
	}
	return diffs
}

type verifier struct {
	api            API
	owner          string
	repo           string
	repoInfo       RepoInfo
	cache          *Cache
	codeownersMemo map[string]*Codeowners
	pullsMemo      map[string][]PullRequest
	reviewsMemo    map[int][]Review
	commitMemo     map[string]Commit
	teamMemo       map[string]bool
}

func (v *verifier) checkFileCommit(ctx context.Context, relPath string, c Commit) (ProvenanceVerdict, error) {
	if !c.VerificationKnown {
		full, err := v.getCommit(ctx, c.SHA)
		if err != nil {
			return ProvenanceVerdict{}, err
		}
		c = full
	} else {
		v.commitMemo[c.SHA] = c
	}

	// Rule 5b: owner-signed (verified signature by a CODEOWNERS owner at commit's parent, or
	// personal repo owner when no CODEOWNERS exists; never web-flow).
	signedVerdict, signedReason, err := v.checkOwnerSigned(ctx, relPath, c)
	if err != nil {
		return ProvenanceVerdict{}, err
	}
	if signedVerdict.Trusted {
		return signedVerdict, nil
	}

	// Rule 5a: reviewed merged pull request into default branch with APPROVED review on final
	// head by a CODEOWNERS owner of the base before the merge.
	reviewedVerdict, reviewedReason, err := v.checkReviewed(ctx, relPath, c)
	if err != nil {
		return ProvenanceVerdict{}, err
	}
	if reviewedVerdict.Trusted {
		return reviewedVerdict, nil
	}

	return ProvenanceVerdict{}, &ProvenanceError{
		File:   relPath,
		Commit: c.SHA,
		Reason: fmt.Sprintf("%s; and %s", reviewedReason, signedReason),
	}
}

func (v *verifier) checkOwnerSigned(ctx context.Context, relPath string, c Commit) (ProvenanceVerdict, string, error) {
	if !c.Verified {
		reason := c.VerificationReason
		if reason == "" {
			reason = "unsigned"
		}
		return ProvenanceVerdict{}, fmt.Sprintf("commit is not verified (%s)", reason), nil
	}
	if c.CommitterLogin == "" {
		return ProvenanceVerdict{}, "commit has no GitHub committer login", nil
	}
	if strings.EqualFold(c.CommitterLogin, "web-flow") {
		return ProvenanceVerdict{}, "GitHub's web-flow signature does not count as an owner signature", nil
	}
	if isBotAccount(c.CommitterLogin, c.CommitterType) {
		return ProvenanceVerdict{}, fmt.Sprintf("committer %q is a bot, not an owner", c.CommitterLogin), nil
	}

	var parentSHA string
	if len(c.Parents) > 0 {
		parentSHA = c.Parents[0]
	}
	co, err := v.readCodeowners(ctx, parentSHA)
	if err != nil {
		return ProvenanceVerdict{}, "", err
	}

	if co.Present {
		owners := co.OwnersFor(relPath)
		ok, err := v.matchesOwners(ctx, owners, c.CommitterLogin)
		if err != nil {
			return ProvenanceVerdict{}, "", err
		}
		if ok {
			return ProvenanceVerdict{
				Trusted:           true,
				Method:            "owner_signed",
				CodeownersBlobSHA: co.BlobSHA,
				Signer:            c.CommitterLogin,
			}, "", nil
		}
		return ProvenanceVerdict{}, fmt.Sprintf("committer %q is not a CODEOWNERS owner of %s at parent %s", c.CommitterLogin, relPath, shortSHA(parentSHA)), nil
	}

	// No CODEOWNERS at parent: only the repository owner of a personal account counts.
	if strings.EqualFold(v.repoInfo.OwnerType, "User") && strings.EqualFold(c.CommitterLogin, v.repoInfo.OwnerLogin) {
		return ProvenanceVerdict{
			Trusted: true,
			Method:  "owner_signed",
			Signer:  c.CommitterLogin,
		}, "", nil
	}
	if !strings.EqualFold(v.repoInfo.OwnerType, "User") {
		return ProvenanceVerdict{}, fmt.Sprintf("no CODEOWNERS at parent and %s is not a personal account", v.repoInfo.OwnerLogin), nil
	}
	return ProvenanceVerdict{}, fmt.Sprintf("committer %q is not repository owner %q", c.CommitterLogin, v.repoInfo.OwnerLogin), nil
}

func (v *verifier) checkReviewed(ctx context.Context, relPath string, c Commit) (ProvenanceVerdict, string, error) {
	pulls, err := v.getCommitPulls(ctx, c.SHA)
	if err != nil {
		return ProvenanceVerdict{}, "", err
	}
	fullRepo := v.owner + "/" + v.repo
	var merged []PullRequest
	for _, pr := range pulls {
		if pr.MergedAt == "" {
			continue
		}
		if pr.BaseRef != v.repoInfo.DefaultBranch {
			continue
		}
		if pr.BaseRepo != "" && !strings.EqualFold(pr.BaseRepo, fullRepo) {
			continue
		}
		merged = append(merged, pr)
	}
	if len(merged) == 0 {
		return ProvenanceVerdict{}, fmt.Sprintf("not from a merged pull request into %s (direct push)", v.repoInfo.DefaultBranch), nil
	}

	var reasons []string
	for _, pr := range merged {
		if pr.HeadSHA == "" {
			reasons = append(reasons, fmt.Sprintf("PR #%d has no head SHA", pr.Number))
			continue
		}
		reviews, err := v.getPullReviews(ctx, pr.Number)
		if err != nil {
			return ProvenanceVerdict{}, "", err
		}
		approvers := activeHeadApprovers(reviews, pr.HeadSHA, pr.AuthorLogin)
		if len(approvers) == 0 {
			reasons = append(reasons, fmt.Sprintf("PR #%d has no approving review on final head %s", pr.Number, shortSHA(pr.HeadSHA)))
			continue
		}
		mergeBase, err := v.findMergeBaseBeforePR(ctx, c, pr)
		if err != nil {
			return ProvenanceVerdict{}, "", err
		}
		co, err := v.readCodeowners(ctx, mergeBase)
		if err != nil {
			return ProvenanceVerdict{}, "", err
		}
		if !co.Present {
			reasons = append(reasons, fmt.Sprintf("PR #%d has no CODEOWNERS at base %s", pr.Number, shortSHA(mergeBase)))
			continue
		}
		owners := co.OwnersFor(relPath)
		if len(owners) == 0 {
			reasons = append(reasons, fmt.Sprintf("PR #%d has no CODEOWNERS owner for %s at base %s", pr.Number, relPath, shortSHA(mergeBase)))
			continue
		}
		for _, approver := range approvers {
			ok, err := v.matchesOwners(ctx, owners, approver)
			if err != nil {
				return ProvenanceVerdict{}, "", err
			}
			if ok {
				return ProvenanceVerdict{
					Trusted:           true,
					Method:            "reviewed",
					CodeownersBlobSHA: co.BlobSHA,
					PRNumber:          pr.Number,
					Approver:          approver,
				}, "", nil
			}
		}
		reasons = append(reasons, fmt.Sprintf("PR #%d approvers (%s) are not CODEOWNERS owners of %s at base %s",
			pr.Number, strings.Join(approvers, ", "), relPath, shortSHA(mergeBase)))
	}
	return ProvenanceVerdict{}, strings.Join(reasons, "; "), nil
}

// activeHeadApprovers returns the distinct non-bot reviewers (excluding the PR author) whose
// latest non-COMMENTED review state is APPROVED on headSHA.
func activeHeadApprovers(reviews []Review, headSHA, prAuthor string) []string {
	type decision struct {
		login    string
		state    string
		commitID string
	}
	latest := map[string]decision{}
	var order []string
	for _, r := range reviews {
		if r.UserLogin == "" || isBotAccount(r.UserLogin, r.UserType) {
			continue
		}
		state := strings.ToUpper(r.State)
		if state != "APPROVED" && state != "CHANGES_REQUESTED" && state != "DISMISSED" {
			continue
		}
		key := strings.ToLower(r.UserLogin)
		if _, exists := latest[key]; !exists {
			order = append(order, key)
		}
		latest[key] = decision{login: r.UserLogin, state: state, commitID: r.CommitID}
	}
	var approvers []string
	for _, key := range order {
		d := latest[key]
		if d.state != "APPROVED" || d.commitID != headSHA {
			continue
		}
		if prAuthor != "" && strings.EqualFold(d.login, prAuthor) {
			continue
		}
		approvers = append(approvers, d.login)
	}
	return approvers
}

// findMergeBaseBeforePR returns the commit SHA of the default branch immediately before pr
// was merged:
//   - for a merge commit (2+ parents): its first parent;
//   - for a squash or single-commit rebase merge: its parent;
//   - for a multi-commit rebase merge: walks back through rewritten commits belonging to pr
//     until reaching the parent of pr's first rewritten commit.
func (v *verifier) findMergeBaseBeforePR(ctx context.Context, c Commit, pr PullRequest) (string, error) {
	cur := c
	for step := 0; step < maxRebaseWalk; step++ {
		if len(cur.Parents) == 0 {
			return "", nil
		}
		if len(cur.Parents) >= 2 {
			return cur.Parents[0], nil
		}
		parent := cur.Parents[0]
		if pr.BaseSHA != "" && parent == pr.BaseSHA {
			return parent, nil
		}
		parentPulls, err := v.getCommitPulls(ctx, parent)
		if err != nil {
			return "", err
		}
		inSamePR := false
		for _, pp := range parentPulls {
			if pp.Number == pr.Number {
				inSamePR = true
				break
			}
		}
		if !inSamePR {
			return parent, nil
		}
		next, err := v.getCommit(ctx, parent)
		if err != nil {
			return "", err
		}
		cur = next
	}
	return "", fmt.Errorf("PR #%d exceeded %d commits while locating base before merge", pr.Number, maxRebaseWalk)
}

func (v *verifier) readCodeowners(ctx context.Context, ref string) (*Codeowners, error) {
	if ref == "" {
		return &Codeowners{Present: false}, nil
	}
	if co, ok := v.codeownersMemo[ref]; ok {
		return co, nil
	}
	for _, p := range CodeownersPaths {
		data, err := v.api.FileAt(ctx, v.owner, v.repo, p, ref)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s at %s: %w", p, shortSHA(ref), err)
		}
		co := ParseCodeowners(data)
		v.codeownersMemo[ref] = co
		return co, nil
	}
	absent := &Codeowners{Present: false}
	v.codeownersMemo[ref] = absent
	return absent, nil
}

func (v *verifier) matchesOwners(ctx context.Context, owners []Owner, login string) (bool, error) {
	// Check direct user owners first to avoid unnecessary team membership calls.
	for _, ow := range owners {
		if !ow.IsTeam() && strings.EqualFold(ow.Login, login) {
			return true, nil
		}
	}
	for _, ow := range owners {
		if !ow.IsTeam() {
			continue
		}
		key := strings.ToLower(ow.Org + "/" + ow.Team + ":" + login)
		if member, ok := v.teamMemo[key]; ok {
			if member {
				return true, nil
			}
			continue
		}
		member, err := v.api.TeamMember(ctx, ow.Org, ow.Team, login)
		if err != nil {
			return false, err
		}
		v.teamMemo[key] = member
		if member {
			return true, nil
		}
	}
	return false, nil
}

func (v *verifier) getCommit(ctx context.Context, sha string) (Commit, error) {
	if c, ok := v.commitMemo[sha]; ok {
		return c, nil
	}
	c, err := v.api.Commit(ctx, v.owner, v.repo, sha)
	if err != nil {
		return Commit{}, err
	}
	v.commitMemo[sha] = c
	return c, nil
}

func (v *verifier) getCommitPulls(ctx context.Context, sha string) ([]PullRequest, error) {
	if ps, ok := v.pullsMemo[sha]; ok {
		return ps, nil
	}
	ps, err := v.api.CommitPulls(ctx, v.owner, v.repo, sha)
	if err != nil {
		return nil, err
	}
	v.pullsMemo[sha] = ps
	return ps, nil
}

func (v *verifier) getPullReviews(ctx context.Context, number int) ([]Review, error) {
	if rs, ok := v.reviewsMemo[number]; ok {
		return rs, nil
	}
	rs, err := v.api.PullReviews(ctx, v.owner, v.repo, number)
	if err != nil {
		return nil, err
	}
	v.reviewsMemo[number] = rs
	return rs, nil
}

func isBotAccount(login, typ string) bool {
	return strings.EqualFold(typ, "Bot") || strings.HasSuffix(strings.ToLower(login), "[bot]")
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
