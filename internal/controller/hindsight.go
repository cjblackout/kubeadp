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

// SessionHindsightResolved holds the effective Hindsight settings resolved for an AgentSession.
type SessionHindsightResolved struct {
	Bank     string
	Source   string
	TurnSync bool
}

// resolveSessionHindsightTurnSync computes whether per-turn Hindsight sync is
// enabled for a session using strict precedence:
// AgentSession.spec.hindsight > Project.spec.hindsight > merged worker config > default off.
// An explicit enabled=false at any winning level disables turn sync.
func resolveSessionHindsightTurnSync(
	sessionHindsight *kubeadpv1alpha1.ProjectHindsight,
	projectHindsight *kubeadpv1alpha1.ProjectHindsight,
	workerHindsight *kubeadpv1alpha1.WorkerHindsightConfig,
) bool {
	var enabled *bool
	var turnSync *bool
	if workerHindsight != nil {
		if workerHindsight.Enabled != nil {
			enabled = workerHindsight.Enabled
		}
		if workerHindsight.TurnSync != nil {
			turnSync = workerHindsight.TurnSync
		}
	}
	if projectHindsight != nil {
		if projectHindsight.Enabled != nil {
			enabled = projectHindsight.Enabled
		}
		if projectHindsight.TurnSync != nil {
			turnSync = projectHindsight.TurnSync
		}
	}
	if sessionHindsight != nil {
		if sessionHindsight.Enabled != nil {
			enabled = sessionHindsight.Enabled
		}
		if sessionHindsight.TurnSync != nil {
			turnSync = sessionHindsight.TurnSync
		}
	}
	if enabled != nil && !*enabled {
		return false
	}
	if turnSync != nil {
		return *turnSync
	}
	return false
}

// ResolveSessionHindsight resolves the effective Hindsight bank, its source,
// and effective turnSync flag for an AgentSession, reading the session's Project
// at most once.
func ResolveSessionHindsight(ctx context.Context, c client.Reader, agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession) SessionHindsightResolved {
	var projHindsight *kubeadpv1alpha1.ProjectHindsight
	projRead := false
	readProject := func() *kubeadpv1alpha1.ProjectHindsight {
		if projRead || c == nil || s == nil || s.Spec.Project == "" {
			return projHindsight
		}
		projRead = true
		var proj kubeadpv1alpha1.Project
		if err := c.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.Spec.Project}, &proj); err == nil {
			projHindsight = proj.Spec.Hindsight
		}
		return projHindsight
	}

	var bank, source string
	if s != nil && s.Spec.Hindsight != nil && s.Spec.Hindsight.Bank != "" {
		bank, source = s.Spec.Hindsight.Bank, HindsightSourceExplicit
	} else if s != nil && s.Spec.Project != "" {
		ph := readProject()
		if ph != nil && ph.Bank != "" {
			bank, source = ph.Bank, HindsightSourceProject
		} else if b := kubeadp.NormalizeBankName(s.Spec.Project); b != "" {
			bank, source = b, HindsightSourceProject
		}
	}
	if bank == "" {
		if b := agentWorkerHindsightBank(agent); b != "" {
			bank, source = b, HindsightSourceWorker
		}
	}

	ph := readProject()

	var agentWorker, tmplWorker, clusterWorker *kubeadpv1alpha1.WorkerConfig
	if agent != nil {
		agentWorker = agent.Spec.Worker
		if c != nil && agent.Spec.TemplateRef != nil && agent.Spec.TemplateRef.Name != "" {
			var tmpl kubeadpv1alpha1.AgentTemplate
			if err := c.Get(ctx, types.NamespacedName{Namespace: agent.Namespace, Name: agent.Spec.TemplateRef.Name}, &tmpl); err == nil {
				tmplWorker = tmpl.Spec.Worker
			}
		}
	}
	if c != nil {
		var clusterCfg kubeadpv1alpha1.KubeadpConfig
		if err := c.Get(ctx, client.ObjectKey{Name: KubeadpConfigName}, &clusterCfg); err == nil {
			clusterWorker = clusterCfg.Spec.WorkerDefaults
		}
	}
	mergedWorker := MergeWorkerConfigs(agentWorker, tmplWorker, clusterWorker)

	var sessHindsight *kubeadpv1alpha1.ProjectHindsight
	if s != nil {
		sessHindsight = s.Spec.Hindsight
	}
	turnSync := resolveSessionHindsightTurnSync(sessHindsight, ph, mergedWorker.Hindsight)

	return SessionHindsightResolved{
		Bank:     bank,
		Source:   source,
		TurnSync: turnSync,
	}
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
