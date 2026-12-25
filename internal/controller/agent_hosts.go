// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// AgentConditionDeprecatedOrchestrator warns that an Agent or its template
	// uses the deprecated spec.orchestrator field instead of spec.sessions.
	AgentConditionDeprecatedOrchestrator = "DeprecatedOrchestrator"

	// AgentConditionHostsChangeBlocked reports that a requested removal from
	// spec.hosts (or a template change) cannot be applied while matching
	// workloads still exist.
	AgentConditionHostsChangeBlocked = "HostsChangeBlocked"
)

// daemonCommandForHosts is the single bridge function mapping an Agent's
// effective host set to the container daemon command and legacy KUBEADP_ROLE
// environment variable.
//
// Bridge until part A (kubeadp-agent run):
//   - only jobs -> kubeadp-agent worker
//   - sessions (with or without jobs) -> kubeadp-agent orchestrator
//     (which already serves the complete job API alongside sessions)
//
// All other code must inspect effective hosts, never the command or KUBEADP_ROLE.
// Part A removes KUBEADP_ROLE and replaces this with `kubeadp-agent run`.
func daemonCommandForHosts(hosts []kubeadpv1alpha1.AgentHost) (command string, env []corev1.EnvVar) {
	daemon := "worker"
	if kubeadpv1alpha1.HostsContains(kubeadpv1alpha1.EffectiveHosts(hosts), kubeadpv1alpha1.AgentHostSessions) {
		daemon = "orchestrator"
	}
	return "exec kubeadp-agent " + daemon, []corev1.EnvVar{
		// Bridge until part A removes KUBEADP_ROLE.
		{Name: "KUBEADP_ROLE", Value: daemon},
	}
}

// resolveAgentHosts returns the desired effective host set for an Agent:
// agent.Spec.Hosts wins over tmpl.Spec.Hosts; without either, the Agent hosts
// both jobs and sessions.
func resolveAgentHosts(agent *kubeadpv1alpha1.Agent, tmpl *kubeadpv1alpha1.AgentTemplate) []kubeadpv1alpha1.AgentHost {
	if agent != nil && len(agent.Spec.Hosts) > 0 {
		return kubeadpv1alpha1.EffectiveHosts(agent.Spec.Hosts)
	}
	if tmpl != nil && len(tmpl.Spec.Hosts) > 0 {
		return kubeadpv1alpha1.EffectiveHosts(tmpl.Spec.Hosts)
	}
	return kubeadpv1alpha1.AllAgentHosts()
}

// effectiveAgentHosts returns the currently effective hosts of an Agent.
// It checks agent.Spec.Hosts first, then agent.Status.Hosts, then defaults to both.
func effectiveAgentHosts(agent *kubeadpv1alpha1.Agent) []kubeadpv1alpha1.AgentHost {
	return agent.EffectiveHosts()
}

// HostsJobs reports whether the Agent hosts jobs.
func HostsJobs(agent *kubeadpv1alpha1.Agent) bool {
	return agent.HostsJobs()
}

// HostsSessions reports whether the Agent hosts sessions.
func HostsSessions(agent *kubeadpv1alpha1.Agent) bool {
	return agent.HostsSessions()
}

// sessionsConfig returns the effective session configuration block of an Agent
// (spec.sessions, falling back to deprecated spec.orchestrator).
func sessionsConfig(agent *kubeadpv1alpha1.Agent) *kubeadpv1alpha1.OrchestratorConfig {
	if agent == nil {
		return &kubeadpv1alpha1.OrchestratorConfig{}
	}
	if cfg := agent.Spec.SessionsConfig(); cfg != nil {
		return cfg
	}
	return &kubeadpv1alpha1.OrchestratorConfig{}
}

// activeWorkloadsForAgent lists the names of running/queued Jobs and existing
// AgentSessions referencing the given Agent.
func activeWorkloadsForAgent(ctx context.Context, r client.Reader, agent *kubeadpv1alpha1.Agent) (jobs []string, sessions []string, err error) {
	var jobList kubeadpv1alpha1.JobList
	if err := r.List(ctx, &jobList, client.InNamespace(agent.Namespace)); err != nil {
		return nil, nil, fmt.Errorf("list jobs: %w", err)
	}
	for i := range jobList.Items {
		j := &jobList.Items[i]
		if j.Spec.AgentRef == nil || j.Spec.AgentRef.Name != agent.Name {
			continue
		}
		if j.Status.Phase == "" || j.Status.Phase == kubeadpv1alpha1.JobPhaseRunning || j.Status.Phase == kubeadpv1alpha1.JobPhaseQueued || j.Status.Phase == kubeadpv1alpha1.JobPhasePending {
			jobs = append(jobs, j.Name)
		}
	}
	sort.Strings(jobs)

	var sessionList kubeadpv1alpha1.AgentSessionList
	if err := r.List(ctx, &sessionList, client.InNamespace(agent.Namespace)); err != nil {
		return nil, nil, fmt.Errorf("list sessions: %w", err)
	}
	for i := range sessionList.Items {
		s := &sessionList.Items[i]
		if s.Spec.AgentRef.Name != agent.Name {
			continue
		}
		sessions = append(sessions, s.Name)
	}
	sort.Strings(sessions)
	return jobs, sessions, nil
}

// activeSessionsCount returns the number of AgentSessions on the Agent that are
// not paused (used by standby idle checks).
func activeSessionsCount(ctx context.Context, r client.Reader, agent *kubeadpv1alpha1.Agent) (int, error) {
	if !HostsSessions(agent) {
		return 0, nil
	}
	var sessionList kubeadpv1alpha1.AgentSessionList
	if err := r.List(ctx, &sessionList, client.InNamespace(agent.Namespace)); err != nil {
		return 0, fmt.Errorf("list sessions: %w", err)
	}
	count := 0
	for i := range sessionList.Items {
		s := &sessionList.Items[i]
		if s.Spec.AgentRef.Name != agent.Name {
			continue
		}
		if s.Spec.Suspended || s.Status.Paused || s.Status.Phase == kubeadpv1alpha1.AgentSessionPhaseStopped {
			continue
		}
		count++
	}
	return count, nil
}

// guardHostsChange checks whether switching from current to desired removes
// jobs or sessions while matching workloads still exist. If blocked, it returns
// the effective hosts to keep (preserving the blocked host kind) and a
// human-readable message naming the blocking workloads.
func guardHostsChange(current, desired []kubeadpv1alpha1.AgentHost, activeJobs, existingSessions []string) (effective []kubeadpv1alpha1.AgentHost, blockedMsg string) {
	curr := kubeadpv1alpha1.EffectiveHosts(current)
	want := kubeadpv1alpha1.EffectiveHosts(desired)
	keepJobs := kubeadpv1alpha1.HostsContains(want, kubeadpv1alpha1.AgentHostJobs)
	keepSessions := kubeadpv1alpha1.HostsContains(want, kubeadpv1alpha1.AgentHostSessions)

	var reasons []string
	if kubeadpv1alpha1.HostsContains(curr, kubeadpv1alpha1.AgentHostJobs) && !keepJobs && len(activeJobs) > 0 {
		keepJobs = true
		reasons = append(reasons, fmt.Sprintf("cannot remove jobs while running or queued jobs exist: %s", strings.Join(activeJobs, ", ")))
	}
	if kubeadpv1alpha1.HostsContains(curr, kubeadpv1alpha1.AgentHostSessions) && !keepSessions && len(existingSessions) > 0 {
		keepSessions = true
		reasons = append(reasons, fmt.Sprintf("cannot remove sessions while sessions exist: %s", strings.Join(existingSessions, ", ")))
	}

	if len(reasons) > 0 {
		// Keep the currently running host set unchanged until all blocking
		// workloads finish so the Deployment does not roll partway through.
		return curr, strings.Join(reasons, "; ")
	}
	effective = make([]kubeadpv1alpha1.AgentHost, 0, 2)
	if keepJobs {
		effective = append(effective, kubeadpv1alpha1.AgentHostJobs)
	}
	if keepSessions {
		effective = append(effective, kubeadpv1alpha1.AgentHostSessions)
	}
	if len(effective) == 0 {
		effective = kubeadpv1alpha1.AllAgentHosts()
	}
	return effective, ""
}

// hostsEqual reports whether two AgentHost slices contain the same effective set.
func hostsEqual(a, b []kubeadpv1alpha1.AgentHost) bool {
	return kubeadpv1alpha1.HostsEqual(a, b)
}

// migrateHostsFromDeployment inspects an existing Deployment's KUBEADP_ROLE
// env var when an upgraded Agent has no spec.hosts, no template spec.hosts, and
// no status.hosts yet. Returns the migrated host slice (nil when no migration
// applies) and the legacy role string found.
func (r *AgentReconciler) migrateHostsFromDeployment(ctx context.Context, agent *kubeadpv1alpha1.Agent, tmpl *kubeadpv1alpha1.AgentTemplate) ([]kubeadpv1alpha1.AgentHost, string, error) {
	if len(agent.Spec.Hosts) > 0 || len(agent.Status.Hosts) > 0 {
		return nil, "", nil
	}
	if tmpl != nil && len(tmpl.Spec.Hosts) > 0 {
		return nil, "", nil
	}
	var dep appsv1.Deployment
	err := r.Get(ctx, types.NamespacedName{Namespace: agent.Namespace, Name: ServerDeploymentName(agent.Name)}, &dep)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("get deployment for hosts migration: %w", err)
	}
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name != ServerContainerName {
			continue
		}
		for _, e := range c.Env {
			if e.Name != "KUBEADP_ROLE" {
				continue
			}
			switch e.Value {
			case "worker":
				return []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, "worker", nil
			case "orchestrator":
				return []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, "orchestrator", nil
			}
		}
	}
	return nil, "", nil
}
