package stats

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tidefox/gh-hyperion/internal/foreman"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
	"github.com/tidefox/gh-hyperion/internal/watch"
)

// DefaultSinceDays is the default reporting window when --since is omitted (one week).
const DefaultSinceDays = 7

// ParseSince resolves a --since flag value relative to now.
// Accepted forms:
//   - empty: 7 days before now
//   - weeks: "<N>w" (e.g. "2w"), positive integer weeks before now
//   - days: "<N>d" (e.g. "7d", "30d"), positive integer days before now
//   - Go duration: e.g. "24h", "168h", positive duration before now
//   - date: "YYYY-MM-DD" (00:00:00Z UTC)
//   - timestamp: RFC 3339
func ParseSince(spec string, now time.Time) (time.Time, error) {
	nowUTC := now.UTC()
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nowUTC.Add(-DefaultSinceDays * 24 * time.Hour), nil
	}
	if strings.HasSuffix(spec, "w") && len(spec) > 1 {
		if n, err := strconv.Atoi(spec[:len(spec)-1]); err == nil {
			if n <= 0 {
				return time.Time{}, fmt.Errorf("--since %q must be a positive duration", spec)
			}
			return nowUTC.Add(-time.Duration(n) * 7 * 24 * time.Hour), nil
		}
	}
	if strings.HasSuffix(spec, "d") && len(spec) > 1 {
		if n, err := strconv.Atoi(spec[:len(spec)-1]); err == nil {
			if n <= 0 {
				return time.Time{}, fmt.Errorf("--since %q must be a positive duration", spec)
			}
			return nowUTC.Add(-time.Duration(n) * 24 * time.Hour), nil
		}
	}
	if d, err := time.ParseDuration(spec); err == nil {
		if d <= 0 {
			return time.Time{}, fmt.Errorf("--since %q must be a positive duration", spec)
		}
		return nowUTC.Add(-d), nil
	}
	if t, err := time.Parse("2006-01-02", spec); err == nil {
		if t.After(nowUTC) {
			return time.Time{}, fmt.Errorf("--since %q is in the future", spec)
		}
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, spec); err == nil {
		if t.UTC().After(nowUTC) {
			return time.Time{}, fmt.Errorf("--since %q is in the future", spec)
		}
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("--since %q: use a duration (7d, 2w, 24h), a date (YYYY-MM-DD), or RFC 3339", spec)
}

// Collect reads GitHub pull requests, local journals and host usage pools, then builds the
// complete Report. It writes nothing to disk or GitHub and calls no model.
func Collect(ctx context.Context, d Doer, owner, name string, opts Options) (Report, error) {
	if opts.Repo == "" {
		opts.Repo = owner + "/" + name
	}
	if opts.Project == "" {
		opts.Project = name
	}
	journals, err := ReadJournals(opts.StateRoot, opts.Project, opts.Until)
	if err != nil {
		return Report{}, err
	}
	quotaStats, quotaShare, err := ReadQuota(opts.StateRoot, opts.ConfigDir, journals.HostRuns, opts.Since, opts.Until)
	if err != nil {
		return Report{}, err
	}
	prs, err := FetchPRs(ctx, d, owner, name, opts.Since)
	if err != nil {
		return Report{}, err
	}
	return Build(opts, prs, journals, quotaStats, quotaShare), nil
}

// prOrigin classifies a pull request as factory, operator-lane or operator-direct.
type prOrigin int

const (
	originOperatorDirect prOrigin = iota
	originOperatorLane
	originFactory
)

// Build computes the full factory Report from already-fetched pull requests, parsed journals
// and evaluated quota pools. It is a pure function: no network, no disk I/O, no model.
func Build(opts Options, prs []PR, journals JournalData, quotaStats QuotaStats, quotaShare QuotaSharePair) Report {
	sinceUTC := opts.Since.UTC()
	untilUTC := opts.Until.UTC()
	periodDur := untilUTC.Sub(sinceUTC)
	if periodDur < 0 {
		periodDur = 0
	}
	periodDays := periodDur.Hours() / 24.0
	periodWeeks := periodDays / 7.0

	// Deduplicate PRs by number and index merged status by PR number.
	uniquePRs := deduplicatePRs(prs)
	prByNum := make(map[int]PR, len(uniquePRs))
	for _, pr := range uniquePRs {
		if pr.Number > 0 {
			prByNum[pr.Number] = pr
		}
	}

	// Index project lane runs by PR number and branch name (latest run wins on re-claim).
	runByPR := make(map[int]LaneRun, len(journals.ProjectRuns))
	runByBranch := make(map[string]LaneRun, len(journals.ProjectRuns))
	for _, r := range journals.ProjectRuns {
		if r.PR > 0 {
			runByPR[r.PR] = r
		}
		if r.Branch != "" {
			runByBranch[r.Branch] = r
		}
	}

	botSet := make(map[string]bool, len(opts.BotLogins))
	for _, b := range opts.BotLogins {
		b = strings.ToLower(strings.TrimSpace(b))
		if b != "" {
			botSet[b] = true
		}
	}

	classifyPR := func(pr PR) prOrigin {
		if r, ok := runByPR[pr.Number]; ok {
			if r.Operator {
				return originOperatorLane
			}
			return originFactory
		}
		if pr.HeadBranch != "" {
			if r, ok := runByBranch[pr.HeadBranch]; ok {
				if r.Operator {
					return originOperatorLane
				}
				return originFactory
			}
		}
		if pr.AuthorIsBot || isBotLogin(pr.Author, botSet) {
			return originFactory
		}
		return originOperatorDirect
	}

	// Determine the start of the quota window for merged-per-quota-week alignment.
	qStart := sinceUTC
	if quotaStats.WindowStart != nil && quotaStats.WindowStart.After(qStart) {
		qStart = *quotaStats.WindowStart
	}

	// 1. Merged changes and operator vs factory change share.
	var merged MergedStats
	for _, pr := range uniquePRs {
		if !pr.Merged() {
			continue
		}
		mt := pr.MergedAt.UTC()
		if mt.Before(sinceUTC) || mt.After(untilUTC) {
			continue
		}
		origin := classifyPR(pr)
		merged.Total++
		switch origin {
		case originFactory:
			merged.Factory++
		case originOperatorLane:
			merged.Operator++
			merged.OperatorLane++
		default:
			merged.Operator++
			merged.OperatorDirect++
		}
		if quotaStats.TotalUsed > 0 && !mt.Before(qStart) && !mt.After(untilUTC) {
			merged.InQuotaWindow++
			if origin == originFactory {
				merged.FactoryInQuotaWin++
			}
		}
	}

	if periodWeeks > 0 {
		merged.PerCalendarWeek = float64(merged.Total) / periodWeeks
		merged.FactoryPerCalWeek = float64(merged.Factory) / periodWeeks
	}
	if quotaStats.TotalUsed > 0 {
		v := float64(merged.InQuotaWindow) / quotaStats.TotalUsed
		merged.PerQuotaWeek = &v
	}
	switch {
	case quotaStats.SplitUnknown != "":
		merged.FactoryPerQuotaWeekUnknown = "quota split unknown: " + quotaStats.SplitUnknown
	case quotaStats.FactoryUsed != nil && *quotaStats.FactoryUsed > 0:
		v := float64(merged.FactoryInQuotaWin) / *quotaStats.FactoryUsed
		merged.FactoryPerQuotaWeek = &v
	}

	// 2. Operator vs factory share (changes, quota, active lane-hours).
	changeShare := SharePair{
		Total:    merged.Total,
		Factory:  merged.Factory,
		Operator: merged.Operator,
	}
	if merged.Total > 0 {
		changeShare.FactoryPct = (float64(merged.Factory) / float64(merged.Total)) * 100
		changeShare.OperatorPct = (float64(merged.Operator) / float64(merged.Total)) * 100
	}

	var fDur, oDur time.Duration
	for _, r := range journals.ProjectRuns {
		d := overlapDuration(r.Intervals, sinceUTC, untilUTC)
		if r.Operator {
			oDur += d
		} else {
			fDur += d
		}
	}
	hoursShare := HoursSharePair{
		TotalHours:    (fDur + oDur).Hours(),
		FactoryHours:  fDur.Hours(),
		OperatorHours: oDur.Hours(),
	}
	if hoursShare.TotalHours > 0 {
		hoursShare.FactoryPct = (hoursShare.FactoryHours / hoursShare.TotalHours) * 100
		hoursShare.OperatorPct = (hoursShare.OperatorHours / hoursShare.TotalHours) * 100
	}

	// 3. First-push green rate from project lane runs whose first push falls in [since, until].
	firstPush := computeFirstPush(journals.ProjectRuns, prByNum, sinceUTC, untilUTC)

	// 4. Rework requests (CHANGES_REQUESTED reviews deduplicated with journal review_wake).
	rework := computeRework(uniquePRs, journals.ProjectRuns, classifyPR, merged.Total, sinceUTC, untilUTC)

	// 5. Wakes and local gate friction in [since, until].
	wakes := computeWakes(journals.ProjectRuns, sinceUTC, untilUTC)

	// 6. The same, split by whether the lane's brief carried the habit block.
	habits := computeHabits(journals.ProjectRuns, prByNum, sinceUTC, untilUTC)

	// 7. Pacing decisions of pools in shadow mode, which admitted the claim anyway.
	shadow := computeShadow(journals.Shadow, sinceUTC, untilUTC)

	// 8. Headless against pane lanes, and by Size and model when asked.
	lanes := comparedLanes(journals.ProjectRuns, sinceUTC, untilUTC)
	weekly := weeklyWindows(quotaStats)
	var cells []CellStats
	if opts.BySizeModel {
		cells = computeCells(lanes, prByNum, weekly)
	}

	return Report{
		CostByModel:     computeModelCosts(journals.ProjectRuns, prByNum, quotaStats.Pools, sinceUTC, untilUTC),
		CostByModelNote: accountWideNote,

		Runners:     computeRunners(lanes, prByNum, weekly),
		Cells:       cells,
		Project:     opts.Project,
		Repo:        opts.Repo,
		Since:       sinceUTC,
		Until:       untilUTC,
		PeriodDays:  periodDays,
		PeriodWeeks: periodWeeks,
		Merged:      merged,
		Share: ShareStats{
			Changes:   changeShare,
			Quota:     quotaShare,
			LaneHours: hoursShare,
		},
		Quota:     quotaStats,
		FirstPush: firstPush,
		Rework:    rework,
		Wakes:     wakes,
		Habits:    habits,
		Shadow:    shadow,
	}
}

func computeFirstPush(runs []LaneRun, prByNum map[int]PR, sinceUTC, untilUTC time.Time) FirstPushStats {
	var fp FirstPushStats
	for _, r := range runs {
		if r.FirstPushAt.IsZero() || r.FirstPushAt.Before(sinceUTC) || r.FirstPushAt.After(untilUTC) {
			continue
		}
		outcome := classifyFirstPush(r, prByNum)
		switch outcome {
		case FirstPushGreen:
			fp.Evaluated++
			fp.Green++
			if r.Operator {
				fp.OperatorEvaluated++
				fp.OperatorGreen++
			} else {
				fp.FactoryEvaluated++
				fp.FactoryGreen++
			}
		case FirstPushNotGreen:
			fp.Evaluated++
			fp.NotGreen++
			if r.Operator {
				fp.OperatorEvaluated++
			} else {
				fp.FactoryEvaluated++
			}
		case FirstPushPending:
			fp.Pending++
		}
	}
	if fp.Evaluated > 0 {
		v := (float64(fp.Green) / float64(fp.Evaluated)) * 100
		fp.RatePct = &v
	}
	if fp.FactoryEvaluated > 0 {
		v := (float64(fp.FactoryGreen) / float64(fp.FactoryEvaluated)) * 100
		fp.FactoryRatePct = &v
	}
	if fp.OperatorEvaluated > 0 {
		v := (float64(fp.OperatorGreen) / float64(fp.OperatorEvaluated)) * 100
		fp.OperatorRatePct = &v
	}
	return fp
}

func classifyFirstPush(r LaneRun, prByNum map[int]PR) FirstPushOutcome {
	if r.FirstPushAt.IsZero() {
		return FirstPushNone
	}
	if r.FirstPushRed {
		return FirstPushNotGreen
	}
	if !r.FirstGreenAt.IsZero() {
		return FirstPushGreen
	}
	// Clean close without force or merged PR on GitHub with a single push and zero CI failures.
	if r.Pushes == 1 {
		if pr, ok := prByNum[r.PR]; ok && pr.Merged() {
			return FirstPushGreen
		}
		if r.Closed && !r.ForcedClose {
			return FirstPushGreen
		}
	}
	return FirstPushPending
}

func computeRework(prs []PR, runs []LaneRun, classifyPR func(PR) prOrigin, mergedTotal int, sinceUTC, untilUTC time.Time) ReworkStats {
	rw := ReworkStats{}
	seenReview := map[string]bool{}
	reworkPRs := map[int]bool{}
	byAuthor := map[string]int{}

	prMap := make(map[int]PR, len(prs))
	for _, pr := range prs {
		prMap[pr.Number] = pr
	}

	record := func(dedupKey string, prNum int, author string, isFactory bool) {
		if dedupKey != "" {
			if seenReview[dedupKey] {
				return
			}
			seenReview[dedupKey] = true
		}
		rw.Requests++
		if isFactory {
			rw.FactoryRequests++
		} else {
			rw.OperatorRequests++
		}
		if prNum > 0 {
			reworkPRs[prNum] = true
		}
		if author != "" {
			byAuthor[author]++
		}
	}

	// 1. GitHub pull request CHANGES_REQUESTED reviews submitted in [since, until].
	for _, pr := range prs {
		isFactory := classifyPR(pr) == originFactory
		for _, rev := range pr.Reviews {
			if strings.ToLower(rev.State) != watch.ReviewChangesRequested {
				continue
			}
			if rev.AuthorIsBot || strings.HasSuffix(strings.ToLower(rev.Author), "[bot]") {
				continue
			}
			if rev.SubmittedAt.IsZero() || rev.SubmittedAt.Before(sinceUTC) || rev.SubmittedAt.After(untilUTC) {
				continue
			}
			key := reviewDedupKey(pr.Number, rev.ID, rev.Author, rev.SubmittedAt)
			record(key, pr.Number, rev.Author, isFactory)
		}
	}

	// 2. Journal review_wake entries and three-round stops in [since, until].
	for _, r := range runs {
		for _, w := range r.ReviewWakes {
			if !w.Time.Before(sinceUTC) && !w.Time.After(untilUTC) {
				rw.ReviewWakes++
			}
			eventTime := w.SubmittedAt
			if eventTime.IsZero() {
				eventTime = w.Time
			}
			if eventTime.Before(sinceUTC) || eventTime.After(untilUTC) {
				continue
			}
			isFactory := !w.Operator
			if pr, ok := prMap[w.PR]; ok {
				isFactory = classifyPR(pr) == originFactory
			}
			key := reviewDedupKey(w.PR, w.ReviewID, w.Author, eventTime)
			record(key, w.PR, w.Author, isFactory)
		}
		for _, e := range r.Entries {
			ts := e.Time.UTC()
			if ts.Before(sinceUTC) || ts.After(untilUTC) {
				continue
			}
			if e.Kind == lanerec.KindNeedsYou && failureKind(e.Fields) == foreman.KindReviewRounds {
				rw.ThreeRoundStops++
			}
		}
	}

	rw.PRsWithRework = len(reworkPRs)
	if mergedTotal > 0 {
		v := float64(rw.Requests) / float64(mergedTotal)
		rw.PerMergedPR = &v
	}
	if len(byAuthor) > 0 {
		rw.ByAuthor = byAuthor
	}
	return rw
}

func reviewDedupKey(prNum int, id, author string, at time.Time) string {
	if id != "" {
		return fmt.Sprintf("pr:%d:id:%s", prNum, id)
	}
	return fmt.Sprintf("pr:%d:at:%s:%s", prNum, strings.ToLower(author), at.UTC().Format(time.RFC3339))
}

func computeWakes(runs []LaneRun, sinceUTC, untilUTC time.Time) WakeStats {
	ws := WakeStats{}
	byKind := map[string]int{}
	for _, r := range runs {
		for _, e := range r.Entries {
			ts := e.Time.UTC()
			if ts.Before(sinceUTC) || ts.After(untilUTC) {
				continue
			}
			switch e.Kind {
			case lanerec.KindWake:
				ws.Total++
				k := failureKind(e.Fields)
				if k == "" {
					k = "unknown"
				}
				byKind[k]++
			case lanerec.KindVerifyFailed:
				ws.VerifyFailed++
			case lanerec.KindPrePRFailed:
				ws.PrePRFailed++
			case lanerec.KindNeedsYou:
				ws.NeedsYou++
			case lanerec.KindParked:
				ws.Parked++
			case lanerec.KindOverride:
				ws.Overrides++
			}
		}
	}
	if len(byKind) > 0 {
		ws.ByKind = byKind
	}
	return ws
}

func deduplicatePRs(prs []PR) []PR {
	seen := make(map[int]bool, len(prs))
	out := make([]PR, 0, len(prs))
	for _, pr := range prs {
		if pr.Number > 0 {
			if seen[pr.Number] {
				continue
			}
			seen[pr.Number] = true
		}
		out = append(out, pr)
	}
	return out
}

func isBotLogin(login string, extra map[string]bool) bool {
	l := strings.ToLower(strings.TrimSpace(login))
	if l == "" {
		return false
	}
	if strings.HasSuffix(l, "[bot]") || extra[l] {
		return true
	}
	// Adapter attribution.bots may hold email addresses like "acme-bot[bot]@users.noreply.github.com".
	for entry := range extra {
		if user, _, ok := strings.Cut(entry, "@"); ok {
			user = strings.TrimSuffix(user, "[bot]")
			if user != "" && strings.EqualFold(user, strings.TrimSuffix(l, "[bot]")) {
				return true
			}
		}
	}
	return false
}
