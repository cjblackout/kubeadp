// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

// ResolveAgentConfigFromTemplate fetches the referenced AgentTemplate (if any)
// and returns the merged agentConfig. This is the shared entry point used by
// both AgentReconciler and JobReconciler.
func ResolveAgentConfigFromTemplate(ctx context.Context, reader client.Reader, agent *kubeadpv1alpha1.Agent) (agentConfig, error) {
	var cfg agentConfig
	if agent.Spec.TemplateRef == nil {
		cfg = ResolveAgentConfig(agent)
	} else {
		tmpl := &kubeadpv1alpha1.AgentTemplate{}
		tmplKey := types.NamespacedName{
			Name:      agent.Spec.TemplateRef.Name,
			Namespace: agent.Namespace,
		}
		if err := reader.Get(ctx, tmplKey, tmpl); err != nil {
			return agentConfig{}, fmt.Errorf("agent template %q not found in namespace %q: %w",
				agent.Spec.TemplateRef.Name, agent.Namespace, err)
		}

		cfg = MergeAgentWithTemplate(agent, tmpl)
		cfg.template = tmpl
	}

	defaults, err := agentDefaults(ctx, reader)
	if err != nil {
		return agentConfig{}, err
	}
	cfg.applyAgentDefaults(defaults)

	// Every Agent runs as its own operator-managed ServiceAccount; extra
	// rights are granted by binding a Role to that account.
	cfg.serviceAccountName = a2a.AgentSAName(agent.Name)

	// Resolve configRef into inline config if set (configRef → config).
	// This happens after merge so that template-provided configRef is also resolved.
	if err := resolveAgentConfigRef(ctx, reader, agent.Namespace, &cfg); err != nil {
		return agentConfig{}, err
	}

	return cfg, nil
}

// MergeAgentWithTemplate merges an Agent's spec with its referenced AgentTemplate.
// Agent-level fields take precedence over template values:
//   - Scalar/pointer fields: Agent wins if non-zero/non-nil
//   - Lists with named entries (contexts, skills, plugins, mcpServers, credentials,
//     extraPorts, imagePullSecrets): combined, the Agent's entry wins; spec.templateRef.omit leaves
//     entries of the template out (see inheritNamed)
//   - config and configRef: the Agent's own engine configuration replaces the template's
//   - podSpec: deep-merged field by field (see mergePodSpec). List/map fields are
//     combined (template values first, Agent values appended and winning on name/key
//     conflict); scalar pointer fields use Agent if non-nil, else template. This lets
//     a template define common volumes/env/labels while an Agent extends them with
//     instance-specific values. See issue #282.
//
// The returned agentConfig has image defaults applied (same as ResolveAgentConfig).
func MergeAgentWithTemplate(agent *kubeadpv1alpha1.Agent, tmpl *kubeadpv1alpha1.AgentTemplate) agentConfig {
	// podSpec is deep-merged so a template can contribute common volumes/env/labels
	// and the Agent can extend (not replace) them. When only one side defines a
	// podSpec, it is used as-is. See issue #282.
	mergedPodSpec := mergePodSpec(agent.Spec.PodSpec, tmpl.Spec.PodSpec)

	var omit []string
	if agent.Spec.TemplateRef != nil {
		omit = agent.Spec.TemplateRef.Omit
	}
	config, configRef := agent.Spec.Config, agent.Spec.ConfigRef
	if configIsEmpty(config) && configRef == nil {
		config, configRef = tmpl.Spec.Config, tmpl.Spec.ConfigRef
	}

	merged := agentConfig{
		kubeadpImage: defaultString(agent.Spec.KubeadpImage, defaultString(tmpl.Spec.KubeadpImage, DefaultKubeadpImage())),

		// workspaceDir: Agent wins if non-empty; otherwise inherited from template
		workspaceDir:       defaultString(agent.Spec.WorkspaceDir, tmpl.Spec.WorkspaceDir),
		serviceAccountName: a2a.AgentSAName(agent.Name),
		kubeadpSecretName:  KubeadpSecretNameFor(agent),

		maxConcurrentJobs: firstNonNilPtr(agent.Spec.MaxConcurrentJobs, tmpl.Spec.MaxConcurrentJobs),
		quota:             mergeQuota(agent.Spec.Quota, tmpl.Spec.Quota),

		command:          firstNonEmptyStringSlice(agent.Spec.Command, tmpl.Spec.Command),
		contexts:         inheritNamed(agent.Spec.Contexts, tmpl.Spec.Contexts, omit, contextKeys),
		skills:           inheritNamed(agent.Spec.Skills, tmpl.Spec.Skills, omit, skillKeys),
		plugins:          inheritNamed(agent.Spec.Plugins, tmpl.Spec.Plugins, omit, pluginKeys),
		mcpServers:       inheritNamed(agent.Spec.MCPServers, tmpl.Spec.MCPServers, omit, mcpServerKeys),
		config:           config,
		configRef:        configRef,
		credentials:      inheritNamed(agent.Spec.Credentials, tmpl.Spec.Credentials, omit, credentialKeys),
		podSpec:          mergedPodSpec,
		caBundle:         firstNonNilPtr(agent.Spec.CABundle, tmpl.Spec.CABundle),
		proxy:            firstNonNilPtr(agent.Spec.Proxy, tmpl.Spec.Proxy),
		imagePullSecrets: inheritNamed(agent.Spec.ImagePullSecrets, tmpl.Spec.ImagePullSecrets, omit, pullSecretKeys),
		extraPorts:       inheritNamed(agent.Spec.ExtraPorts, tmpl.Spec.ExtraPorts, omit, portKeys),
		port:             agent.Spec.Port,
		persistence:      mergePersistence(agent.Spec.Persistence, tmpl.Spec.Persistence),
		suspend:          agent.Spec.Suspend,
		serverReady:      agent.Status.Ready,
		engine:           firstNonNilPtr(agent.Spec.Engine, tmpl.Spec.Engine),
		engineTerms:      firstNonNilPtr(agent.Spec.EngineTerms, tmpl.Spec.EngineTerms),
		updatePolicy:     firstNonNilPtr(agent.Spec.UpdatePolicy, tmpl.Spec.UpdatePolicy),
		worker: func() *kubeadpv1alpha1.WorkerConfig {
			m := MergeWorkerConfigs(agent.Spec.Worker, tmpl.Spec.Worker, nil)
			return &m
		}(),
	}

	// Populate extraEnv and systemContainers from the merged podSpec.
	if mergedPodSpec != nil {
		merged.extraEnv = mergedPodSpec.ExtraEnv
		merged.systemContainers = mergedPodSpec.SystemContainers
	}

	return merged
}

// Merge helpers: return agent value if non-nil/non-empty, else template value.

// mergePersistence merges the Agent's persistence configuration with its
// AgentTemplate's defaults field by field. The Agent wins for each individual
// field it sets; every other field falls back to the template. A nil template
// persistence (or no template) contributes nothing. The result is never nil when
// at least one side is set, so downstream code can rely on a concrete struct rather
// than having to re-fetch and re-resolve the template.
func mergePersistence(agent, tmpl *kubeadpv1alpha1.PersistenceConfig) *kubeadpv1alpha1.PersistenceConfig {
	if agent == nil && tmpl == nil {
		return nil
	}
	out := &kubeadpv1alpha1.PersistenceConfig{}
	if tmpl != nil {
		out.DeletionPolicy = tmpl.DeletionPolicy
		if tmpl.Sessions != nil {
			out.Sessions = &kubeadpv1alpha1.VolumePersistence{}
			out.Sessions.DeletionPolicy = tmpl.Sessions.DeletionPolicy
			out.Sessions.StorageClassName = tmpl.Sessions.StorageClassName
			out.Sessions.Size = tmpl.Sessions.Size
		}
		if tmpl.Workspace != nil {
			out.Workspace = &kubeadpv1alpha1.VolumePersistence{}
			out.Workspace.DeletionPolicy = tmpl.Workspace.DeletionPolicy
			out.Workspace.StorageClassName = tmpl.Workspace.StorageClassName
			out.Workspace.Size = tmpl.Workspace.Size
		}
	}
	if agent != nil {
		if agent.DeletionPolicy != "" {
			out.DeletionPolicy = agent.DeletionPolicy
		}
		if agent.Sessions != nil {
			if out.Sessions == nil {
				out.Sessions = &kubeadpv1alpha1.VolumePersistence{}
			}
			if agent.Sessions.DeletionPolicy != "" {
				out.Sessions.DeletionPolicy = agent.Sessions.DeletionPolicy
			}
			if agent.Sessions.StorageClassName != nil {
				out.Sessions.StorageClassName = agent.Sessions.StorageClassName
			}
			if agent.Sessions.Size != "" {
				out.Sessions.Size = agent.Sessions.Size
			}
		}
		if agent.Workspace != nil {
			if out.Workspace == nil {
				out.Workspace = &kubeadpv1alpha1.VolumePersistence{}
			}
			if agent.Workspace.DeletionPolicy != "" {
				out.Workspace.DeletionPolicy = agent.Workspace.DeletionPolicy
			}
			if agent.Workspace.StorageClassName != nil {
				out.Workspace.StorageClassName = agent.Workspace.StorageClassName
			}
			if agent.Workspace.Size != "" {
				out.Workspace.Size = agent.Workspace.Size
			}
		}
	}
	// Resolve each volume's effective deletionPolicy with agent always winning over
	// template: agent.<vol> > agent.deletionPolicy > tmpl.<vol> > tmpl.deletionPolicy.
	if p := firstDeletionPolicy(
		persistenceVol(agent, "session").DeletionPolicy,
		topDeletionPolicy(agent),
		persistenceVol(tmpl, "session").DeletionPolicy,
		topDeletionPolicy(tmpl),
	); p != "" {
		if out.Sessions == nil {
			out.Sessions = &kubeadpv1alpha1.VolumePersistence{}
		}
		out.Sessions.DeletionPolicy = p
	}
	if p := firstDeletionPolicy(
		persistenceVol(agent, "workspace").DeletionPolicy,
		topDeletionPolicy(agent),
		persistenceVol(tmpl, "workspace").DeletionPolicy,
		topDeletionPolicy(tmpl),
	); p != "" {
		if out.Workspace == nil {
			out.Workspace = &kubeadpv1alpha1.VolumePersistence{}
		}
		out.Workspace.DeletionPolicy = p
	}
	return out
}

func topDeletionPolicy(p *kubeadpv1alpha1.PersistenceConfig) kubeadpv1alpha1.DeletionPolicy {
	if p == nil {
		return ""
	}
	return p.DeletionPolicy
}

func firstDeletionPolicy(vals ...kubeadpv1alpha1.DeletionPolicy) kubeadpv1alpha1.DeletionPolicy {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstNonEmptyStringSlice(a, b []string) []string {
	if len(a) > 0 {
		return a
	}
	return b
}

// inheritNamed combines a list of the Agent (own) with the one it inherits (base), which comes
// first. An inherited entry is left out when omit names it or when it shares a key with an own
// entry: the name, and what may exist only once in a pod (a variable, a path, a port). keys
// returns the name first.
func inheritNamed[T any](own, base []T, omit []string, keys func(T) []string) []T {
	if len(base) == 0 {
		return own
	}
	taken := map[string]bool{}
	for _, item := range own {
		for _, k := range keys(item) {
			taken[k] = true
		}
	}
	out := make([]T, 0, len(own)+len(base))
	for _, item := range base {
		k := keys(item)
		if !omitted(omit, k[0]) && !slices.ContainsFunc(k, func(k string) bool { return k != "" && taken[k] }) {
			out = append(out, item)
		}
	}
	return append(out, own...)
}

// TemplateContexts returns the contexts an Agent takes from its template: those
// it does not define itself and does not omit.
func TemplateContexts(agent *kubeadpv1alpha1.Agent, tmpl *kubeadpv1alpha1.AgentTemplate) []kubeadpv1alpha1.ContextItem {
	var omit []string
	if agent.Spec.TemplateRef != nil {
		omit = agent.Spec.TemplateRef.Omit
	}
	own := agent.Spec.Contexts
	merged := inheritNamed(own, tmpl.Spec.Contexts, omit, contextKeys)
	return merged[:len(merged)-len(own)]
}

func contextKeys(c kubeadpv1alpha1.ContextItem) []string {
	return []string{c.Name, prefixed("path:", c.MountPath)}
}

func skillKeys(s kubeadpv1alpha1.SkillSource) []string { return []string{s.Name} }

func pluginKeys(p kubeadpv1alpha1.PluginSpec) []string { return []string{pluginPackage(p.Name)} }

func mcpServerKeys(m kubeadpv1alpha1.MCPServerSpec) []string { return []string{m.Name} }

func pullSecretKeys(s corev1.LocalObjectReference) []string { return []string{s.Name} }

func portKeys(p kubeadpv1alpha1.ExtraPort) []string {
	return []string{p.Name, fmt.Sprintf("port:%d", p.Port)}
}

func credentialKeys(c kubeadpv1alpha1.Credential) []string {
	keys := []string{c.Name}
	if c.Env != nil {
		keys = append(keys, prefixed("env:", *c.Env))
	}
	if c.MountPath != nil {
		keys = append(keys, prefixed("path:", *c.MountPath))
	}
	return keys
}

func prefixed(kind, value string) string {
	if value == "" {
		return ""
	}
	return kind + value
}

func firstNonNilPtr[T any](a, b *T) *T {
	if a != nil {
		return a
	}
	return b
}

// mergeQuota deep-merges an Agent's quota config with its template's. The Agent
// wins on any explicitly-set field; the template fills the gaps. This lets a
// template define provider budgets (or window thresholds) that an Agent inherits
// unless it overrides them, instead of the Agent's quota wholesale-replacing the
// template's. When only one side is non-nil it is returned as-is.
func mergeQuota(a, b *kubeadpv1alpha1.QuotaConfig) *kubeadpv1alpha1.QuotaConfig {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &kubeadpv1alpha1.QuotaConfig{
		MaxJobStarts:  firstNonNilPtr(a.MaxJobStarts, b.MaxJobStarts),
		WindowSeconds: firstNonNilPtr(a.WindowSeconds, b.WindowSeconds),
		Provider:      mergeQuotaProvider(a.Provider, b.Provider),
	}
}

// mergeQuotaProvider deep-merges a QuotaProvider. The agent (a) wins on
// explicitly-set fields; the template (b) fills the gaps. Durations are treated
// as unset when zero (the API server applies CRD defaults after admission, but a
// zero duration in a merged in-memory struct means "not provided").
func mergeQuotaProvider(a, b *kubeadpv1alpha1.QuotaProvider) *kubeadpv1alpha1.QuotaProvider {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := *a
	if a.Enforcement == "" {
		out.Enforcement = b.Enforcement
	}
	if a.AccountKey == "" {
		out.AccountKey = b.AccountKey
	}
	if a.StaleAfter.Duration == 0 {
		out.StaleAfter = b.StaleAfter
	}
	if a.MinRefreshInterval.Duration == 0 {
		out.MinRefreshInterval = b.MinRefreshInterval
	}
	out.Windows = mergeQuotaWindows(a.Windows, b.Windows)
	out.Budgets = mergeQuotaBudgets(a.Budgets, b.Budgets)
	return &out
}

// mergeQuotaWindows deep-merges per-window thresholds. A window present on only
// one side is used as-is; a window on both is field-merged (agent wins).
func mergeQuotaWindows(a, b *kubeadpv1alpha1.QuotaWindows) *kubeadpv1alpha1.QuotaWindows {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &kubeadpv1alpha1.QuotaWindows{
		FiveHour: mergeQuotaWindow(a.FiveHour, b.FiveHour),
		Weekly:   mergeQuotaWindow(a.Weekly, b.Weekly),
	}
}

// mergeQuotaWindow field-merges one window. MinRemainingPercent (a pointer) uses the
// agent value when set — an explicit 0 counts as set and wins — else the template's.
// ReservePercent (int32) uses the agent value when non-zero, else the template's.
// Pacing is a plain bool with no "unset" value: when the agent defines the
// window, its pacing value wins (it can turn off a template's pacing); when the
// agent omits the window, the template's is used as-is.
func mergeQuotaWindow(a, b *kubeadpv1alpha1.QuotaWindow) *kubeadpv1alpha1.QuotaWindow {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := *a
	if a.MinRemainingPercent == nil {
		out.MinRemainingPercent = b.MinRemainingPercent
	}
	if a.ReservePercent == 0 {
		out.ReservePercent = b.ReservePercent
	}
	// The agent defined the window, so its Pacing stands (out := *a).
	return &out
}

// mergeQuotaBudgets deep-merges ledger budgets per window. A window present on
// only one side is used as-is; a window on both is field-merged (agent wins).
func mergeQuotaBudgets(a, b *kubeadpv1alpha1.QuotaBudgets) *kubeadpv1alpha1.QuotaBudgets {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &kubeadpv1alpha1.QuotaBudgets{
		FiveHour: mergeQuotaBudget(a.FiveHour, b.FiveHour),
		Weekly:   mergeQuotaBudget(a.Weekly, b.Weekly),
		CostUSD:  orDefaultString(a.CostUSD, b.CostUSD),
	}
}

// mergeQuotaBudget field-merges one budget. Tokens (int64) uses the agent value
// when non-zero, else the template's; CostUSD uses the agent value when non-empty.
func mergeQuotaBudget(a, b *kubeadpv1alpha1.QuotaBudget) *kubeadpv1alpha1.QuotaBudget {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := *a
	if a.Tokens == 0 {
		out.Tokens = b.Tokens
	}
	if a.CostUSD == "" {
		out.CostUSD = b.CostUSD
	}
	return &out
}

func orDefaultString(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// mergePodSpec deep-merges an Agent's podSpec with its template's podSpec.
//
// Merge strategy:
//   - Labels, Annotations: maps are combined; Agent wins on key conflict.
//   - Scheduling: NodeSelector maps are combined (Agent wins); Tolerations are
//     appended (template first, then Agent); Affinity uses Agent if non-nil
//     else template (deep-merging affinity is complex and rarely needed).
//   - ExtraVolumes, ExtraVolumeMounts, ExtraEnv: slices are combined, deduped by
//     Name with Agent winning on collision. This avoids generating pods that
//     Kubernetes would reject for duplicate volume/env/mount names.
//   - SystemContainers: each per-container-type override is deep-merged (ExtraEnv
//     and ExtraVolumeMounts combined with Agent winning on Name collision).
//   - Scalar pointer fields (RuntimeClassName, Resources, SecurityContext,
//     PodSecurityContext, Lifecycle): Agent wins if non-nil, else template.
//
// When only one side is non-nil, it is returned as-is (no allocation). When both
// are nil, nil is returned. See issue #282.
func mergePodSpec(agentPS, tmplPS *kubeadpv1alpha1.AgentPodSpec) *kubeadpv1alpha1.AgentPodSpec {
	if agentPS == nil {
		return tmplPS
	}
	if tmplPS == nil {
		return agentPS
	}
	return &kubeadpv1alpha1.AgentPodSpec{
		Labels:             mergeStringMap(agentPS.Labels, tmplPS.Labels),
		Annotations:        mergeStringMap(agentPS.Annotations, tmplPS.Annotations),
		Scheduling:         mergeScheduling(agentPS.Scheduling, tmplPS.Scheduling),
		RuntimeClassName:   firstNonNilPtr(agentPS.RuntimeClassName, tmplPS.RuntimeClassName),
		Resources:          firstNonNilPtr(agentPS.Resources, tmplPS.Resources),
		SecurityContext:    firstNonNilPtr(agentPS.SecurityContext, tmplPS.SecurityContext),
		PodSecurityContext: firstNonNilPtr(agentPS.PodSecurityContext, tmplPS.PodSecurityContext),
		Lifecycle:          firstNonNilPtr(agentPS.Lifecycle, tmplPS.Lifecycle),
		ExtraVolumes:       mergeVolumes(agentPS.ExtraVolumes, tmplPS.ExtraVolumes),
		ExtraVolumeMounts:  mergeVolumeMounts(agentPS.ExtraVolumeMounts, tmplPS.ExtraVolumeMounts),
		ExtraEnv:           mergeEnvVars(agentPS.ExtraEnv, tmplPS.ExtraEnv),
		SystemContainers:   mergeSystemContainers(agentPS.SystemContainers, tmplPS.SystemContainers),
	}
}

// mergeStringMap combines two string maps. Agent (a) wins on key conflict.
// Returns nil if both are empty.
func mergeStringMap(a, b map[string]string) map[string]string {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	out := make(map[string]string, len(a)+len(b))
	for k, v := range b {
		out[k] = v
	}
	for k, v := range a {
		out[k] = v
	}
	return out
}

// mergeNamedSlice combines two slices of named Kubernetes objects. Items from b
// (template) come first, then items from a (agent). On Name collision, the agent
// (a) value replaces the template (b) value. Items with an empty Name are always
// appended. Returns nil if both are empty.
func mergeNamedSlice[T any](a, b []T, nameOf func(T) string) []T {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	out := make([]T, 0, len(a)+len(b))
	idxByName := make(map[string]int, len(a)+len(b))
	add := func(item T, agentWins bool) {
		n := nameOf(item)
		if n == "" {
			out = append(out, item)
			return
		}
		if idx, ok := idxByName[n]; ok && agentWins {
			out[idx] = item // agent wins over earlier (template) entry
		} else if !ok {
			out = append(out, item)
			idxByName[n] = len(out) - 1
		}
		// If collision and !agentWins (a duplicate within template), keep the first.
	}
	for _, item := range b {
		add(item, false)
	}
	for _, item := range a {
		add(item, true)
	}
	return out
}

func mergeVolumes(a, b []corev1.Volume) []corev1.Volume {
	return mergeNamedSlice(a, b, func(v corev1.Volume) string { return v.Name })
}

func mergeVolumeMounts(a, b []corev1.VolumeMount) []corev1.VolumeMount {
	// One volume can be mounted at several paths, so two template mounts of it both stay.
	return inheritNamed(a, b, nil, func(m corev1.VolumeMount) []string {
		return []string{m.Name, prefixed("path:", m.MountPath)}
	})
}

func mergeEnvVars(a, b []corev1.EnvVar) []corev1.EnvVar {
	return mergeNamedSlice(a, b, func(e corev1.EnvVar) string { return e.Name })
}

// mergeScheduling deep-merges two PodScheduling pointers. Agent (a) wins for
// scalar pointer fields; NodeSelector maps are combined (Agent wins); Tolerations
// are appended (template first, then Agent).
func mergeScheduling(a, b *kubeadpv1alpha1.PodScheduling) *kubeadpv1alpha1.PodScheduling {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &kubeadpv1alpha1.PodScheduling{
		NodeSelector: mergeStringMap(a.NodeSelector, b.NodeSelector),
		Tolerations:  mergeTolerations(a.Tolerations, b.Tolerations),
		Affinity:     firstNonNilPtr(a.Affinity, b.Affinity),
	}
}

// mergeTolerations appends agent tolerations after template tolerations.
// Duplicate tolerations are harmless to Kubernetes, so no dedup is performed.
func mergeTolerations(a, b []corev1.Toleration) []corev1.Toleration {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	out := make([]corev1.Toleration, 0, len(a)+len(b))
	out = append(out, b...)
	out = append(out, a...)
	return out
}

// mergeSystemContainers deep-merges per-container-type overrides. Each
// container-type override is merged independently; Agent (a) wins for nil-or-not.
func mergeSystemContainers(a, b *kubeadpv1alpha1.SystemContainerOverrides) *kubeadpv1alpha1.SystemContainerOverrides {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &kubeadpv1alpha1.SystemContainerOverrides{
		ContextInit: mergeInitContainerOverrides(a.ContextInit, b.ContextInit),
		RepoSync:    mergeInitContainerOverrides(a.RepoSync, b.RepoSync),
		PluginInit:  mergeInitContainerOverrides(a.PluginInit, b.PluginInit),
	}
}

// mergeInitContainerOverrides combines ExtraEnv and ExtraVolumeMounts from both
// overrides, deduped by Name with Agent (a) winning on collision.
func mergeInitContainerOverrides(a, b *kubeadpv1alpha1.InitContainerOverrides) *kubeadpv1alpha1.InitContainerOverrides {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return &kubeadpv1alpha1.InitContainerOverrides{
		ExtraEnv:          mergeEnvVars(a.ExtraEnv, b.ExtraEnv),
		ExtraVolumeMounts: mergeVolumeMounts(a.ExtraVolumeMounts, b.ExtraVolumeMounts),
	}
}

// MergeOrchestrator merges orchestrator settings block by block; the Agent wins.
func MergeOrchestrator(a, t *kubeadpv1alpha1.OrchestratorConfig) *kubeadpv1alpha1.OrchestratorConfig {
	if a == nil {
		return t
	}
	if t == nil {
		return a
	}
	return &kubeadpv1alpha1.OrchestratorConfig{
		A2A:          firstNonNilPtr(a.A2A, t.A2A),
		WebTerminal:  firstNonNilPtr(a.WebTerminal, t.WebTerminal),
		Preview:      firstNonNilPtr(a.Preview, t.Preview),
		Instructions: firstNonNilPtr(a.Instructions, t.Instructions),
		Supervisor:   firstNonNilPtr(a.Supervisor, t.Supervisor),
	}
}
