// Copyright Contributors to the kubeadp project

package controller

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// effectiveProjectBank returns the Hindsight memory bank of a Project:
// Project.spec.hindsight.bank when set, otherwise the normalized Project name.
func effectiveProjectBank(proj *kubeadpv1alpha1.Project) string {
	if proj == nil {
		return ""
	}
	if proj.Spec.Hindsight != nil && proj.Spec.Hindsight.Bank != "" {
		return proj.Spec.Hindsight.Bank
	}
	return kubeadp.NormalizeBankName(proj.Name)
}

// projectBankMap maps the name of each Project, and of each of its repositories,
// to the memory bank of the Project. A Project name wins over a repository of
// the same name. A repository that belongs to Projects with different banks is
// left out: its name does not tell which bank is meant.
func projectBankMap(refs []kubeadpv1alpha1.ProjectReference, loaded map[string]*kubeadpv1alpha1.Project) map[string]string {
	banks := make(map[string]string)
	ambiguous := make(map[string]bool)
	for _, ref := range refs {
		p := loaded[ref.Name]
		bank := effectiveProjectBank(p)
		for _, repo := range p.Spec.Repos {
			if known, ok := banks[repo.Name]; ok && known != bank {
				ambiguous[repo.Name] = true
			}
			banks[repo.Name] = bank
		}
	}
	for name := range ambiguous {
		delete(banks, name)
	}
	for _, ref := range refs {
		p := loaded[ref.Name]
		bank := effectiveProjectBank(p)
		banks[ref.Name] = bank
		// The key says which Project is meant.
		banks[RepositoryKey(p.Name, p.Name)] = bank
		for _, repo := range p.Spec.Repos {
			banks[RepositoryKey(p.Name, repo.Name)] = bank
		}
	}
	return banks
}

// resolveProjectHindsight reads the named Project and returns its effective
// Hindsight memory bank and its memory settings. A read error (including
// NotFound) is returned verbatim and never falls back to the Project name.
func resolveProjectHindsight(ctx context.Context, c client.Reader, namespace, projectName string) (string, kubeadpv1alpha1.ProjectHindsight, error) {
	var none kubeadpv1alpha1.ProjectHindsight
	if projectName == "" {
		return "", none, fmt.Errorf("project name is required to resolve memory bank")
	}
	if c == nil {
		return "", none, fmt.Errorf("cannot read project %q: client is nil", projectName)
	}
	var proj kubeadpv1alpha1.Project
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: projectName}, &proj); err != nil {
		return "", none, err
	}
	if proj.Spec.Hindsight != nil {
		none = *proj.Spec.Hindsight
	}
	return effectiveProjectBank(&proj), none, nil
}

// jobHindsightEnabled is the memory switch of a job: its own, else the one of
// its Project; nil leaves the choice to the worker.
func jobHindsightEnabled(job *kubeadpv1alpha1.Job, project kubeadpv1alpha1.ProjectHindsight) *bool {
	if job.Spec.Hindsight != nil && job.Spec.Hindsight.Enabled != nil {
		return job.Spec.Hindsight.Enabled
	}
	return project.Enabled
}

// SessionHindsightResolved holds the memory settings of an AgentSession after
// all levels (session, Project, Agent, template, cluster) were combined.
type SessionHindsightResolved struct {
	Bank string
	// TurnSync saves after a turn, SaveAtEnd saves the rest when the session ends.
	TurnSync  bool
	SaveAtEnd bool
	// Tag is set on every saved document.
	Tag string
	// Address is empty when no level sets one; the agent then uses its built-in one.
	Address string
}

// Saves reports whether the session saves anything.
func (h SessionHindsightResolved) Saves() bool { return h.TurnSync || h.SaveAtEnd }

// env returns the settings as variables of the session. The save at the end
// follows TurnSync in the agent, so only a different value is rendered.
func (h SessionHindsightResolved) env() map[string]string {
	env := map[string]string{}
	if h.Bank != "" {
		env["AGENT_RUN_HINDSIGHT_BANK"] = h.Bank
	}
	if h.TurnSync {
		env["AGENT_RUN_HINDSIGHT_TURN_SYNC"] = "true"
	}
	if h.SaveAtEnd != h.TurnSync {
		env["AGENT_RUN_HINDSIGHT_AUTO_RETAIN"] = strconv.FormatBool(h.SaveAtEnd)
	}
	if h.Tag != "" && h.Saves() {
		env["AGENT_RUN_HINDSIGHT_TAG"] = h.Tag
	}
	return env
}

// resolveSessionSaveAtEnd resolves autoRetain for a session: session > Project >
// worker configuration, and turnSync when no level sets it.
func resolveSessionSaveAtEnd(session *kubeadpv1alpha1.SessionHindsight, project *kubeadpv1alpha1.ProjectHindsight, worker *kubeadpv1alpha1.WorkerHindsightConfig, turnSync bool) bool {
	var enabled, autoRetain *bool
	if worker != nil {
		enabled, autoRetain = worker.Enabled, worker.AutoRetain
	}
	if project != nil {
		enabled, autoRetain = cmp.Or(project.Enabled, enabled), cmp.Or(project.AutoRetain, autoRetain)
	}
	if session != nil {
		enabled, autoRetain = cmp.Or(session.Enabled, enabled), cmp.Or(session.AutoRetain, autoRetain)
	}
	switch {
	case enabled != nil && !*enabled:
		return false
	case autoRetain != nil:
		return *autoRetain
	}
	return turnSync
}

// resolveSessionHindsightTurnSync computes whether per-turn Hindsight sync is
// enabled for a session using strict precedence:
// AgentSession.spec.hindsight > Project.spec.hindsight > merged worker config > default.
// An explicit enabled=false at any winning level disables turn sync. When turn
// sync is not set explicitly it defaults ON as soon as memory (enabled) is
// switched on; an explicit turnSync=false or enabled=false turns it off.
func resolveSessionHindsightTurnSync(
	sessionHindsight *kubeadpv1alpha1.SessionHindsight,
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
	// Default ON: once memory is switched on, the session saves at the end of
	// every turn by itself; only an explicit turnSync=false or enabled=false
	// turns that off.
	return enabled != nil && *enabled
}

// ResolveSessionHindsight resolves the effective Hindsight bank, turnSync flag
// and address for an AgentSession by reading the session's Project. If the
// Project cannot be read (including NotFound), the error is returned and never
// falls back to the Project name.
func ResolveSessionHindsight(ctx context.Context, c client.Reader, agent *kubeadpv1alpha1.Agent, s *kubeadpv1alpha1.AgentSession) (SessionHindsightResolved, error) {
	var projHindsight *kubeadpv1alpha1.ProjectHindsight
	var bank string
	if s != nil && s.Spec.Project != "" {
		if c == nil {
			return SessionHindsightResolved{}, fmt.Errorf("cannot read project %q: client is nil", s.Spec.Project)
		}
		var proj kubeadpv1alpha1.Project
		if err := c.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.Spec.Project}, &proj); err != nil {
			return SessionHindsightResolved{}, err
		}
		bank = effectiveProjectBank(&proj)
		projHindsight = proj.Spec.Hindsight
	}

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
	var clusterCfg kubeadpv1alpha1.KubeadpConfig
	if c != nil {
		if err := c.Get(ctx, client.ObjectKey{Name: KubeadpConfigName}, &clusterCfg); err == nil {
			clusterWorker = clusterCfg.Spec.WorkerDefaults
		}
	}
	mergedWorker := MergeWorkerConfigs(agentWorker, tmplWorker, clusterWorker)

	var sessHindsight *kubeadpv1alpha1.SessionHindsight
	if s != nil {
		sessHindsight = s.Spec.Hindsight
	}
	turnSync := resolveSessionHindsightTurnSync(sessHindsight, projHindsight, mergedWorker.Hindsight)

	saveAtEnd := resolveSessionSaveAtEnd(sessHindsight, projHindsight, mergedWorker.Hindsight, turnSync)

	// Address and tag have the same precedence as for a job.
	var address, tag string
	if h := mergedWorker.Hindsight; h != nil {
		address, tag = strings.TrimSpace(h.URL), h.Tag
	}
	if projHindsight != nil {
		tag = cmp.Or(projHindsight.Tag, tag)
	}
	if sessHindsight != nil {
		tag = cmp.Or(sessHindsight.Tag, tag)
	}

	// A session with its memory switched off has no bank.
	switch {
	case sessHindsight != nil && sessHindsight.Enabled != nil:
		if !*sessHindsight.Enabled {
			bank = ""
		}
	case projHindsight != nil && projHindsight.Enabled != nil && !*projHindsight.Enabled:
		bank = ""
	}

	return SessionHindsightResolved{
		Bank:      bank,
		TurnSync:  turnSync,
		SaveAtEnd: saveAtEnd,
		Tag:       tag,
		Address:   address,
	}, nil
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
