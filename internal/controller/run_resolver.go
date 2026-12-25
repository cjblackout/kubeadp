// Copyright Contributors to the kubeadp project

package controller

import (
	corev1 "k8s.io/api/core/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// RunSettingsInput collects the raw settings from every layer for one run.
// Precedence order everywhere: run (job/session) > project > agent > config.
type RunSettingsInput struct {
	RunOrigin kubeadpv1alpha1.RunSettingOrigin // job or session

	// Grants (no longer on Agent).
	ProjectGrants *kubeadpv1alpha1.SessionGrants
	RunGrants     *kubeadpv1alpha1.SessionGrants

	// Credentials (engine keys stay on Agent.spec.credentials).
	ProjectCredentials []kubeadpv1alpha1.Credential
	RunCredentials     []kubeadpv1alpha1.Credential

	// Contexts, skills, MCP servers.
	AgentContexts     []kubeadpv1alpha1.ContextItem
	ProjectContexts   []kubeadpv1alpha1.ContextItem
	RunContexts       []kubeadpv1alpha1.ContextItem
	AgentSkills       []kubeadpv1alpha1.SkillSource
	ProjectSkills     []kubeadpv1alpha1.SkillSource
	RunSkills         []kubeadpv1alpha1.SkillSource
	AgentMCPServers   []kubeadpv1alpha1.MCPServerSpec
	ProjectMCPServers []kubeadpv1alpha1.MCPServerSpec
	RunMCPServers     []kubeadpv1alpha1.MCPServerSpec

	// Instructions joined in order: agent, project, run.
	AgentInstructions   *corev1.ConfigMapKeySelector
	ProjectInstructions *corev1.ConfigMapKeySelector
	RunInstructions     *corev1.ConfigMapKeySelector
}

// ResolvedRunSettings holds both the merged effective values and the
// status metadata (with origins) stored in status.effective.
type ResolvedRunSettings struct {
	Grants       *kubeadpv1alpha1.SessionGrants
	Credentials  []kubeadpv1alpha1.Credential
	Contexts     []kubeadpv1alpha1.ContextItem
	Skills       []kubeadpv1alpha1.SkillSource
	MCPServers   []kubeadpv1alpha1.MCPServerSpec
	Instructions []*corev1.ConfigMapKeySelector

	Status *kubeadpv1alpha1.RunEffectiveSettings
}

func mergeNamedWithOrigin[T any](
	nameFn func(T) string,
	layers ...struct {
		origin kubeadpv1alpha1.RunSettingOrigin
		items  []T
	},
) ([]T, []kubeadpv1alpha1.RunSettingEntry) {
	byName := make(map[string]int)
	var items []T
	var entries []kubeadpv1alpha1.RunSettingEntry
	for _, layer := range layers {
		for _, item := range layer.items {
			name := nameFn(item)
			if name == "" {
				// Unnamed entries are never merged and never replace each other.
				items = append(items, item)
				entries = append(entries, kubeadpv1alpha1.RunSettingEntry{Name: "", Origin: layer.origin})
				continue
			}
			if idx, ok := byName[name]; ok {
				items[idx] = item
				entries[idx] = kubeadpv1alpha1.RunSettingEntry{Name: name, Origin: layer.origin}
				continue
			}
			byName[name] = len(items)
			items = append(items, item)
			entries = append(entries, kubeadpv1alpha1.RunSettingEntry{Name: name, Origin: layer.origin})
		}
	}
	return items, entries
}

func contextItemKey(c kubeadpv1alpha1.ContextItem) string {
	if c.Name != "" {
		return c.Name
	}
	if c.MountPath != "" {
		return c.MountPath
	}
	return ""
}

func skillSourceKey(s kubeadpv1alpha1.SkillSource) string {
	return s.Name
}

// resolveRunSettings is the single resolver for Job and AgentSession settings.
// Precedence: run (job/session) > project > agent > config.
// Instructions are joined in order: agent, project, run.
func resolveRunSettings(in RunSettingsInput) ResolvedRunSettings {
	out := ResolvedRunSettings{
		Status: &kubeadpv1alpha1.RunEffectiveSettings{},
	}

	// Grants: run > project.
	if in.RunGrants != nil {
		out.Grants = in.RunGrants.DeepCopy()
		out.Status.GrantsOrigin = in.RunOrigin
		out.Status.Grants = in.RunGrants.DeepCopy()
	} else if in.ProjectGrants != nil {
		out.Grants = in.ProjectGrants.DeepCopy()
		out.Status.GrantsOrigin = kubeadpv1alpha1.RunSettingOriginProject
		out.Status.Grants = in.ProjectGrants.DeepCopy()
	}

	type credLayer = struct {
		origin kubeadpv1alpha1.RunSettingOrigin
		items  []kubeadpv1alpha1.Credential
	}
	out.Credentials, out.Status.Credentials = mergeNamedWithOrigin(
		func(c kubeadpv1alpha1.Credential) string { return c.Name },
		credLayer{kubeadpv1alpha1.RunSettingOriginProject, in.ProjectCredentials},
		credLayer{in.RunOrigin, in.RunCredentials},
	)

	type ctxLayer = struct {
		origin kubeadpv1alpha1.RunSettingOrigin
		items  []kubeadpv1alpha1.ContextItem
	}
	out.Contexts, out.Status.Contexts = mergeNamedWithOrigin(
		contextItemKey,
		ctxLayer{kubeadpv1alpha1.RunSettingOriginAgent, in.AgentContexts},
		ctxLayer{kubeadpv1alpha1.RunSettingOriginProject, in.ProjectContexts},
		ctxLayer{in.RunOrigin, in.RunContexts},
	)

	type skillLayer = struct {
		origin kubeadpv1alpha1.RunSettingOrigin
		items  []kubeadpv1alpha1.SkillSource
	}
	out.Skills, out.Status.Skills = mergeNamedWithOrigin(
		skillSourceKey,
		skillLayer{kubeadpv1alpha1.RunSettingOriginAgent, in.AgentSkills},
		skillLayer{kubeadpv1alpha1.RunSettingOriginProject, in.ProjectSkills},
		skillLayer{in.RunOrigin, in.RunSkills},
	)

	type mcpLayer = struct {
		origin kubeadpv1alpha1.RunSettingOrigin
		items  []kubeadpv1alpha1.MCPServerSpec
	}
	out.MCPServers, out.Status.MCPServers = mergeNamedWithOrigin(
		func(m kubeadpv1alpha1.MCPServerSpec) string { return m.Name },
		mcpLayer{kubeadpv1alpha1.RunSettingOriginAgent, in.AgentMCPServers},
		mcpLayer{kubeadpv1alpha1.RunSettingOriginProject, in.ProjectMCPServers},
		mcpLayer{in.RunOrigin, in.RunMCPServers},
	)

	// Instructions joined in order: agent, project, run.
	if in.AgentInstructions != nil {
		out.Instructions = append(out.Instructions, in.AgentInstructions.DeepCopy())
		out.Status.InstructionsOrigins = append(out.Status.InstructionsOrigins, kubeadpv1alpha1.RunSettingOriginAgent)
	}
	if in.ProjectInstructions != nil {
		out.Instructions = append(out.Instructions, in.ProjectInstructions.DeepCopy())
		out.Status.InstructionsOrigins = append(out.Status.InstructionsOrigins, kubeadpv1alpha1.RunSettingOriginProject)
	}
	if in.RunInstructions != nil {
		out.Instructions = append(out.Instructions, in.RunInstructions.DeepCopy())
		out.Status.InstructionsOrigins = append(out.Status.InstructionsOrigins, in.RunOrigin)
	}

	return out
}
