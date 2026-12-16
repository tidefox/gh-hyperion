package ciledger

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

const msPerMinute = 60000.0

// ParseSince resolves a --since flag value relative to now.
// Accepted forms:
//   - empty: start of the current UTC billing month (YYYY-MM-01T00:00:00Z)
//   - days: "<N>d" (e.g. "7d", "30d"), positive integer days before now
//   - Go duration: e.g. "24h", "72h", "30m", positive duration before now
//   - date: "YYYY-MM-DD" (00:00:00Z UTC)
//   - timestamp: RFC 3339
func ParseSince(spec string, now time.Time) (time.Time, error) {
	nowUTC := now.UTC()
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return monthStartUTC(nowUTC), nil
	}
	if strings.HasSuffix(spec, "d") && len(spec) > 1 {
		daysStr := spec[:len(spec)-1]
		if n, err := strconv.Atoi(daysStr); err == nil {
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
	return time.Time{}, fmt.Errorf("--since %q: use a duration (7d, 24h), a date (YYYY-MM-DD), or RFC 3339", spec)
}

func monthStartUTC(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

type observation struct {
	workflow       string
	job            string
	event          string
	pr             int
	attempt        int
	billedMS       int64
	flakeMS        int64
	reruns         int
	failedAttempts int
	skippedJobs    int
	jobs           int
}

type groupKey struct {
	workflow string
	job      string
	event    string
	pr       int
	attempt  int
}

// Build aggregates workflow runs, jobs, and timing into a grouped Ledger.
// It is a pure function: no network, no disk writes.
//
// Invariants:
//   - Every run is counted at most once (deduplicated by run ID).
//   - Every job execution is counted at most once per attempt (deduplicated by job ID).
//   - The sum of BilledMS across Rows equals Totals.BilledMS and equals the sum of
//     per-run billable totals from Timing.
func Build(repo string, details []RunDetail, group []Dim, since, now time.Time) Ledger {
	if len(group) == 0 {
		group = DefaultGroup
	}
	sinceUTC := since.UTC()
	nowUTC := now.UTC()
	mStart := monthStartUTC(nowUTC)
	mEnd := mStart.AddDate(0, 1, 0)

	dims := make(map[Dim]bool, len(group))
	for _, d := range group {
		dims[d] = true
	}

	seenRun := make(map[int64]bool, len(details))
	byOSMS := make(map[string]int64)
	var obs []observation
	var runCount int
	var mtdBilledMS int64

	for _, det := range details {
		r := det.Run
		if r.ID != 0 {
			if seenRun[r.ID] {
				continue
			}
			seenRun[r.ID] = true
		}
		if !r.CreatedAt.IsZero() && r.CreatedAt.UTC().Before(sinceUTC) {
			continue
		}
		runCount++

		runObs, runMS, runOS := processRun(det)
		obs = append(obs, runObs...)
		for osName, ms := range runOS {
			byOSMS[osName] += ms
		}
		if !r.CreatedAt.IsZero() && !r.CreatedAt.UTC().Before(mStart) {
			mtdBilledMS += runMS
		} else if r.CreatedAt.IsZero() {
			mtdBilledMS += runMS
		}
	}

	buckets := make(map[groupKey]*Row)
	var totals Totals
	totals.Runs = runCount

	for _, o := range obs {
		var k groupKey
		if dims[DimWorkflow] {
			k.workflow = o.workflow
		}
		if dims[DimJob] {
			k.job = o.job
		}
		if dims[DimEvent] {
			k.event = o.event
		}
		if dims[DimPR] {
			k.pr = o.pr
		}
		if dims[DimAttempt] {
			k.attempt = o.attempt
		}

		row, ok := buckets[k]
		if !ok {
			row = &Row{}
			if dims[DimWorkflow] {
				row.Workflow = o.workflow
			}
			if dims[DimJob] {
				row.Job = o.job
			}
			if dims[DimEvent] {
				row.Event = o.event
			}
			if dims[DimPR] {
				v := o.pr
				row.PR = &v
			}
			if dims[DimAttempt] {
				v := o.attempt
				row.Attempt = &v
			}
			buckets[k] = row
		}

		row.BilledMS += o.billedMS
		row.FlakeMS += o.flakeMS
		row.Reruns += o.reruns
		row.FailedAttempts += o.failedAttempts
		row.SkippedJobs += o.skippedJobs
		row.Jobs += o.jobs

		totals.BilledMS += o.billedMS
		totals.FlakeMS += o.flakeMS
		totals.Reruns += o.reruns
		totals.FailedAttempts += o.failedAttempts
		totals.SkippedJobs += o.skippedJobs
		totals.Jobs += o.jobs
	}

	rows := make([]Row, 0, len(buckets))
	for _, r := range buckets {
		r.BilledMinutes = float64(r.BilledMS) / msPerMinute
		r.FlakeMinutes = float64(r.FlakeMS) / msPerMinute
		rows = append(rows, *r)
	}

	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.BilledMS != b.BilledMS {
			return a.BilledMS > b.BilledMS
		}
		if a.FlakeMS != b.FlakeMS {
			return a.FlakeMS > b.FlakeMS
		}
		if a.SkippedJobs != b.SkippedJobs {
			return a.SkippedJobs > b.SkippedJobs
		}
		if a.Workflow != b.Workflow {
			return a.Workflow < b.Workflow
		}
		if a.Job != b.Job {
			return a.Job < b.Job
		}
		if a.Event != b.Event {
			return a.Event < b.Event
		}
		if intPtrVal(a.PR) != intPtrVal(b.PR) {
			return intPtrVal(a.PR) < intPtrVal(b.PR)
		}
		return intPtrVal(a.Attempt) < intPtrVal(b.Attempt)
	})

	totals.BilledMinutes = float64(totals.BilledMS) / msPerMinute
	totals.FlakeMinutes = float64(totals.FlakeMS) / msPerMinute
	if totals.BilledMS > 0 {
		totals.FlakePct = (float64(totals.FlakeMS) / float64(totals.BilledMS)) * 100.0
	}
	if len(byOSMS) > 0 {
		totals.ByOSMS = byOSMS
		totals.ByOSMinutes = make(map[string]float64, len(byOSMS))
		for osName, ms := range byOSMS {
			totals.ByOSMinutes[osName] = float64(ms) / msPerMinute
		}
	}

	proj := buildProjection(sinceUTC, nowUTC, mStart, mEnd, totals.BilledMinutes, float64(mtdBilledMS)/msPerMinute)

	groupCopy := make([]Dim, len(group))
	copy(groupCopy, group)

	return Ledger{
		Repo:       repo,
		Since:      sinceUTC,
		Until:      nowUTC,
		GroupBy:    groupCopy,
		Rows:       rows,
		Totals:     totals,
		Projection: proj,
	}
}

func intPtrVal(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func buildProjection(sinceUTC, nowUTC, mStart, mEnd time.Time, periodBilledMin, mtdBilledMin float64) Projection {
	monthDur := mEnd.Sub(mStart)
	daysInMonth := int(math.Round(monthDur.Hours() / 24.0))
	periodDur := nowUTC.Sub(sinceUTC)
	if periodDur < 0 {
		periodDur = 0
	}
	periodDays := periodDur.Hours() / 24.0
	remDur := mEnd.Sub(nowUTC)
	if remDur < 0 {
		remDur = 0
	}
	remDays := remDur.Hours() / 24.0

	var dailyRate float64
	if periodDays > 0 {
		dailyRate = periodBilledMin / periodDays
	}

	p := Projection{
		BillingMonth:     mStart.Format("2006-01"),
		MonthStart:       mStart,
		MonthEnd:         mEnd,
		DaysInMonth:      daysInMonth,
		PeriodDays:       periodDays,
		RemainingDays:    remDays,
		DailyRateMinutes: dailyRate,
	}

	if !sinceUTC.After(mStart) {
		mtd := mtdBilledMin
		p.MonthToDateMinutes = &mtd
		p.ProjectedMinutes = mtdBilledMin + dailyRate*remDays
	} else {
		p.ProjectedMinutes = dailyRate * float64(daysInMonth)
	}
	return p
}

type jobBill struct {
	os string
	ms int64
}

// processRun reconciles one workflow run's jobs and timing so that every job execution is
// counted once per attempt and the observations' billed_ms sums identically to the run's
// billable total from timing.
func processRun(det RunDetail) ([]observation, int64, map[string]int64) {
	r := det.Run
	wf := workflowName(r)
	ev := r.Event
	if ev == "" {
		ev = "(unknown)"
	}
	pr := primaryPR(r.PullRequests)
	runAttempt := r.RunAttempt
	if runAttempt <= 0 {
		runAttempt = 1
	}

	// Deterministic OS order from timing.billable.
	osNames := make([]string, 0, len(det.Timing.Billable))
	for k := range det.Timing.Billable {
		osNames = append(osNames, k)
	}
	sort.Strings(osNames)

	osTotals := make(map[string]int64, len(osNames))
	jobBilling := make(map[int64]jobBill)
	var jobOrder []int64
	var runTotalMS int64

	for _, osName := range osNames {
		b := det.Timing.Billable[osName]
		var sumRuns int64
		for _, jr := range b.JobRuns {
			if _, exists := jobBilling[jr.JobID]; !exists {
				jobOrder = append(jobOrder, jr.JobID)
			}
			cur := jobBilling[jr.JobID]
			cur.os = osName
			cur.ms += jr.DurationMS
			jobBilling[jr.JobID] = cur
			sumRuns += jr.DurationMS
		}
		osTotal := b.TotalMS
		if osTotal == 0 && sumRuns > 0 {
			osTotal = sumRuns
		}
		if osTotal > 0 {
			osTotals[osName] = osTotal
			runTotalMS += osTotal
		}
	}

	// Deduplicate jobs by ID so a rerun or overlapping page is never double-counted.
	seenJob := make(map[int64]bool, len(det.Jobs))
	jobs := make([]Job, 0, len(det.Jobs))
	for _, j := range det.Jobs {
		if j.ID != 0 {
			if seenJob[j.ID] {
				continue
			}
			seenJob[j.ID] = true
		}
		jobs = append(jobs, j)
	}

	// Build initial observations for every job in /jobs?filter=all.
	obs := make([]observation, 0, len(jobs)+1)
	consumedJobID := make(map[int64]bool, len(jobs))
	matchedByOS := make(map[string]int64, len(osNames))

	for _, j := range jobs {
		att := j.RunAttempt
		if att <= 0 {
			att = runAttempt
		}
		var billed int64
		if jb, ok := jobBilling[j.ID]; ok {
			billed = jb.ms
			consumedJobID[j.ID] = true
			matchedByOS[jb.os] += jb.ms
		}
		name := j.Name
		if name == "" {
			name = fmt.Sprintf("job-%d", j.ID)
		}
		obs = append(obs, makeJobObs(wf, name, ev, pr, att, j.Status, j.Conclusion, billed))
	}

	// Any job_runs entry in timing that was not present in /jobs still counts toward billed time.
	for _, jid := range jobOrder {
		if consumedJobID[jid] {
			continue
		}
		jb := jobBilling[jid]
		matchedByOS[jb.os] += jb.ms
		if jb.ms == 0 {
			continue
		}
		obs = append(obs, makeJobObs(wf, fmt.Sprintf("job-%d", jid), ev, pr, runAttempt, r.Status, r.Conclusion, jb.ms))
	}

	// Reconcile any remaining per-OS total_ms not attributed via job_runs (e.g., when timing
	// omits job_runs, or total_ms exceeds the listed job_runs).
	for _, osName := range osNames {
		osTotal := osTotals[osName]
		diff := osTotal - matchedByOS[osName]
		if diff <= 0 {
			continue
		}
		b := det.Timing.Billable[osName]
		if len(b.JobRuns) == 0 && len(jobs) > 0 {
			idxs := candidateJobIndices(jobs, osName)
			if len(idxs) > 0 {
				alloc := allocateProportionally(diff, jobs, idxs)
				for k, idx := range idxs {
					addMS := alloc[k]
					if addMS == 0 {
						continue
					}
					obs[idx].billedMS += addMS
					if obs[idx].reruns > 0 || obs[idx].failedAttempts > 0 {
						obs[idx].flakeMS += addMS
					}
				}
				matchedByOS[osName] += diff
				continue
			}
		}
		// Unattributed remainder (does not inflate job count).
		isRerun := runAttempt > 1
		isFailed := isFailedConclusion(r.Status, r.Conclusion)
		var flake int64
		if isRerun || isFailed {
			flake = diff
		}
		obs = append(obs, observation{
			workflow: wf,
			job:      "(unattributed)",
			event:    ev,
			pr:       pr,
			attempt:  runAttempt,
			billedMS: diff,
			flakeMS:  flake,
		})
	}

	// A workflow run skipped with zero jobs is still visible in skipped_jobs.
	if len(jobs) == 0 && len(obs) == 0 && strings.EqualFold(r.Conclusion, "skipped") {
		obs = append(obs, observation{
			workflow:    wf,
			job:         "(workflow)",
			event:       ev,
			pr:          pr,
			attempt:     runAttempt,
			skippedJobs: 1,
		})
	}

	return obs, runTotalMS, osTotals
}

func makeJobObs(wf, jobName, ev string, pr, att int, status, conclusion string, billedMS int64) observation {
	isSkipped := strings.EqualFold(conclusion, "skipped")
	isRerun := att > 1
	isFailed := isFailedConclusion(status, conclusion)
	var flakeMS int64
	if isRerun || isFailed {
		flakeMS = billedMS
	}
	o := observation{
		workflow: wf,
		job:      jobName,
		event:    ev,
		pr:       pr,
		attempt:  att,
		billedMS: billedMS,
		flakeMS:  flakeMS,
		jobs:     1,
	}
	if isRerun {
		o.reruns = 1
	}
	if isFailed {
		o.failedAttempts = 1
	}
	if isSkipped {
		o.skippedJobs = 1
	}
	return o
}

// isFailedConclusion matches Hyperion's check classification: any completed job whose
// conclusion is not success, neutral, or skipped is a failed attempt.
func isFailedConclusion(status, conclusion string) bool {
	if !strings.EqualFold(status, "completed") {
		return false
	}
	switch strings.ToLower(conclusion) {
	case "", "success", "neutral", "skipped":
		return false
	default:
		return true
	}
}

func workflowName(r Run) string {
	if r.Name != "" {
		return r.Name
	}
	if r.Path != "" {
		return r.Path
	}
	if r.WorkflowID != 0 {
		return fmt.Sprintf("workflow-%d", r.WorkflowID)
	}
	return "(unknown)"
}

func primaryPR(prs []PRRef) int {
	best := 0
	for _, p := range prs {
		if p.Number > 0 && (best == 0 || p.Number < best) {
			best = p.Number
		}
	}
	return best
}

// candidateJobIndices picks non-skipped jobs matching osName by label, falling back to all
// non-skipped jobs when runner labels do not distinguish the OS.
func candidateJobIndices(jobs []Job, osName string) []int {
	osLower := strings.ToLower(osName)
	var matched, nonSkipped []int
	for i, j := range jobs {
		if strings.EqualFold(j.Conclusion, "skipped") {
			continue
		}
		nonSkipped = append(nonSkipped, i)
		for _, lbl := range j.Labels {
			l := strings.ToLower(lbl)
			if labelMatchesOS(l, osLower) {
				matched = append(matched, i)
				break
			}
		}
	}
	if len(matched) > 0 {
		return matched
	}
	return nonSkipped
}

func labelMatchesOS(label, osLower string) bool {
	switch {
	case strings.HasPrefix(osLower, "ubuntu"):
		return strings.Contains(label, "ubuntu") || strings.Contains(label, "linux")
	case strings.HasPrefix(osLower, "windows"):
		return strings.Contains(label, "windows")
	case strings.HasPrefix(osLower, "macos"):
		return strings.Contains(label, "macos")
	default:
		return strings.Contains(label, osLower)
	}
}

// allocateProportionally distributes totalMS across jobs[idxs] proportionally to each job's
// wall-clock duration (or equally when durations are zero), using the largest-remainder method
// so the allocations sum to totalMS identically.
func allocateProportionally(totalMS int64, jobs []Job, idxs []int) []int64 {
	n := len(idxs)
	out := make([]int64, n)
	if n == 0 || totalMS <= 0 {
		return out
	}
	weights := make([]int64, n)
	var sumW int64
	for k, idx := range idxs {
		j := jobs[idx]
		if !j.StartedAt.IsZero() && j.CompletedAt.After(j.StartedAt) {
			w := j.CompletedAt.Sub(j.StartedAt).Milliseconds()
			if w > 0 {
				weights[k] = w
				sumW += w
			}
		}
	}
	if sumW == 0 {
		for k := range weights {
			weights[k] = 1
		}
		sumW = int64(n)
	}

	type rem struct {
		idx int
		r   int64
	}
	rems := make([]rem, n)
	var assigned int64
	for k, w := range weights {
		num := totalMS * w
		q := num / sumW
		out[k] = q
		assigned += q
		rems[k] = rem{idx: k, r: num % sumW}
	}
	sort.Slice(rems, func(i, j int) bool {
		if rems[i].r != rems[j].r {
			return rems[i].r > rems[j].r
		}
		return rems[i].idx < rems[j].idx
	})
	left := totalMS - assigned
	for k := int64(0); k < left; k++ {
		out[rems[k].idx]++
	}
	return out
}
