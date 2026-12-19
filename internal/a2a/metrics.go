// Copyright Contributors to the kubeadp project

// Package a2a holds the shared pieces of the A2A mesh control plane: the mesh
// token audience/claims vocabulary (keyset.go) and the operator metrics
// exported for the audit stream (SPEC §7.15, M5).
package a2a

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Bounded label vocabularies for the A2A metrics. Every value a caller hands
// to the record helpers is normalized onto one of these sets (or the "other"
// fallback), so the label cardinality of the exported series stays bounded no
// matter what daemons put in their audit rows.

// MessageResults is the bounded vocabulary for the result label of
// kubeadp_a2a_messages_total: the per-message outcome vocabulary of the daemon
// audit rows (SPEC §7.15: queued|injected|expired|dropped|rejected) plus
// "denied" for policy enforcement refusals and "other" as the fallback.
var MessageResults = map[string]bool{
	"delivered": true,
	"queued":    true,
	"injected":  true,
	"expired":   true,
	"dropped":   true,
	"rejected":  true,
	"denied":    true,
	"other":     true,
}

// DenialReasons is the bounded vocabulary for the reason label of
// kubeadp_a2a_messages_total and kubeadp_a2a_denied_total: the A2A policy
// enforcement refusal reasons (SPEC §7.4 steps 1–3 and §10.5) plus token
// revocation and "none" for successful messages.
var DenialReasons = map[string]bool{
	"none":              true,
	"unauthenticated":   true,
	"unknown_principal": true,
	"policy_denied":     true,
	"rate_limited":      true,
	"budget_exhausted":  true,
	"hop_limit":         true,
	"token_revoked":     true,
	"other":             true,
}

// BoundedResult normalizes an A2A message outcome onto the bounded result
// vocabulary, mapping "injected"/"queued" onto "delivered" for the aggregate
// series and anything unknown onto "other".
func BoundedResult(outcome string) string {
	switch outcome {
	case "injected", "queued", "delivered":
		return "delivered"
	case "expired", "dropped", "rejected":
		return outcome
	case "":
		return "other"
	default:
		if MessageResults[outcome] {
			return outcome
		}
		return "other"
	}
}

// BoundedReason normalizes an A2A refusal reason onto the bounded reason
// vocabulary; an empty reason maps to "none" and anything unknown to "other".
func BoundedReason(reason string) string {
	if reason == "" {
		return "none"
	}
	if DenialReasons[reason] {
		return reason
	}
	return "other"
}

var (
	a2aMessagesTotal *prometheus.CounterVec
	a2aDeniedTotal   *prometheus.CounterVec
	a2aBundleAge     prometheus.Gauge

	a2aMetricsOnce   sync.Once
	a2aBundleMu      sync.Mutex
	a2aBundleLoaded  time.Time
	a2aBundleUpdated bool
)

// registerA2AMetrics creates and registers the A2A audit metrics exactly once
// (guards against double registration when the package is used from both the
// server and the controller binaries; exported through the server's /metrics
// endpoint).
func registerA2AMetrics() {
	a2aMetricsOnce.Do(func() {
		a2aMessagesTotal = prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "kubeadp_a2a_messages_total",
				Help: "A2A mesh messages observed by the operator audit sink, by from/to team, outcome and refusal reason",
			},
			[]string{"from_team", "to_team", "result", "reason"},
		)
		a2aDeniedTotal = prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "kubeadp_a2a_denied_total",
				Help: "A2A policy enforcement denials observed by the operator audit sink, by refusal reason and namespace",
			},
			[]string{"reason", "namespace"},
		)
		a2aBundleAge = prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "kubeadp_a2a_bundle_age_seconds",
				Help: "Seconds since the operator last accepted an A2A policy bundle revision (0 when none was accepted yet)",
			},
		)
		prometheus.DefaultRegisterer.MustRegister(a2aMessagesTotal, a2aDeniedTotal, a2aBundleAge)
	})
}

// RecordMessage counts one observed A2A message for the aggregate series. The
// labels are normalized onto the bounded vocabularies; empty/unknown values
// fall back to "other"/"none" so the series cardinality stays bounded.
func RecordMessage(fromTeam, toTeam, outcome, reason string) {
	registerA2AMetrics()
	a2aMessagesTotal.WithLabelValues(
		boundedTeam(fromTeam), boundedTeam(toTeam),
		BoundedResult(outcome), BoundedReason(reason),
	).Inc()
}

// RecordDenied counts one A2A policy enforcement denial (SPEC §10.5). The
// reason is normalized onto the bounded vocabulary; an empty namespace falls
// back to "unknown".
func RecordDenied(reason, namespace string) {
	registerA2AMetrics()
	if namespace == "" {
		namespace = "unknown"
	}
	a2aDeniedTotal.WithLabelValues(BoundedReason(reason), namespace).Inc()
}

// MarkBundleLoaded records the time the operator accepted a policy bundle
// revision; BundleAgeSeconds is computed against the most recent such mark.
func MarkBundleLoaded(now time.Time) {
	registerA2AMetrics()
	a2aBundleMu.Lock()
	a2aBundleLoaded = now
	a2aBundleUpdated = true
	a2aBundleMu.Unlock()
}

// BundleAgeSeconds refreshes kubeadp_a2a_bundle_age_seconds from the most
// recent MarkBundleLoaded (0 when no bundle revision was accepted yet). Call
// it periodically (e.g. from the bundle watcher) so the gauge stays current.
func BundleAgeSeconds(now time.Time) float64 {
	registerA2AMetrics()
	a2aBundleMu.Lock()
	defer a2aBundleMu.Unlock()
	if !a2aBundleUpdated {
		a2aBundleAge.Set(0)
		return 0
	}
	age := now.Sub(a2aBundleLoaded).Seconds()
	if age < 0 {
		age = 0
	}
	a2aBundleAge.Set(age)
	return age
}

// boundedTeam normalizes a team label (an Agent peer group, or the fallback
// for an unresolvable team) onto a bounded, non-empty value.
func boundedTeam(team string) string {
	if team == "" {
		return "unknown"
	}
	return team
}
