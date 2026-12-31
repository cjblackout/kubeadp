// Copyright Contributors to the kubeadp project

package controller

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// oomKillObservation is the outcome of inspecting an Agent's server pod for
// out-of-memory kills of its main container.
type oomKillObservation struct {
	// Active reports whether the container is currently down or crash-looping
	// because of an out-of-memory kill (shown on the ServerHealthy condition).
	Active bool
	// FinishedAt is the termination time of the newest observed kill; zero
	// when no out-of-memory kill was seen.
	FinishedAt metav1.Time
	// ExitCode of the newest observed kill.
	ExitCode int32
}

// observeServerContainerOOM reads the server container of one pod. The
// container's newest termination record decides: when its reason is
// OOMKilled, the kill is reported; it stays Active until the container has
// restarted past it (a Running start newer than the kill), because
// Kubernetes keeps the stale OOMKilled record in lastState long after a
// healthy restart.
func observeServerContainerOOM(pod *corev1.Pod) oomKillObservation {
	obs := oomKillObservation{}
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		if cs.Name != ServerContainerName {
			continue
		}
		term := newestTermination(cs)
		if term == nil || term.Reason != "OOMKilled" {
			return obs
		}
		obs.FinishedAt = term.FinishedAt
		obs.ExitCode = term.ExitCode
		if cs.State.Running == nil || !cs.State.Running.StartedAt.After(term.FinishedAt.Time) {
			obs.Active = true
		}
		return obs
	}
	return obs
}

// newestTermination returns the most recent termination record of a container,
// preferring the current state over the last state.
func newestTermination(cs *corev1.ContainerStatus) *corev1.ContainerStateTerminated {
	cur, last := cs.State.Terminated, cs.LastTerminationState.Terminated
	switch {
	case cur == nil:
		return last
	case last == nil:
		return cur
	case cur.FinishedAt.After(last.FinishedAt.Time):
		return cur
	default:
		return last
	}
}

// observeServerOOM inspects the Agent's server pod for out-of-memory kills of
// the main container. Every distinct kill (a termination newer than the one
// recorded on the Agent) bumps status.worker.oomKillCount, records
// status.worker.lastOOMKillAt and warns once. The kill observation itself is
// reported to the caller for the ServerHealthy condition.
func (r *AgentReconciler) observeServerOOM(ctx context.Context, agent *kubeadpv1alpha1.Agent) oomKillObservation {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(agent.Namespace), client.MatchingLabels(getServerLabels(agent.Name))); err != nil {
		return oomKillObservation{}
	}
	// During a rollout the Agent has two pods: the newest kill counts.
	obs := oomKillObservation{}
	for i := range pods.Items {
		if o := observeServerContainerOOM(&pods.Items[i]); o.FinishedAt.After(obs.FinishedAt.Time) {
			obs = o
		}
	}

	var recorded *metav1.Time
	if agent.Status.Worker != nil {
		recorded = agent.Status.Worker.LastOOMKillAt
	}
	if obs.FinishedAt.IsZero() || (recorded != nil && !obs.FinishedAt.After(recorded.Time)) {
		// No kill, or one that is already recorded.
		obs.FinishedAt = metav1.Time{}
		return obs
	}

	if agent.Status.Worker == nil {
		agent.Status.Worker = &kubeadpv1alpha1.WorkerStatus{}
	}
	agent.Status.Worker.OOMKillCount++
	at := obs.FinishedAt
	agent.Status.Worker.LastOOMKillAt = &at
	r.Recorder.Eventf(agent, nil, corev1.EventTypeWarning, "OOMKilled", "Server",
		"The server container was killed by the kernel out-of-memory killer (exit code %d); it restarts automatically", obs.ExitCode)
	return obs
}
