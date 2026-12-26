// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"math/rand"
	"time"

	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	defaultReenqueueInterval = 60 * time.Second
	reenqueueRecentThreshold = 30 * time.Second
)

// PeriodicReenqueuer is a leader-elected manager.Runnable that re-enqueues
// non-terminal Jobs and active AgentSessions on leader acquisition and every 60s
// (+-20% jitter) using the synced manager cache.
type PeriodicReenqueuer struct {
	Client        client.Client
	Cache         cache.Cache
	Clock         clock.WithTicker
	Interval      time.Duration
	JitterRNG     *rand.Rand
	JobEvents     chan<- event.GenericEvent
	SessionEvents chan<- event.GenericEvent
}

// NeedLeaderElection ensures only the active leader runs the periodic re-enqueue.
func (r *PeriodicReenqueuer) NeedLeaderElection() bool {
	return true
}

// Start waits for cache sync, runs an immediate re-enqueue on leader acquisition,
// and repeats every Interval (+-20% jitter) until ctx is cancelled.
func (r *PeriodicReenqueuer) Start(ctx context.Context) error {
	logger := log.FromContext(ctx).WithName("anti-entropy")
	if r.Cache != nil && !r.Cache.WaitForCacheSync(ctx) {
		return nil
	}
	interval := r.Interval
	if interval <= 0 {
		interval = defaultReenqueueInterval
	}
	clk := r.Clock
	if clk == nil {
		clk = clock.RealClock{}
	}
	rng := r.JitterRNG
	if rng == nil {
		rng = rand.New(rand.NewSource(clk.Now().UnixNano()))
	}

	logger.Info("starting periodic anti-entropy re-enqueue", "interval", interval)
	r.ReenqueueAllNonTerminal(ctx)

	for {
		delay := time.Duration(float64(interval) * (0.8 + rng.Float64()*0.4))
		timer := clk.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C():
			r.ReenqueueAllNonTerminal(ctx)
		}
	}
}

// ReenqueueAllNonTerminal enqueues non-terminal Jobs, finished Jobs whose worker
// job may still run (mayRunAgain), and non-terminal AgentSessions
// from the synced cache, skipping Jobs observed within the last 30s.
func (r *PeriodicReenqueuer) ReenqueueAllNonTerminal(ctx context.Context) int {
	if r.Client == nil {
		return 0
	}
	now := time.Now()
	if r.Clock != nil {
		now = r.Clock.Now()
	}
	count := 0

	var jobs kubeadpv1alpha1.JobList
	if err := r.Client.List(ctx, &jobs); err == nil {
		for i := range jobs.Items {
			j := &jobs.Items[i]
			if isJobFinished(j.Status.Phase) && !mayRunAgain(j, now) {
				continue
			}
			if j.Status.Worker != nil && j.Status.Worker.ObservedAt != nil && now.Sub(j.Status.Worker.ObservedAt.Time) < reenqueueRecentThreshold {
				continue
			}
			count++
			if r.JobEvents != nil {
				select {
				case r.JobEvents <- event.GenericEvent{Object: j}:
				default:
				}
			}
		}
	}

	var sessions kubeadpv1alpha1.AgentSessionList
	if err := r.Client.List(ctx, &sessions); err == nil {
		for i := range sessions.Items {
			s := &sessions.Items[i]
			if !s.DeletionTimestamp.IsZero() {
				continue
			}
			if s.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseFailed ||
				(s.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseStopped && s.Spec.Suspended) {
				continue
			}
			count++
			if r.SessionEvents != nil {
				select {
				case r.SessionEvents <- event.GenericEvent{Object: s}:
				default:
				}
			}
		}
	}

	return count
}
