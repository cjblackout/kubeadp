// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

const (
	// HindsightSourceExplicit indicates the bank was explicitly set on the resource.
	HindsightSourceExplicit = "explicit"
	// HindsightSourceProject indicates the bank was resolved from a Project.
	HindsightSourceProject = "project"
	// HindsightSourceWorker indicates the bank was resolved from the worker-wide default.
	HindsightSourceWorker = "worker"

	// ConditionTypeMemoryBankResolved reports whether an Agent has a single
	// unambiguous default Hindsight memory bank.
	ConditionTypeMemoryBankResolved = "MemoryBankResolved"
	// ReasonSeveralProjects indicates an Agent lists multiple Projects and has
	// no explicit worker.hindsight.bank, so no default bank is guessed.
	ReasonSeveralProjects = "SeveralProjects"
)

func projectHindsightBank(ctx context.Context, c client.Reader, namespace, projectName string) string {
	if projectName == "" {
		return ""
	}
	if c != nil {
		var proj kubeadpv1alpha1.Project
		if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: projectName}, &proj); err == nil {
			if proj.Spec.Hindsight != nil && proj.Spec.Hindsight.Bank != "" {
				return proj.Spec.Hindsight.Bank
			}
		}
	}
	return kubeadp.NormalizeBankName(projectName)
}

func agentWorkerHindsightBank(agent *kubeadpv1alpha1.Agent) string {
	if agent != nil && agent.Spec.Worker != nil && agent.Spec.Worker.Hindsight != nil && agent.Spec.Worker.Hindsight.Bank != "" {
		return agent.Spec.Worker.Hindsight.Bank
	}
	return ""
}

// ResolveAgentHindsightBank resolves the effective default Hindsight bank and its source for an Agent.
// With exactly one Project: its bank (spec.hindsight.bank or normalized project name).
// With several Projects: only worker.hindsight.bank, otherwise none (never guess the first project).
func ResolveAgentHindsightBank(ctx context.Context, c client.Reader, agent *kubeadpv1alpha1.Agent) (string, string) {
	if agent == nil {
		return "", ""
	}
	if len(agent.Spec.Projects) == 1 && agent.Spec.Projects[0].Name != "" {
		if bank := projectHindsightBank(ctx, c, agent.Namespace, agent.Spec.Projects[0].Name); bank != "" {
			return bank, HindsightSourceProject
		}
	}
	if bank := agentWorkerHindsightBank(agent); bank != "" {
		return bank, HindsightSourceWorker
	}
	return "", ""
}

// agentMemoryBankCondition reports whether an Agent resolved a default
// Hindsight bank without guessing across multiple Projects.
func agentMemoryBankCondition(agent *kubeadpv1alpha1.Agent, bank, source string) metav1.Condition {
	var gen int64
	numProjects := 0
	if agent != nil {
		gen = agent.Generation
		numProjects = len(agent.Spec.Projects)
	}
	if bank != "" {
		return metav1.Condition{
			Type:               ConditionTypeMemoryBankResolved,
			Status:             metav1.ConditionTrue,
			Reason:             "Resolved",
			Message:            fmt.Sprintf("Memory bank %q resolved from %s", bank, source),
			ObservedGeneration: gen,
		}
	}
	if numProjects > 1 {
		return metav1.Condition{
			Type:               ConditionTypeMemoryBankResolved,
			Status:             metav1.ConditionFalse,
			Reason:             ReasonSeveralProjects,
			Message:            "Agent has several projects and no worker.hindsight.bank; no default memory bank is guessed (jobs and sessions use their own project)",
			ObservedGeneration: gen,
		}
	}
	return metav1.Condition{
		Type:               ConditionTypeMemoryBankResolved,
		Status:             metav1.ConditionFalse,
		Reason:             "NotConfigured",
		Message:            "No default memory bank is configured for this Agent",
		ObservedGeneration: gen,
	}
}

// ResolveSessionHindsightBank resolves the effective Hindsight bank and its source for an AgentSession.
// Precedence: session.spec.hindsight.bank > the session's own project
// (Project.spec.hindsight.bank or normalized project name) > worker.hindsight.bank.
func ResolveSessionHindsightBank(ctx context.Context, c client.Reader, agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession) (string, string) {
	if s != nil && s.Spec.Hindsight != nil && s.Spec.Hindsight.Bank != "" {
		return s.Spec.Hindsight.Bank, HindsightSourceExplicit
	}
	ns := ""
	if s != nil {
		ns = s.Namespace
	}
	// The session's own project, not the agent's first project.
	if s != nil && s.Spec.Project != "" {
		if bank := projectHindsightBank(ctx, c, ns, s.Spec.Project); bank != "" {
			return bank, HindsightSourceProject
		}
	}
	if bank := agentWorkerHindsightBank(agent); bank != "" {
		return bank, HindsightSourceWorker
	}
	return "", ""
}

// ResolveJobHindsightBank resolves the effective Hindsight bank and its source for a Job.
// Precedence: job.spec.hindsight.bank > job project (Project.spec.hindsight.bank or normalized name) >
// worker.hindsight.bank. Never falls back to the Agent's first Project.
func ResolveJobHindsightBank(ctx context.Context, c client.Reader, agent *kubeadpv1alpha1.Agent, job *kubeadpv1alpha1.Job, projectName string) (string, string) {
	if job != nil && job.Spec.Hindsight != nil && job.Spec.Hindsight.Bank != "" {
		return job.Spec.Hindsight.Bank, HindsightSourceExplicit
	}
	ns := ""
	if job != nil {
		ns = job.Namespace
	} else if agent != nil {
		ns = agent.Namespace
	}
	if projectName != "" {
		if bank := projectHindsightBank(ctx, c, ns, projectName); bank != "" {
			return bank, HindsightSourceProject
		}
	}
	if bank := agentWorkerHindsightBank(agent); bank != "" {
		return bank, HindsightSourceWorker
	}
	return "", ""
}

// ResolveProjectHindsight returns the ProjectHindsight config for the named Project, if present.
func ResolveProjectHindsight(ctx context.Context, c client.Reader, namespace, projectName string) *kubeadpv1alpha1.ProjectHindsight {
	if c == nil || projectName == "" {
		return nil
	}
	var proj kubeadpv1alpha1.Project
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: projectName}, &proj); err != nil {
		return nil
	}
	if proj.Spec.Hindsight == nil {
		return nil
	}
	return proj.Spec.Hindsight.DeepCopy()
}

// ApplyProjectHindsightDefaults merges project-level Hindsight defaults into a worker's
// Hindsight config. Fields explicitly set on base (the Agent's worker config) take precedence.
func ApplyProjectHindsightDefaults(base *kubeadpv1alpha1.WorkerHindsightConfig, proj *kubeadpv1alpha1.ProjectHindsight) *kubeadpv1alpha1.WorkerHindsightConfig {
	if proj == nil {
		return base
	}
	var out kubeadpv1alpha1.WorkerHindsightConfig
	if base != nil {
		out = *base.DeepCopy()
	}
	if out.Enabled == nil && proj.Enabled != nil {
		v := *proj.Enabled
		out.Enabled = &v
	}
	if out.Bank == "" && proj.Bank != "" {
		out.Bank = proj.Bank
	}
	if out.Tag == "" && proj.Tag != "" {
		out.Tag = proj.Tag
	}
	if out.AutoRecall == nil && proj.AutoRecall != nil {
		v := *proj.AutoRecall
		out.AutoRecall = &v
	}
	if out.AutoRetain == nil && proj.AutoRetain != nil {
		v := *proj.AutoRetain
		out.AutoRetain = &v
	}
	if out.TurnSync == nil && proj.TurnSync != nil {
		v := *proj.TurnSync
		out.TurnSync = &v
	}
	return &out
}
