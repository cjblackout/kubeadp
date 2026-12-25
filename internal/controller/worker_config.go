// Copyright Contributors to the kubeadp project

package controller

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// WorkerConfigError represents a typed validation error for a specific worker configuration key.
type WorkerConfigError struct {
	Key     string
	Message string
}

func (e WorkerConfigError) Error() string {
	return fmt.Sprintf("invalid worker config for %s: %s", e.Key, e.Message)
}

// hasDotDotElement reports whether any element of p is exactly "..". Dots
// inside a file or directory name (for example /srv/a..b) are not a path
// traversal and are allowed.
func hasDotDotElement(p string) bool {
	for _, elem := range strings.Split(p, "/") {
		if elem == ".." {
			return true
		}
	}
	return false
}

// RenderedWorkerConfig contains the generated worker-config bytes and environment variables.
type RenderedWorkerConfig struct {
	// ConfigTOML is the worker config.toml. It deliberately does NOT include a
	// [compaction] section: compaction lives in its own hot-reloaded ConfigMap
	// (CompactionTOML) so a changed value reaches a running Pod without a restart.
	ConfigTOML []byte
	// CompactionTOML is the [compaction] section, rendered separately so the
	// operator can serve it from the directory-mounted, hot-reloaded compaction
	// ConfigMap (never the subPath-mounted config.toml, which a running Pod cannot
	// see change and which the agent program reads only once at start).
	CompactionTOML []byte
	EnvVars        []corev1.EnvVar
	Errors         []WorkerConfigError
}

// RenderWorkerConfig takes an Agent, optional AgentTemplate, and optional KubeadpConfig,
// merges them (Agent > Template > Config defaults), validates the combined settings,
// and produces the config.toml file content and Secret-derived environment variables.
func RenderWorkerConfig(
	agent *kubeadpv1alpha1.Agent,
	tmpl *kubeadpv1alpha1.AgentTemplate,
	clusterCfg *kubeadpv1alpha1.KubeadpConfig,
) RenderedWorkerConfig {
	var errors []WorkerConfigError

	var agentWorker *kubeadpv1alpha1.WorkerConfig
	var tmplWorker *kubeadpv1alpha1.WorkerConfig
	var clusterWorker *kubeadpv1alpha1.WorkerConfig

	if agent != nil {
		agentWorker = agent.Spec.Worker
	}
	if tmpl != nil {
		tmplWorker = tmpl.Spec.Worker
	}
	if clusterCfg != nil {
		clusterWorker = clusterCfg.Spec.WorkerDefaults
	}

	merged := MergeWorkerConfigs(agentWorker, tmplWorker, clusterWorker)

	// Ensure engine setting aligns using the shared resolution chain
	var defaultEngine *kubeadpv1alpha1.AgentEngine
	if (agent != nil && agent.Spec.Engine != nil) ||
		(tmpl != nil && tmpl.Spec.Engine != nil) ||
		(clusterCfg != nil && clusterCfg.Spec.AgentDefaults != nil && clusterCfg.Spec.AgentDefaults.Engine != nil) {
		eff := ResolveEffectiveEngine(agent, tmpl, clusterCfg)
		defaultEngine = &eff
	}

	// Resolve max parallel jobs from spec.maxConcurrentJobs (Agent > Template).
	var maxParallel *int32
	if agent != nil && agent.Spec.MaxConcurrentJobs != nil && *agent.Spec.MaxConcurrentJobs > 0 {
		maxParallel = agent.Spec.MaxConcurrentJobs
	} else if tmpl != nil && tmpl.Spec.MaxConcurrentJobs != nil && *tmpl.Spec.MaxConcurrentJobs > 0 {
		maxParallel = tmpl.Spec.MaxConcurrentJobs
	}

	// Validate bounds and constraints
	if maxParallel != nil {
		if *maxParallel < 1 || *maxParallel > 64 {
			errors = append(errors, WorkerConfigError{
				Key:     "worker.max_parallel",
				Message: fmt.Sprintf("value %d out of bounds (1-64)", *maxParallel),
			})
		}
	}
	if merged.GCMaxAgeDays != nil && *merged.GCMaxAgeDays < 1 {
		errors = append(errors, WorkerConfigError{
			Key:     "worker.gc_max_age_days",
			Message: "must be at least 1",
		})
	}
	if merged.StallMinutes != nil && *merged.StallMinutes < 1 {
		errors = append(errors, WorkerConfigError{
			Key:     "worker.stall_minutes",
			Message: "must be at least 1",
		})
	}
	if merged.LaunchTimeoutSecs != nil && *merged.LaunchTimeoutSecs < 1 {
		errors = append(errors, WorkerConfigError{
			Key:     "worker.launch_timeout_secs",
			Message: "must be at least 1",
		})
	}
	if merged.ShutdownGraceSecs != nil && *merged.ShutdownGraceSecs < 1 {
		errors = append(errors, WorkerConfigError{
			Key:     "worker.shutdown_grace_secs",
			Message: "must be at least 1",
		})
	}
	if merged.RemoteControl != nil && merged.RemoteControl.CheckSecs != nil {
		if *merged.RemoteControl.CheckSecs < 10 {
			errors = append(errors, WorkerConfigError{
				Key:     "worker.remote_control_check_secs",
				Message: "must be at least 10",
			})
		}
	}
	if merged.A2A != nil {
		if merged.A2A.InboxTTLDurationSecs != nil && *merged.A2A.InboxTTLDurationSecs < 10 {
			errors = append(errors, WorkerConfigError{
				Key:     "worker.a2a_inbox_ttl_secs",
				Message: "must be at least 10",
			})
		}
	}
	if merged.Sandbox != nil {
		for _, p := range merged.Sandbox.ROPaths {
			if !strings.HasPrefix(p, "/") || hasDotDotElement(p) {
				errors = append(errors, WorkerConfigError{
					Key:     "common.sandbox_ro_paths",
					Message: fmt.Sprintf("path %q must be absolute and contain no '..'", p),
				})
			}
		}
	}

	var envVars []corev1.EnvVar
	commonKeys := make(map[string]string)
	workerKeys := make(map[string]string)

	// Proxy
	if merged.Proxy != nil {
		handleValueOrSecret := func(vos *kubeadpv1alpha1.ValueOrSecretRef, tomlKey, envName string) {
			if vos == nil {
				return
			}
			if vos.Value != nil && *vos.Value != "" {
				commonKeys[tomlKey] = quoteTOML(*vos.Value)
			} else if vos.SecretKeyRef != nil {
				envVars = append(envVars, corev1.EnvVar{
					Name: envName,
					ValueFrom: &corev1.EnvVarSource{
						SecretKeyRef: vos.SecretKeyRef,
					},
				})
			}
		}
		handleValueOrSecret(merged.Proxy.HTTP, "http_proxy", "AGENT_RUN_HTTP_PROXY")
		handleValueOrSecret(merged.Proxy.HTTPS, "https_proxy", "AGENT_RUN_HTTPS_PROXY")
		handleValueOrSecret(merged.Proxy.NoProxy, "no_proxy", "AGENT_RUN_NO_PROXY")
	}

	// Sandbox
	if merged.Sandbox != nil {
		if len(merged.Sandbox.ROPaths) > 0 {
			var quoted []string
			for _, p := range merged.Sandbox.ROPaths {
				quoted = append(quoted, quoteTOML(p))
			}
			commonKeys["sandbox_ro_paths"] = "[" + strings.Join(quoted, ", ") + "]"
		}
		if len(merged.Sandbox.EnvAllow) > 0 {
			var quoted []string
			for _, ea := range merged.Sandbox.EnvAllow {
				quoted = append(quoted, quoteTOML(ea))
			}
			commonKeys["sandbox_env_allow"] = "[" + strings.Join(quoted, ", ") + "]"
		}
	}

	// Worker fields
	if maxParallel != nil {
		workerKeys["max_parallel"] = strconv.FormatInt(int64(*maxParallel), 10)
	}
	if merged.GCMaxAgeDays != nil {
		workerKeys["gc_max_age_days"] = strconv.FormatInt(int64(*merged.GCMaxAgeDays), 10)
	}
	if merged.StallMinutes != nil {
		workerKeys["stall_minutes"] = strconv.FormatInt(int64(*merged.StallMinutes), 10)
	}
	if merged.LaunchTimeoutSecs != nil {
		workerKeys["launch_timeout_secs"] = strconv.FormatInt(int64(*merged.LaunchTimeoutSecs), 10)
	}
	if merged.ShutdownGraceSecs != nil {
		workerKeys["shutdown_grace_secs"] = strconv.FormatInt(int64(*merged.ShutdownGraceSecs), 10)
	}
	if merged.DefaultModel != "" {
		workerKeys["default_model"] = quoteTOML(merged.DefaultModel)
	}
	if merged.DefaultEffort != "" {
		workerKeys["default_effort"] = quoteTOML(merged.DefaultEffort)
	}
	if defaultEngine != nil && *defaultEngine != "" {
		workerKeys["default_engine"] = quoteTOML(string(*defaultEngine))
	}
	if merged.MaxRuntime != "" {
		workerKeys["max_runtime"] = quoteTOML(merged.MaxRuntime)
	}

	// Hindsight
	if merged.Hindsight != nil {
		if merged.Hindsight.Enabled != nil {
			workerKeys["hindsight_enabled"] = strconv.FormatBool(*merged.Hindsight.Enabled)
		}
		if merged.Hindsight.Tag != "" {
			workerKeys["hindsight_tag"] = quoteTOML(merged.Hindsight.Tag)
		}
		if merged.Hindsight.URL != "" {
			workerKeys["hindsight_url"] = quoteTOML(merged.Hindsight.URL)
		}
		if merged.Hindsight.Profile != "" {
			workerKeys["hindsight_profile"] = quoteTOML(merged.Hindsight.Profile)
		}
		if merged.Hindsight.AutoRecall != nil {
			workerKeys["hindsight_auto_recall"] = strconv.FormatBool(*merged.Hindsight.AutoRecall)
		}
		if merged.Hindsight.AutoRetain != nil {
			workerKeys["hindsight_auto_retain"] = strconv.FormatBool(*merged.Hindsight.AutoRetain)
		}
		if merged.Hindsight.TurnSync != nil {
			workerKeys["hindsight_turn_sync"] = strconv.FormatBool(*merged.Hindsight.TurnSync)
		}
		if merged.Hindsight.APIKeySecretRef != nil {
			envVars = append(envVars, corev1.EnvVar{
				Name: "AGENT_RUN_HINDSIGHT_API_KEY",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: merged.Hindsight.APIKeySecretRef,
				},
			})
		}
	}

	// Remote Control
	if merged.RemoteControl != nil {
		if merged.RemoteControl.Enabled != nil {
			workerKeys["remote_control"] = strconv.FormatBool(*merged.RemoteControl.Enabled)
		}
		if merged.RemoteControl.Autostart != nil {
			workerKeys["remote_control_autostart"] = strconv.FormatBool(*merged.RemoteControl.Autostart)
		}
		if merged.RemoteControl.CheckSecs != nil {
			workerKeys["remote_control_check_secs"] = strconv.FormatInt(int64(*merged.RemoteControl.CheckSecs), 10)
		}
		if agent != nil && agent.Name != "" {
			workerKeys["remote_control_name"] = quoteTOML(agent.Name)
		}
	}

	// A2A
	if merged.A2A != nil {
		if merged.A2A.InterruptMinSecs != nil {
			workerKeys["a2a_interrupt_min_secs"] = strconv.FormatInt(int64(*merged.A2A.InterruptMinSecs), 10)
		}
		if merged.A2A.LiveStdin != nil {
			workerKeys["a2a_live_stdin"] = strconv.FormatBool(*merged.A2A.LiveStdin)
		}
		if merged.A2A.LiveIdleSecs != nil {
			workerKeys["a2a_live_idle_secs"] = strconv.FormatInt(int64(*merged.A2A.LiveIdleSecs), 10)
		}
		if merged.A2A.MCPEnabled != nil {
			workerKeys["a2a_mcp_enabled"] = strconv.FormatBool(*merged.A2A.MCPEnabled)
		}
		if merged.A2A.AckSecs != nil {
			workerKeys["a2a_ack_secs"] = strconv.FormatInt(int64(*merged.A2A.AckSecs), 10)
		}
		if merged.A2A.ForceSecs != nil {
			workerKeys["a2a_force_secs"] = strconv.FormatInt(int64(*merged.A2A.ForceSecs), 10)
		}
		if merged.A2A.Echo != nil {
			workerKeys["a2a_echo"] = strconv.FormatBool(*merged.A2A.Echo)
		}
		if merged.A2A.InboxTTLDurationSecs != nil {
			workerKeys["a2a_inbox_ttl_secs"] = strconv.FormatInt(int64(*merged.A2A.InboxTTLDurationSecs), 10)
		}
	}

	// Quota provider. Rendered as a [quota] TOML section so the worker enforces
	// the same provider quota the operator gates on. Use the SAME deep-merge the
	// gate uses (mergeQuota, via MergeAgentWithTemplate) rather than the agent's
	// provider wholesale: an Agent that sets only e.g. enforcement and inherits
	// its budgets from the template must still render those budgets to the
	// worker. Changing budgets changes the rendered TOML, which changes the
	// worker config hash and rolls the Agent.
	var effectiveProvider *kubeadpv1alpha1.QuotaProvider
	var agentQuota, tmplQuota *kubeadpv1alpha1.QuotaConfig
	if agent != nil {
		agentQuota = agent.Spec.Quota
	}
	if tmpl != nil {
		tmplQuota = tmpl.Spec.Quota
	}
	if mergedQuota := mergeQuota(agentQuota, tmplQuota); mergedQuota != nil {
		effectiveProvider = mergedQuota.Provider
	}
	quotaKeys, quotaErrs := renderQuotaTOML(effectiveProvider)
	errors = append(errors, quotaErrs...)

	// Compaction. Rendered as a [compaction] TOML section the agent program can
	// apply on all its engines. It is returned separately (CompactionTOML) and
	// served from its own directory-mounted ConfigMap, hot-reloaded like
	// project-banks, NOT from the subPath-mounted config.toml (which a running Pod
	// cannot see change and which the agent program reads only once at start).
	// Because compaction never lands in config.toml, the worker-config-hash never
	// includes it and a compaction change never rolls the Pod.
	var agentCompaction, tmplCompaction, defaultsCompaction *kubeadpv1alpha1.CompactionConfig
	if agent != nil {
		agentCompaction = agent.Spec.Compaction
	}
	if tmpl != nil {
		tmplCompaction = tmpl.Spec.Compaction
	}
	if clusterCfg != nil && clusterCfg.Spec.AgentDefaults != nil {
		defaultsCompaction = clusterCfg.Spec.AgentDefaults.Compaction
	}
	compaction := mergeCompaction(agentCompaction, tmplCompaction, defaultsCompaction)

	compactionKeys := make(map[string]string)
	if compaction != nil {
		if compaction.Auto != nil {
			compactionKeys["auto"] = strconv.FormatBool(*compaction.Auto)
		}
		if compaction.ThresholdTokens != nil {
			compactionKeys["threshold_tokens"] = strconv.FormatInt(*compaction.ThresholdTokens, 10)
		}
		if compaction.KeepTokens != nil {
			compactionKeys["keep_tokens"] = strconv.FormatInt(*compaction.KeepTokens, 10)
		}
		if compaction.Model != "" {
			compactionKeys["model"] = quoteTOML(compaction.Model)
		}
		if compaction.Instructions != "" {
			compactionKeys["instructions"] = quoteTOML(compaction.Instructions)
		}
		if compaction.BeforeRetry != nil {
			compactionKeys["before_retry"] = strconv.FormatBool(*compaction.BeforeRetry)
		}
	}

	// Render the main config.toml (common, quota, engine_terms, worker) with
	// deterministic key order. Compaction is rendered into a separate buffer:
	// it is served from the directory-mounted, hot-reloaded compaction ConfigMap,
	// not from the subPath-mounted config.toml.
	var buf bytes.Buffer
	if len(commonKeys) > 0 {
		buf.WriteString("[common]\n")
		var sortedKeys []string
		for k := range commonKeys {
			sortedKeys = append(sortedKeys, k)
		}
		sort.Strings(sortedKeys)
		for _, k := range sortedKeys {
			buf.WriteString(fmt.Sprintf("%s = %s\n", k, commonKeys[k]))
		}
		buf.WriteString("\n")
	}

	if len(quotaKeys) > 0 {
		buf.WriteString("[quota]\n")
		var sortedKeys []string
		for k := range quotaKeys {
			sortedKeys = append(sortedKeys, k)
		}
		sort.Strings(sortedKeys)
		for _, k := range sortedKeys {
			buf.WriteString(fmt.Sprintf("%s = %s\n", k, quotaKeys[k]))
		}
		buf.WriteString("\n")
	}

	var compactionBuf bytes.Buffer
	if len(compactionKeys) > 0 {
		compactionBuf.WriteString("[compaction]\n")
		var sortedKeys []string
		for k := range compactionKeys {
			sortedKeys = append(sortedKeys, k)
		}
		sort.Strings(sortedKeys)
		for _, k := range sortedKeys {
			compactionBuf.WriteString(fmt.Sprintf("%s = %s\n", k, compactionKeys[k]))
		}
		compactionBuf.WriteString("\n")
	}

	// Engine terms (only emitted when set on Agent or template, Agent wins).
	var effectiveEngineTerms *kubeadpv1alpha1.EngineTermsConfig
	if agent != nil && agent.Spec.EngineTerms != nil {
		effectiveEngineTerms = agent.Spec.EngineTerms
	} else if tmpl != nil && tmpl.Spec.EngineTerms != nil {
		effectiveEngineTerms = tmpl.Spec.EngineTerms
	}

	if effectiveEngineTerms != nil {
		buf.WriteString("[engine_terms]\n")
		buf.WriteString(fmt.Sprintf("accepted = %s\n", strconv.FormatBool(effectiveEngineTerms.Accepted)))
		buf.WriteString(fmt.Sprintf("data_sharing = %s\n", strconv.FormatBool(effectiveEngineTerms.DataSharing)))
		buf.WriteString("\n")
	}

	if len(workerKeys) > 0 {
		buf.WriteString("[worker]\n")
		var sortedKeys []string
		for k := range workerKeys {
			sortedKeys = append(sortedKeys, k)
		}
		sort.Strings(sortedKeys)
		for _, k := range sortedKeys {
			buf.WriteString(fmt.Sprintf("%s = %s\n", k, workerKeys[k]))
		}
	}

	return RenderedWorkerConfig{
		ConfigTOML:     buf.Bytes(),
		CompactionTOML: compactionBuf.Bytes(),
		EnvVars:        envVars,
		Errors:         errors,
	}
}

func quoteTOML(s string) string {
	return strconv.Quote(s)
}

// renderQuotaTOML maps an effective QuotaProvider onto the worker's [quota]
// TOML keys. It returns the rendered keys (nil when there is no provider) and
// any validation errors (e.g. a cost budget that does not parse as a number).
func renderQuotaTOML(provider *kubeadpv1alpha1.QuotaProvider) (map[string]string, []WorkerConfigError) {
	if provider == nil {
		return nil, nil
	}
	keys := make(map[string]string)
	var errs []WorkerConfigError
	addErr := func(key, msg string) {
		errs = append(errs, WorkerConfigError{Key: key, Message: msg})
	}

	// mode: enforcement (Off/Audit/Warn/Strict) -> off/audit/warn/strict.
	if provider.Enforcement != "" {
		keys["mode"] = quoteTOML(strings.ToLower(string(provider.Enforcement)))
	}

	// Window thresholds.
	if provider.Windows != nil {
		if w := provider.Windows.FiveHour; w != nil {
			if w.MinRemainingPercent != nil {
				keys["five_hour_min_remaining_percent"] = strconv.FormatFloat(float64(*w.MinRemainingPercent), 'f', -1, 64)
			}
			if w.ReservePercent != 0 {
				keys["five_hour_reserve_percent"] = strconv.FormatFloat(float64(w.ReservePercent), 'f', -1, 64)
			}
		}
		if w := provider.Windows.Weekly; w != nil {
			if w.MinRemainingPercent != nil {
				keys["weekly_min_remaining_percent"] = strconv.FormatFloat(float64(*w.MinRemainingPercent), 'f', -1, 64)
			}
			if w.ReservePercent != 0 {
				keys["weekly_reserve_percent"] = strconv.FormatFloat(float64(w.ReservePercent), 'f', -1, 64)
			}
			// weekly_pacing is emitted only when true (default is false).
			if w.Pacing {
				keys["weekly_pacing"] = "true"
			}
		}
	}

	// Ledger budgets.
	if provider.Budgets != nil {
		if b := provider.Budgets.FiveHour; b != nil {
			if b.Tokens != 0 {
				keys["five_hour_tokens"] = strconv.FormatInt(b.Tokens, 10)
			}
			if b.CostUSD != "" {
				if _, err := strconv.ParseFloat(b.CostUSD, 64); err != nil {
					addErr("quota.budgets.fiveHour.costUSD", fmt.Sprintf("invalid number %q", b.CostUSD))
				} else {
					keys["five_hour_cost_usd"] = strconv.FormatFloat(mustParseFloat(b.CostUSD), 'f', -1, 64)
				}
			}
		}
		if b := provider.Budgets.Weekly; b != nil {
			if b.Tokens != 0 {
				keys["weekly_tokens"] = strconv.FormatInt(b.Tokens, 10)
			}
			if b.CostUSD != "" {
				if _, err := strconv.ParseFloat(b.CostUSD, 64); err != nil {
					addErr("quota.budgets.weekly.costUSD", fmt.Sprintf("invalid number %q", b.CostUSD))
				} else {
					keys["weekly_cost_usd"] = strconv.FormatFloat(mustParseFloat(b.CostUSD), 'f', -1, 64)
				}
			}
		}
		// provider.Budgets.CostUSD (top-level) is informational only; it has no
		// worker field and is intentionally not rendered.
	}

	// Account key.
	if provider.AccountKey != "" {
		keys["account_key"] = quoteTOML(provider.AccountKey)
	}

	// Staleness and refresh cadence (emit when set to a non-zero duration).
	if provider.StaleAfter.Duration > 0 {
		keys["stale_after_secs"] = strconv.FormatInt(int64(provider.StaleAfter.Seconds()), 10)
	}
	if provider.MinRefreshInterval.Duration > 0 {
		keys["min_refresh_interval_secs"] = strconv.FormatInt(int64(provider.MinRefreshInterval.Seconds()), 10)
	}

	if len(keys) == 0 {
		return nil, errs
	}
	return keys, errs
}

// mustParseFloat parses s as a float. Callers must have validated s first.
func mustParseFloat(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

// MergeWorkerConfigs merges Agent, Template, and Cluster WorkerConfig objects.
// Agent takes precedence over Template, which takes precedence over Cluster.
// Scalar fields: first non-nil / non-zero wins.
// List fields: replace (Agent replaces Template; Template replaces Cluster).
func MergeWorkerConfigs(
	agent *kubeadpv1alpha1.WorkerConfig,
	tmpl *kubeadpv1alpha1.WorkerConfig,
	cluster *kubeadpv1alpha1.WorkerConfig,
) kubeadpv1alpha1.WorkerConfig {
	var merged kubeadpv1alpha1.WorkerConfig

	all := []*kubeadpv1alpha1.WorkerConfig{cluster, tmpl, agent}
	for _, c := range all {
		if c == nil {
			continue
		}
		if c.GCMaxAgeDays != nil {
			merged.GCMaxAgeDays = c.GCMaxAgeDays
		}
		if c.StallMinutes != nil {
			merged.StallMinutes = c.StallMinutes
		}
		if c.LaunchTimeoutSecs != nil {
			merged.LaunchTimeoutSecs = c.LaunchTimeoutSecs
		}
		if c.ShutdownGraceSecs != nil {
			merged.ShutdownGraceSecs = c.ShutdownGraceSecs
		}
		if c.DefaultModel != "" {
			merged.DefaultModel = c.DefaultModel
		}
		if c.DefaultEffort != "" {
			merged.DefaultEffort = c.DefaultEffort
		}
		if c.MaxRuntime != "" {
			merged.MaxRuntime = c.MaxRuntime
		}

		if c.Proxy != nil {
			if merged.Proxy == nil {
				merged.Proxy = &kubeadpv1alpha1.WorkerProxyConfig{}
			}
			if c.Proxy.HTTP != nil {
				merged.Proxy.HTTP = c.Proxy.HTTP
			}
			if c.Proxy.HTTPS != nil {
				merged.Proxy.HTTPS = c.Proxy.HTTPS
			}
			if c.Proxy.NoProxy != nil {
				merged.Proxy.NoProxy = c.Proxy.NoProxy
			}
		}

		if c.Hindsight != nil {
			if merged.Hindsight == nil {
				merged.Hindsight = &kubeadpv1alpha1.WorkerHindsightConfig{}
			}
			if c.Hindsight.Enabled != nil {
				merged.Hindsight.Enabled = c.Hindsight.Enabled
			}
			if c.Hindsight.Tag != "" {
				merged.Hindsight.Tag = c.Hindsight.Tag
			}
			if c.Hindsight.URL != "" {
				merged.Hindsight.URL = c.Hindsight.URL
			}
			if c.Hindsight.Profile != "" {
				merged.Hindsight.Profile = c.Hindsight.Profile
			}
			if c.Hindsight.AutoRecall != nil {
				merged.Hindsight.AutoRecall = c.Hindsight.AutoRecall
			}
			if c.Hindsight.AutoRetain != nil {
				merged.Hindsight.AutoRetain = c.Hindsight.AutoRetain
			}
			if c.Hindsight.TurnSync != nil {
				merged.Hindsight.TurnSync = c.Hindsight.TurnSync
			}
			if c.Hindsight.APIKeySecretRef != nil {
				merged.Hindsight.APIKeySecretRef = c.Hindsight.APIKeySecretRef
			}
		}

		if c.RemoteControl != nil {
			if merged.RemoteControl == nil {
				merged.RemoteControl = &kubeadpv1alpha1.WorkerRemoteControlConfig{}
			}
			if c.RemoteControl.Enabled != nil {
				merged.RemoteControl.Enabled = c.RemoteControl.Enabled
			}
			if c.RemoteControl.Autostart != nil {
				merged.RemoteControl.Autostart = c.RemoteControl.Autostart
			}
			if c.RemoteControl.CheckSecs != nil {
				merged.RemoteControl.CheckSecs = c.RemoteControl.CheckSecs
			}
		}

		if c.A2A != nil {
			if merged.A2A == nil {
				merged.A2A = &kubeadpv1alpha1.WorkerA2AConfig{}
			}
			if c.A2A.InterruptMinSecs != nil {
				merged.A2A.InterruptMinSecs = c.A2A.InterruptMinSecs
			}
			if c.A2A.LiveStdin != nil {
				merged.A2A.LiveStdin = c.A2A.LiveStdin
			}
			if c.A2A.LiveIdleSecs != nil {
				merged.A2A.LiveIdleSecs = c.A2A.LiveIdleSecs
			}
			if c.A2A.MCPEnabled != nil {
				merged.A2A.MCPEnabled = c.A2A.MCPEnabled
			}
			if c.A2A.AckSecs != nil {
				merged.A2A.AckSecs = c.A2A.AckSecs
			}
			if c.A2A.ForceSecs != nil {
				merged.A2A.ForceSecs = c.A2A.ForceSecs
			}
			if c.A2A.Echo != nil {
				merged.A2A.Echo = c.A2A.Echo
			}
			if c.A2A.InboxTTLDurationSecs != nil {
				merged.A2A.InboxTTLDurationSecs = c.A2A.InboxTTLDurationSecs
			}
		}

		if c.Sandbox != nil {
			if merged.Sandbox == nil {
				merged.Sandbox = &kubeadpv1alpha1.WorkerSandboxConfig{}
			}
			if c.Sandbox.ROPaths != nil {
				merged.Sandbox.ROPaths = c.Sandbox.ROPaths
			}
			if c.Sandbox.EnvAllow != nil {
				merged.Sandbox.EnvAllow = c.Sandbox.EnvAllow
			}
		}
	}

	return merged
}

// mergeCompaction merges the compaction configuration of the Agent, its template
// and the cluster agent defaults, field by field (Agent wins, then template, then
// defaults). It returns nil when none of the three set any compaction field.
func mergeCompaction(agent, tmpl, defaults *kubeadpv1alpha1.CompactionConfig) *kubeadpv1alpha1.CompactionConfig {
	var merged *kubeadpv1alpha1.CompactionConfig
	all := []*kubeadpv1alpha1.CompactionConfig{defaults, tmpl, agent}
	for _, c := range all {
		if c == nil {
			continue
		}
		if merged == nil {
			merged = &kubeadpv1alpha1.CompactionConfig{}
		}
		if c.Auto != nil {
			merged.Auto = c.Auto
		}
		if c.ThresholdTokens != nil {
			merged.ThresholdTokens = c.ThresholdTokens
		}
		if c.KeepTokens != nil {
			merged.KeepTokens = c.KeepTokens
		}
		if c.Model != "" {
			merged.Model = c.Model
		}
		if c.Instructions != "" {
			merged.Instructions = c.Instructions
		}
		if c.BeforeRetry != nil {
			merged.BeforeRetry = c.BeforeRetry
		}
	}
	return merged
}

// compactionFieldLabels maps compaction fields to user-facing labels used in
// the CompactionPartlySupported condition message.
var compactionFieldLabels = map[string]string{
	"thresholdTokens": "threshold tokens",
	"keepTokens":      "keep tokens",
	"model":           "compaction model",
	"instructions":    "compaction instructions",
}

// compactionUnsupportedFields reports which compaction fields the given engine
// does not support, among the fields actually set in the merged compaction
// config. The matrix must agree with the "Engine Support" table in
// website/docs/features/compaction.md (the single source of truth, checked by
// TestCompactionSupportTableMatchesDocs): OpenCode applies auto (its
// compaction.auto), keepTokens (compaction.keep.tokens) and model
// (agents.compaction.model); Claude Code applies auto (automatic compaction off
// with manual compaction kept) and thresholdTokens (its auto-compact window);
// Antigravity applies thresholdTokens (its auto-compact override).
// instructions reach the Claude Code and Antigravity compactions through the
// restarted-run continuation prompt. beforeRetry is an operator-level
// behaviour and is supported on every engine (it is not checked here).
func compactionUnsupportedFields(engine string, c *kubeadpv1alpha1.CompactionConfig) []string {
	if c == nil {
		return nil
	}
	// Field -> does the engine honor this field's values.
	var supported map[string]bool
	switch engine {
	case "opencode":
		supported = map[string]bool{
			"auto":       true,
			"keepTokens": true,
			"model":      true,
		}
	case "claude-code":
		supported = map[string]bool{
			"auto":            true,
			"thresholdTokens": true,
			"instructions":    true,
		}
	case "antigravity":
		supported = map[string]bool{
			"thresholdTokens": true,
			"instructions":    true,
		}
	default:
		supported = map[string]bool{"instructions": true}
	}
	var out []string
	for field, set := range map[string]bool{
		"auto":            c.Auto != nil,
		"thresholdTokens": c.ThresholdTokens != nil,
		"keepTokens":      c.KeepTokens != nil,
		"model":           c.Model != "",
		"instructions":    c.Instructions != "",
	} {
		if set && !supported[field] {
			if label := compactionFieldLabels[field]; label != "" {
				out = append(out, label)
			} else {
				out = append(out, field)
			}
		}
	}
	sort.Strings(out)
	return out
}

// part of this config.toml at all (it lives in its own hot-reloaded ConfigMap),
// so every compaction change leaves the Pod-template hash untouched and a new
// value reaches a running Pod without a restart; every other worker value is
// read at start and must roll the Pod to take effect.
func workerConfigHashForPod(configTOML []byte) string {
	sum := sha256.Sum256(configTOML)
	return fmt.Sprintf("%x", sum)
}
