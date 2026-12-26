// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// QuotaEnforcement is the enforcement mode for provider-backed quota.
// The worker evaluates the provider snapshot and the operator enforces the decision.
type QuotaEnforcement string

const (
	// QuotaEnforcementOff disables provider quota enforcement entirely.
	// Jobs and sessions are admitted without any provider check.
	QuotaEnforcementOff QuotaEnforcement = "Off"
	// QuotaEnforcementAudit evaluates provider quota, records the would-deny decision,
	// and schedules the Job anyway. The reason is recorded on an annotation and an event.
	QuotaEnforcementAudit QuotaEnforcement = "Audit"
	// QuotaEnforcementWarn accepts the Job but holds it (phase Pending, reason HeldForQuota)
	// until a user overrides it or re-applies the Job.
	QuotaEnforcementWarn QuotaEnforcement = "Warn"
	// QuotaEnforcementStrict fails the Job immediately with a QuotaDenied condition.
	QuotaEnforcementStrict QuotaEnforcement = "Strict"
)

// QuotaWindowName identifies a provider window in a snapshot.
type QuotaWindowName string

const (
	// QuotaWindowFiveHour is the rolling five-hour provider window.
	QuotaWindowFiveHour QuotaWindowName = "five_hour"
	// QuotaWindowWeekly is the calendar-week provider window (7 days since its reset).
	QuotaWindowWeekly QuotaWindowName = "weekly"
	// QuotaWindowWeeklyOpus is the weekly Opus model quota window.
	QuotaWindowWeeklyOpus QuotaWindowName = "weekly_opus"
	// QuotaWindowWeeklySonnet is the weekly Sonnet model quota window.
	QuotaWindowWeeklySonnet QuotaWindowName = "weekly_sonnet"
	// QuotaWindowWeeklyOauthApps is the weekly OAuth apps quota window.
	QuotaWindowWeeklyOauthApps QuotaWindowName = "weekly_oauth_apps"
	// QuotaWindowExtraUsage is the extra usage / overage quota window.
	QuotaWindowExtraUsage QuotaWindowName = "extra_usage"
	// QuotaWindowRequestsPerMinute is a burst window derived from provider tokens.
	QuotaWindowRequestsPerMinute QuotaWindowName = "requests_per_minute"
	// QuotaWindowTokensPerMinute is a token-burst window derived from provider tokens.
	QuotaWindowTokensPerMinute QuotaWindowName = "tokens_per_minute"
	// QuotaWindowBudget is a ledger budget window (tokens or cost).
	QuotaWindowBudget QuotaWindowName = "budget"
)

// ConditionTypeQuotaOK is the Agent condition type for provider quota health.
// It reports whether provider quota is configured, reachable and within the
// configured thresholds.
const ConditionTypeQuotaOK = "QuotaOK"

// QuotaProviderStatus is the worker's view of the provider for a window.
type QuotaProviderStatus string

const (
	// QuotaProviderStatusAllowed means the provider reports within quota.
	QuotaProviderStatusAllowed QuotaProviderStatus = "allowed"
	// QuotaProviderStatusRejected means the provider reports quota exhausted.
	QuotaProviderStatusRejected QuotaProviderStatus = "rejected"
	// QuotaProviderStatusUnknown means the provider did not report a status.
	QuotaProviderStatusUnknown QuotaProviderStatus = "unknown"
)

// QuotaProvider configures provider-backed quota enforcement on an Agent.
// When set, the worker exposes normalised quota snapshots and the operator
// enforces them according to enforcement mode.
type QuotaProvider struct {
	// Enforcement is how the operator treats a would-deny decision.
	// Defaults to "Warn".
	// +optional
	// +kubebuilder:validation:Enum=Off;Audit;Warn;Strict
	// +kubebuilder:default=Warn
	Enforcement QuotaEnforcement `json:"enforcement,omitempty"`

	// Windows configures per-window thresholds used by the operator's calculation.
	// +optional
	Windows *QuotaWindows `json:"windows,omitempty"`

	// AccountKey identifies the provider account (e.g. an API key name or project id)
	// in the refresh request. When empty, the worker uses its default account.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	AccountKey string `json:"accountKey,omitempty"`

	// StaleAfter is how old a snapshot may be before it is considered stale.
	// Defaults to 6h.
	// +optional
	// +kubebuilder:default="6h"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^(|[0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	StaleAfter metav1.Duration `json:"staleAfter,omitempty"`

	// MinRefreshInterval is the minimum interval between automatic refresh
	// probes per account. Defaults to 60s. A refresh is only issued when
	// more than this much time has passed since the last one.
	// +optional
	// +kubebuilder:default="60s"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^(|[0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	MinRefreshInterval metav1.Duration `json:"minRefreshInterval,omitempty"`

	// Budgets is the optional ledger budget configuration. Budgets describe the
	// spending limits the provider would enforce; they are informational for the
	// operator's calculation but are reflected in the snapshot.
	// +optional
	Budgets *QuotaBudgets `json:"budgets,omitempty"`
}

// QuotaWindows configures per-window thresholds.
type QuotaWindows struct {
	// FiveHour configures the five-hour provider window.
	// +optional
	FiveHour *QuotaWindow `json:"fiveHour,omitempty"`

	// Weekly configures the calendar-week provider window.
	// +optional
	Weekly *QuotaWindow `json:"weekly,omitempty"`
}

// QuotaWindow configures thresholds for one provider window.
type QuotaWindow struct {
	// MinRemainingPercent is the minimum remaining percentage below which the
	// window is considered exhausted. When unset, the defaults are used: 10 for
	// five_hour and 5 for weekly. An explicit 0 means 0 (the window is exhausted
	// only when the remaining percentage is below zero).
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	MinRemainingPercent *int32 `json:"minRemainingPercent,omitempty"`

	// Pacing (weekly only) enables weekly pacing: the window is usable when the
	// weekly used amount is at or below the pace for the amount of week elapsed.
	// +optional
	Pacing bool `json:"pacing,omitempty"`

	// ReservePercent is subtracted from the usable percentage when computing
	// can_use_percent. Defaults to 0.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	ReservePercent int32 `json:"reservePercent,omitempty"`
}

// QuotaBudgets configures optional ledger budgets.
type QuotaBudgets struct {
	// FiveHour is the token budget for the five-hour window.
	// +optional
	FiveHour *QuotaBudget `json:"fiveHour,omitempty"`

	// Weekly is the token budget for the weekly window.
	// +optional
	Weekly *QuotaBudget `json:"weekly,omitempty"`

	// CostUSD is the optional total cost budget in US dollars. It is
	// informational only and is not enforced; use the per-window costUSD
	// (fiveHour/weekly) for an actual cost cap, which the worker enforces.
	// +optional
	// +kubebuilder:validation:Pattern=`^(|[0-9]+(\.[0-9]+)?)$`
	CostUSD string `json:"costUSD,omitempty"`
}

// QuotaBudget is a token or cost budget.
type QuotaBudget struct {
	// Tokens is the token budget for the window.
	// +optional
	// +kubebuilder:validation:Minimum=0
	Tokens int64 `json:"tokens,omitempty"`

	// CostUSD is the cost budget in US dollars.
	// +optional
	// +kubebuilder:validation:Pattern=`^(|[0-9]+(\.[0-9]+)?)$`
	CostUSD string `json:"costUSD,omitempty"`
}

// QuotaStatus is the observed provider quota state of an Agent, mirrored from the
// worker's /quota response. It replaces none of the existing Worker status fields;
// status.worker.quota remains a deprecated copy of the worker bucket list.
type QuotaStatus struct {
	// Snapshots are the last mirrored provider snapshots, one per engine/account.
	// +optional
	// +listType=atomic
	Snapshots []QuotaSnapshotStatus `json:"snapshots,omitempty"`

	// CanUsePercent is the operator's computed can-use percentage (0-100) from the
	// latest decision. 100 means fully usable.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	CanUsePercent int32 `json:"canUsePercent,omitempty"`

	// Enforcement is the effective enforcement mode.
	// +optional
	Enforcement QuotaEnforcement `json:"enforcement,omitempty"`

	// LastDecision is the last decision the operator made.
	// +optional
	LastDecision *QuotaDecisionStatus `json:"lastDecision,omitempty"`

	// AuditWouldDenyCount is how many times enforcement=Audit recorded a would-deny.
	// +optional
	AuditWouldDenyCount int32 `json:"auditWouldDenyCount,omitempty"`

	// DenyCount is how many times enforcement=Strict refused a start.
	// +optional
	DenyCount int32 `json:"denyCount,omitempty"`

	// HoldCount is how many times enforcement=Warn held a Job.
	// +optional
	HoldCount int32 `json:"holdCount,omitempty"`

	// FetchedAt is when the snapshots were last fetched from the worker.
	// +optional
	FetchedAt *metav1.Time `json:"fetchedAt,omitempty"`

	// LastReadError is the error of the last failed provider quota read; it is
	// empty when the last read succeeded.
	// +optional
	LastReadError string `json:"lastReadError,omitempty"`

	// LastFailedReadAt is when the last failed provider quota read happened.
	// +optional
	LastFailedReadAt *metav1.Time `json:"lastFailedReadAt,omitempty"`

	// Blocked is whether a start is blocked right now according to the last
	// mirrored snapshot. It is a mode-independent fact: the enforcement mode
	// decides what happens (refused, held or accepted with a warning).
	// +optional
	Blocked bool `json:"blocked,omitempty"`

	// BlockedMessage is the human-readable reason for Blocked, including the
	// current numbers. It is empty when Blocked is false.
	// +optional
	BlockedMessage string `json:"blockedMessage,omitempty"`

	// OverrideCount is how many times a start went through despite a
	// provider quota violation via the kubeadp.io/quota-override annotation.
	// +optional
	OverrideCount int32 `json:"overrideCount,omitempty"`
}

// QuotaSnapshotStatus is one mirrored provider snapshot.
type QuotaSnapshotStatus struct {
	// Engine is the worker engine the snapshot belongs to.
	// +optional
	Engine string `json:"engine,omitempty"`

	// AccountKey is the provider account the snapshot belongs to.
	// +optional
	AccountKey string `json:"accountKey,omitempty"`

	// Provider is the provider the snapshot was obtained from.
	// +optional
	Provider string `json:"provider,omitempty"`

	// Source is how the snapshot was obtained: native, ledger or none.
	// +optional
	Source string `json:"source,omitempty"`

	// Via is the mechanism that produced the snapshot: probe, passive or ledger.
	// +optional
	Via string `json:"via,omitempty"`

	// FetchedAt is when the snapshot was fetched.
	// +optional
	FetchedAt metav1.Time `json:"fetchedAt,omitempty"`

	// Stale is true when the snapshot is expired: it is older than the stale
	// threshold or any of its windows has passed its reset time. A stale
	// snapshot is never used for pacing or admission.
	// +optional
	Stale bool `json:"stale,omitempty"`

	// Note is an optional provider note.
	// +optional
	Note string `json:"note,omitempty"`

	// Windows are the normalised quota windows.
	// +optional
	// +listType=atomic
	Windows []QuotaWindowStatus `json:"windows,omitempty"`
}

// QuotaWindowStatus is one normalised quota window in a snapshot.
type QuotaWindowStatus struct {
	// Name is the window name.
	// +optional
	// +kubebuilder:validation:Enum=five_hour;weekly;weekly_opus;weekly_sonnet;weekly_oauth_apps;extra_usage;requests_per_minute;tokens_per_minute;budget
	Name QuotaWindowName `json:"name,omitempty"`

	// Group is the provider group the window belongs to.
	// +optional
	Group string `json:"group,omitempty"`

	// UsedPercent is the used percentage (0-100).
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	UsedPercent int32 `json:"usedPercent,omitempty"`

	// RemainingPercent is the remaining percentage (0-100).
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	RemainingPercent int32 `json:"remainingPercent,omitempty"`

	// ResetsAt is when the window resets.
	// +optional
	ResetsAt *metav1.Time `json:"resetsAt,omitempty"`

	// Stale is true when the window's reset time has already passed: the
	// usage values describe a finished period.
	// +optional
	Stale bool `json:"stale,omitempty"`

	// ProviderStatus is the provider's reported status for the window.
	// +optional
	// +kubebuilder:validation:Enum=allowed;rejected;unknown
	ProviderStatus QuotaProviderStatus `json:"providerStatus,omitempty"`
}

// QuotaDecisionStatus is the last quota decision the operator made for an Agent.
type QuotaDecisionStatus struct {
	// Time is when the decision was made.
	// +optional
	Time metav1.Time `json:"time,omitempty"`

	// Allowed is whether the Job/session was admitted.
	// +optional
	Allowed bool `json:"allowed,omitempty"`

	// WouldDeny is whether the provider would have denied without enforcement.
	// +optional
	WouldDeny bool `json:"wouldDeny,omitempty"`

	// Reason is a human-readable summary of the decision.
	// +optional
	Reason string `json:"reason,omitempty"`
}
