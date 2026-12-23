// Package stats builds a read-only report of factory throughput, quota share, first-push
// green rate and rework requests from the local journals, the host usage ledger and GitHub,
// with no model (docs/plan.md, phase 11).
//
// Nothing here writes to disk, mutates GitHub or invokes an LLM. Every metric is derived
// deterministically from journal entries, usage pool configuration and snapshots, and pull
// request metadata read from GitHub.
package stats

import "time"

// PR is the part of a GitHub pull request needed to measure merged changes, attribution and
// rework requests.
type PR struct {
	Number      int       `json:"number"`
	Title       string    `json:"title,omitempty"`
	URL         string    `json:"url,omitempty"`
	State       string    `json:"state"` // open, closed or merged (lowercase)
	HeadBranch  string    `json:"head_branch,omitempty"`
	Author      string    `json:"author,omitempty"`
	AuthorIsBot bool      `json:"author_is_bot,omitempty"`
	CreatedAt   time.Time `json:"created_at,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
	MergedAt    time.Time `json:"merged_at,omitempty"`
	Reviews     []Review  `json:"reviews,omitempty"`
}

// Merged reports whether the pull request has a merge timestamp (or merged state).
func (p PR) Merged() bool { return !p.MergedAt.IsZero() }

// Review is one submitted pull request review.
type Review struct {
	ID          string    `json:"id,omitempty"`
	Author      string    `json:"author,omitempty"`
	AuthorIsBot bool      `json:"author_is_bot,omitempty"`
	State       string    `json:"state"` // changes_requested, approved, commented, dismissed, pending
	SubmittedAt time.Time `json:"submitted_at,omitempty"`
}

// FirstPushOutcome classifies whether a lane run's first push reached green CI without
// failing CI or needing another push before review.
type FirstPushOutcome string

const (
	FirstPushNone     FirstPushOutcome = ""
	FirstPushGreen    FirstPushOutcome = "green"
	FirstPushNotGreen FirstPushOutcome = "not_green"
	FirstPushPending  FirstPushOutcome = "pending"
)

// Report is the complete factory metrics report for one project and reporting period.
type Report struct {
	Project     string         `json:"project"`
	Repo        string         `json:"repo"`
	Since       time.Time      `json:"since"`
	Until       time.Time      `json:"until"`
	PeriodDays  float64        `json:"period_days"`
	PeriodWeeks float64        `json:"period_weeks"`
	Merged      MergedStats    `json:"merged"`
	Share       ShareStats     `json:"share"`
	Quota       QuotaStats     `json:"quota"`
	FirstPush   FirstPushStats `json:"first_push"`
	Rework      ReworkStats    `json:"rework"`
	Wakes       WakeStats      `json:"wakes"`
	Habits      HabitStats     `json:"habits"`
	Shadow      ShadowStats    `json:"shadow"`
	Runners     []RunnerStats  `json:"runners"`
	Cells       []CellStats    `json:"cells,omitempty"` // with Options.BySizeModel

	CostByModel     []ModelCostRow `json:"cost_by_model"`
	CostByModelNote string         `json:"cost_by_model_note"`
}

// MergedStats reports merged pull requests in the period, split by factory vs operator,
// and normalized per calendar week and per week of subscription quota.
type MergedStats struct {
	Total               int      `json:"total"`
	Factory             int      `json:"factory"`
	Operator            int      `json:"operator"`
	OperatorLane        int      `json:"operator_lane"`   // merged PRs from operator-run lanes (`hyp claim --self`)
	OperatorDirect      int      `json:"operator_direct"` // merged PRs opened outside any lane
	PerCalendarWeek     float64  `json:"per_calendar_week"`
	FactoryPerCalWeek   float64  `json:"factory_per_calendar_week"`
	InQuotaWindow       int      `json:"in_quota_window,omitempty"`
	FactoryInQuotaWin   int      `json:"factory_in_quota_window,omitempty"`
	PerQuotaWeek        *float64 `json:"per_quota_week,omitempty"`
	FactoryPerQuotaWeek *float64 `json:"factory_per_quota_week,omitempty"`

	// FactoryPerQuotaWeekUnknown says why that figure is left out when the split is unknown.
	FactoryPerQuotaWeekUnknown string `json:"factory_per_quota_week_unknown,omitempty"`
}

// ShareStats compares the operator's share against the factory's across merged changes,
// subscription quota and active lane-hours.
type ShareStats struct {
	Changes   SharePair      `json:"changes"`
	Quota     QuotaSharePair `json:"quota"`
	LaneHours HoursSharePair `json:"lane_hours"`
}

// SharePair is a count split between operator and factory.
type SharePair struct {
	Total       int     `json:"total"`
	Factory     int     `json:"factory"`
	Operator    int     `json:"operator"`
	FactoryPct  float64 `json:"factory_pct"`
	OperatorPct float64 `json:"operator_pct"`
}

// QuotaSharePair is the subscription weekly quota split between operator and factory,
// alongside the configured target share when host pools are configured. The split is an
// estimate, from Basis; when SplitUnknown says why it is unknown, the split is left out.
type QuotaSharePair struct {
	Available      bool     `json:"available"`
	AccountWide    bool     `json:"account_wide"`
	TotalUsed      float64  `json:"total_used"`
	FactoryUsed    *float64 `json:"factory_used,omitempty"`
	OperatorUsed   *float64 `json:"operator_used,omitempty"`
	FactoryPct     *float64 `json:"factory_pct,omitempty"`
	OperatorPct    *float64 `json:"operator_pct,omitempty"`
	Basis          string   `json:"estimate_basis,omitempty"`
	SplitUnknown   string   `json:"split_unknown,omitempty"`
	TargetFactory  *float64 `json:"target_factory_pct,omitempty"`
	TargetOperator *float64 `json:"target_operator_pct,omitempty"`
}

// HoursSharePair is active lane-hours split between operator-run lanes and factory lanes.
type HoursSharePair struct {
	TotalHours    float64 `json:"total_hours"`
	FactoryHours  float64 `json:"factory_hours"`
	OperatorHours float64 `json:"operator_hours"`
	FactoryPct    float64 `json:"factory_pct"`
	OperatorPct   float64 `json:"operator_pct"`
}

// QuotaStats summarizes host subscription pools read from pools.toml and usage-<pool>.json.
type QuotaStats struct {
	Unpaced      bool        `json:"unpaced"`
	WindowStart  *time.Time  `json:"window_start,omitempty"`
	TotalUsed    float64     `json:"total_used"`
	FactoryUsed  *float64    `json:"factory_used,omitempty"`
	OperatorUsed *float64    `json:"operator_used,omitempty"`
	SplitUnknown string      `json:"split_unknown,omitempty"`
	Pools        []PoolStats `json:"pools"`
}

// PoolStats is one host subscription pool's weekly usage and operator/factory breakdown.
type PoolStats struct {
	Pool          string     `json:"pool"`
	Harness       string     `json:"harness"`
	Window        string     `json:"window"`
	ShortWindow   string     `json:"-"`
	Source        string     `json:"source,omitempty"`
	AccountWide   bool       `json:"account_wide"`
	Configured    bool       `json:"configured"`
	Missing       bool       `json:"missing,omitempty"`
	Stale         bool       `json:"stale,omitempty"`
	ResetPassed   bool       `json:"reset_passed,omitempty"`
	Error         string     `json:"error,omitempty"`
	WeeklyShare   *float64   `json:"weekly_share,omitempty"`
	WindowStart   *time.Time `json:"window_start,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	SeenAt        *time.Time `json:"seen_at,omitempty"`
	Used          float64    `json:"used"`
	FactoryUsed   *float64   `json:"factory_used,omitempty"`
	OperatorUsed  *float64   `json:"operator_used,omitempty"`
	Basis         string     `json:"estimate_basis,omitempty"`
	SplitUnknown  string     `json:"split_unknown,omitempty"`
	FactoryLanes  int        `json:"factory_lanes"`
	OperatorLanes int        `json:"operator_lanes"`
	FactoryHours  float64    `json:"factory_hours"`
	OperatorHours float64    `json:"operator_hours"`
}

// FirstPushStats measures how often a lane's first push goes green without failing CI or
// requiring another push before review.
type FirstPushStats struct {
	Evaluated         int      `json:"evaluated"`
	Green             int      `json:"green"`
	NotGreen          int      `json:"not_green"`
	Pending           int      `json:"pending"`
	RatePct           *float64 `json:"rate_pct,omitempty"`
	FactoryEvaluated  int      `json:"factory_evaluated"`
	FactoryGreen      int      `json:"factory_green"`
	FactoryRatePct    *float64 `json:"factory_rate_pct,omitempty"`
	OperatorEvaluated int      `json:"operator_evaluated"`
	OperatorGreen     int      `json:"operator_green"`
	OperatorRatePct   *float64 `json:"operator_rate_pct,omitempty"`
}

// ReworkStats counts reviewer "Request changes" rework requests (from GitHub reviews,
// deduplicated against journal review_wake entries) in the reporting period.
type ReworkStats struct {
	Requests         int            `json:"requests"`
	FactoryRequests  int            `json:"factory_requests"`
	OperatorRequests int            `json:"operator_requests"`
	PRsWithRework    int            `json:"prs_with_rework"`
	ReviewWakes      int            `json:"review_wakes"`
	ThreeRoundStops  int            `json:"three_round_stops"`
	PerMergedPR      *float64       `json:"per_merged_pr,omitempty"`
	ByAuthor         map[string]int `json:"by_author,omitempty"`
}

// WakeStats summarizes non-review wakes and local gate friction recorded in the project's
// journals during the reporting period.
type WakeStats struct {
	Total        int            `json:"total"`
	ByKind       map[string]int `json:"by_kind,omitempty"`
	VerifyFailed int            `json:"verify_failed"`
	PrePRFailed  int            `json:"pre_pr_failed"`
	NeedsYou     int            `json:"needs_you"`
	Parked       int            `json:"parked"`
	Overrides    int            `json:"overrides"` // Needs you lifted by `hyp lane override`
}

// Options supplies project metadata and local directories to Collect and Build.
type Options struct {
	Project   string
	Repo      string
	StateRoot string
	ConfigDir string
	BotLogins []string // optional extra bot logins (e.g. from adapter attribution.bots)
	Since     time.Time
	Until     time.Time
	// BySizeModel adds Report.Cells: the runner comparison per Size x harness/model.
	BySizeModel bool
}
