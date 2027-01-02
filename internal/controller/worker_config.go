// Copyright Contributors to the kubeadp project

package controller

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// WorkerConfigError represents a typed validation error for a worker config key.
type WorkerConfigError struct {
	Key     string
	Message string
}

func (e WorkerConfigError) Error() string {
	return fmt.Sprintf("invalid agent config for %s: %s", e.Key, e.Message)
}

// hasDotDotElement reports whether any path segment is literally "..".
func hasDotDotElement(p string) bool {
	for _, elem := range strings.Split(p, "/") {
		if elem == ".." {
			return true
		}
	}
	return false
}

// RenderedWorkerConfig contains generated TOML bytes and Secret env vars.
// CompactionTOML stays separate so hot reloads never roll the Pod.
type RenderedWorkerConfig struct {
	// ConfigTOML is the worker config.toml. It deliberately does NOT include a
	// [compaction] section: compaction lives in its own hot-reloaded ConfigMap
	// (CompactionTOML) so a changed value reaches a running Pod without a
	// restart, and so the operator can serve it from the directory-mounted
	// compaction ConfigMap (never the subPath-mounted config.toml, which a
	// running Pod cannot see change and which the agent reads only at start).
	ConfigTOML []byte
	// CompactionTOML is the [compaction] section rendered separately: every
	// compaction change leaves the Pod-template hash untouched and reaches a
	// running Pod without a restart.
	CompactionTOML []byte
	EnvVars        []corev1.EnvVar
	Errors         []WorkerConfigError
}

type commonConfigTOML struct {
	HTTPProxy        string `toml:"http_proxy"`
	HTTPSProxy       string `toml:"https_proxy"`
	InstructionsFile string `toml:"instructions_file"`
	NoProxy          string `toml:"no_proxy"`
}

type quotaConfigTOML struct {
	AccountKey                string   `toml:"account_key"`
	FiveHourCostUSD           *float64 `toml:"five_hour_cost_usd"`
	FiveHourMinRemainingPct   *int32   `toml:"five_hour_min_remaining_percent"`
	FiveHourReservePct        int32    `toml:"five_hour_reserve_percent"`
	FiveHourTokens            int64    `toml:"five_hour_tokens"`
	MinRefreshIntervalSecs    int64    `toml:"min_refresh_interval_secs"`
	Mode                      string   `toml:"mode"`
	StaleAfterSecs            int64    `toml:"stale_after_secs"`
	WeeklyCostUSD             *float64 `toml:"weekly_cost_usd"`
	WeeklyMinRemainingPercent *int32   `toml:"weekly_min_remaining_percent"`
	WeeklyPacing              bool     `toml:"weekly_pacing"`
	WeeklyReservePct          int32    `toml:"weekly_reserve_percent"`
	WeeklyTokens              int64    `toml:"weekly_tokens"`
}

type engineTermsTOML struct {
	DataSharing bool `toml:"data_sharing,always"`
}

type workerSectionTOML struct {
	A2AAckSecs          *int32 `toml:"a2a_ack_secs"`
	A2AEcho             *bool  `toml:"a2a_echo"`
	A2AForceSecs        *int32 `toml:"a2a_force_secs"`
	A2AInboxTTLSecs     *int32 `toml:"a2a_inbox_ttl_secs"`
	A2AInterruptMinSecs *int32 `toml:"a2a_interrupt_min_secs"`
	A2ALiveIdleSecs     *int32 `toml:"a2a_live_idle_secs"`
	A2ALiveStdin        *bool  `toml:"a2a_live_stdin"`
	A2AMCPEnabled       *bool  `toml:"a2a_mcp_enabled"`
	DefaultEffort       string `toml:"default_effort"`
	DefaultEngine       string `toml:"default_engine"`
	GCMaxAgeDays        *int32 `toml:"gc_max_age_days"`
	HindsightAutoRecall *bool  `toml:"hindsight_auto_recall"`
	HindsightAutoRetain *bool  `toml:"hindsight_auto_retain"`
	HindsightEnabled    *bool  `toml:"hindsight_enabled"`
	HindsightProfile    string `toml:"hindsight_profile"`
	HindsightTag        string `toml:"hindsight_tag"`
	HindsightTurnSync   *bool  `toml:"hindsight_turn_sync"`
	HindsightURL        string `toml:"hindsight_url"`
	LaunchTimeoutSecs   *int32 `toml:"launch_timeout_secs"`
	MaxParallel         *int32 `toml:"max_parallel"`
	MaxRuntime          string `toml:"max_runtime"`
	ShutdownGraceSecs   *int32 `toml:"shutdown_grace_secs"`
	StallMinutes        *int32 `toml:"stall_minutes"`
}

type compactionSectionTOML struct {
	Auto            *bool  `toml:"auto"`
	BeforeRetry     *bool  `toml:"before_retry"`
	Instructions    string `toml:"instructions"`
	KeepTokens      *int64 `toml:"keep_tokens"`
	Model           string `toml:"model"`
	ThresholdTokens *int64 `toml:"threshold_tokens"`
}

// encodeTOMLSection emits a [section] block with sorted keys from struct toml
// tags. Pointer fields emit when non-nil; value fields emit when non-zero
// unless tagged ",always".
func encodeTOMLSection(section string, v any) string {
	rv := reflect.ValueOf(v)
	rt := rv.Type()
	type kv struct{ k, v string }
	var pairs []kv
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("toml")
		if tag == "" || tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		always := opts == "always"
		fv := rv.Field(i)
		if fv.Kind() == reflect.Pointer {
			if fv.IsNil() {
				continue
			}
			fv = fv.Elem()
			always = true
		}
		if !always && fv.IsZero() {
			continue
		}
		var encoded string
		switch fv.Kind() {
		case reflect.String:
			encoded = strconv.Quote(fv.String())
		case reflect.Bool:
			encoded = strconv.FormatBool(fv.Bool())
		case reflect.Int, reflect.Int32, reflect.Int64:
			encoded = strconv.FormatInt(fv.Int(), 10)
		case reflect.Float64:
			encoded = strconv.FormatFloat(fv.Float(), 'f', -1, 64)
		default:
			continue
		}
		pairs = append(pairs, kv{name, encoded})
	}
	if len(pairs) == 0 {
		return ""
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].k < pairs[j].k })
	var b strings.Builder
	b.WriteByte('[')
	b.WriteString(section)
	b.WriteString("]\n")
	for _, p := range pairs {
		b.WriteString(p.k)
		b.WriteString(" = ")
		b.WriteString(p.v)
		b.WriteByte('\n')
	}
	return b.String()
}

// RenderWorkerConfig merges Agent > Template > KubeadpConfig defaults,
// validates constraints, and renders config.toml plus hot-reloaded compaction.
func RenderWorkerConfig(
	agent *kubeadpv1alpha1.Agent,
	tmpl *kubeadpv1alpha1.AgentTemplate,
	clusterCfg *kubeadpv1alpha1.KubeadpConfig,
) RenderedWorkerConfig {
	var agentWorker, tmplWorker, clusterWorker *kubeadpv1alpha1.WorkerConfig
	var agentQuota, tmplQuota *kubeadpv1alpha1.QuotaConfig
	var agentCompaction, tmplCompaction, defaultsCompaction *kubeadpv1alpha1.CompactionConfig
	if agent != nil {
		agentWorker, agentQuota, agentCompaction = agent.Spec.Worker, agent.Spec.Quota, agent.Spec.Compaction
	}
	if tmpl != nil {
		tmplWorker, tmplQuota, tmplCompaction = tmpl.Spec.Worker, tmpl.Spec.Quota, tmpl.Spec.Compaction
	}
	if clusterCfg != nil {
		clusterWorker = clusterCfg.Spec.WorkerDefaults
		if clusterCfg.Spec.AgentDefaults != nil {
			defaultsCompaction = clusterCfg.Spec.AgentDefaults.Compaction
		}
	}

	merged := MergeWorkerConfigs(agentWorker, tmplWorker, clusterWorker)
	var defaultEngine string
	if (agent != nil && agent.Spec.Engine != nil) ||
		(tmpl != nil && tmpl.Spec.Engine != nil) ||
		(clusterCfg != nil && clusterCfg.Spec.AgentDefaults != nil && clusterCfg.Spec.AgentDefaults.Engine != nil) {
		defaultEngine = string(ResolveEffectiveEngine(agent, tmpl, clusterCfg))
	}
	var maxParallel *int32
	if agent != nil && agent.Spec.MaxConcurrentJobs != nil && *agent.Spec.MaxConcurrentJobs > 0 {
		maxParallel = agent.Spec.MaxConcurrentJobs
	} else if tmpl != nil && tmpl.Spec.MaxConcurrentJobs != nil && *tmpl.Spec.MaxConcurrentJobs > 0 {
		maxParallel = tmpl.Spec.MaxConcurrentJobs
	}

	errs := validateWorkerBounds(maxParallel, merged)
	var envVars []corev1.EnvVar
	var common commonConfigTOML
	// The instructions file is set explicitly so the agent distinguishes a
	// missing ConfigMap/key from unconfigured global instructions.
	if agent != nil && agent.Spec.Instructions != nil && agent.Spec.Instructions.Global != nil {
		common.InstructionsFile = path.Join(InstructionsMountPath, "global.md")
	}
	if merged.Proxy != nil {
		for _, p := range []struct {
			vos *kubeadpv1alpha1.ValueOrSecretRef
			dst *string
			env string
		}{
			{merged.Proxy.HTTP, &common.HTTPProxy, "AGENT_RUN_HTTP_PROXY"},
			{merged.Proxy.HTTPS, &common.HTTPSProxy, "AGENT_RUN_HTTPS_PROXY"},
			{merged.Proxy.NoProxy, &common.NoProxy, "AGENT_RUN_NO_PROXY"},
		} {
			if p.vos == nil {
				continue
			}
			// A literal value goes into TOML; a secret reference becomes a
			// Secret-derived environment variable the agent reads instead.
			if p.vos.Value != nil && *p.vos.Value != "" {
				*p.dst = *p.vos.Value
			} else if p.vos.SecretKeyRef != nil {
				envVars = append(envVars, corev1.EnvVar{Name: p.env, ValueFrom: &corev1.EnvVarSource{SecretKeyRef: p.vos.SecretKeyRef}})
			}
		}
	}

	worker := workerSectionTOML{
		MaxParallel: maxParallel, GCMaxAgeDays: merged.GCMaxAgeDays, StallMinutes: merged.StallMinutes,
		LaunchTimeoutSecs: merged.LaunchTimeoutSecs, ShutdownGraceSecs: merged.ShutdownGraceSecs,
		DefaultEffort: merged.DefaultEffort, DefaultEngine: defaultEngine, MaxRuntime: merged.MaxRuntime,
	}
	if h := merged.Hindsight; h != nil {
		worker.HindsightEnabled, worker.HindsightTag, worker.HindsightURL, worker.HindsightProfile = h.Enabled, h.Tag, h.URL, h.Profile
		worker.HindsightAutoRecall, worker.HindsightAutoRetain, worker.HindsightTurnSync = h.AutoRecall, h.AutoRetain, h.TurnSync
		if h.APIKeySecretRef != nil {
			envVars = append(envVars, corev1.EnvVar{Name: "AGENT_RUN_HINDSIGHT_API_KEY",
				ValueFrom: &corev1.EnvVarSource{SecretKeyRef: h.APIKeySecretRef}})
		}
	}
	if a := merged.A2A; a != nil {
		worker.A2AInterruptMinSecs, worker.A2ALiveStdin, worker.A2ALiveIdleSecs, worker.A2AMCPEnabled =
			a.InterruptMinSecs, a.LiveStdin, a.LiveIdleSecs, a.MCPEnabled
		worker.A2AAckSecs, worker.A2AForceSecs, worker.A2AEcho, worker.A2AInboxTTLSecs = a.AckSecs, a.ForceSecs, a.Echo, a.InboxTTLDurationSecs
	}

	// Quota is rendered as a [quota] TOML section so the worker enforces the
	// same provider quota the operator gates on. Use the SAME deep-merge the
	// gate uses (mergeQuota) rather than the agent's provider wholesale: an
	// Agent that sets only enforcement and inherits its budgets from the
	// template must still render those budgets to the worker. Changing budgets
	// changes the rendered TOML, the worker-config hash, and rolls the Agent.
	var effectiveProvider *kubeadpv1alpha1.QuotaProvider
	if mq := mergeQuota(agentQuota, tmplQuota); mq != nil {
		effectiveProvider = mq.Provider
	}
	quota, qErrs := buildQuotaTOML(effectiveProvider)
	errs = append(errs, qErrs...)

	var buf bytes.Buffer
	addSec := func(name string, v any, sep bool) {
		if s := encodeTOMLSection(name, v); s != "" {
			buf.WriteString(s)
			if sep {
				buf.WriteByte('\n')
			}
		}
	}
	addSec("common", common, true)
	addSec("quota", quota, true)
	if agent != nil && agent.Spec.EngineTerms != nil {
		addSec("engine_terms", engineTermsTOML{DataSharing: agent.Spec.EngineTerms.DataSharing}, true)
	} else if tmpl != nil && tmpl.Spec.EngineTerms != nil {
		addSec("engine_terms", engineTermsTOML{DataSharing: tmpl.Spec.EngineTerms.DataSharing}, true)
	}
	addSec("worker", worker, false)

	var compactionBuf bytes.Buffer
	// Compaction is rendered separately and served from its own
	// directory-mounted, hot-reloaded ConfigMap, NOT from the subPath-mounted
	// config.toml (which a running Pod cannot see change and which the agent
	// reads only once at start). Because compaction never lands in
	// config.toml, the worker-config hash never includes it and a compaction
	// change never rolls the Pod.
	if c := mergeCompaction(agentCompaction, tmplCompaction, defaultsCompaction); c != nil {
		if s := encodeTOMLSection("compaction", compactionSectionTOML{
			Auto: c.Auto, BeforeRetry: c.BeforeRetry, Instructions: c.Instructions,
			KeepTokens: c.KeepTokens, Model: c.Model, ThresholdTokens: c.ThresholdTokens,
		}); s != "" {
			compactionBuf.WriteString(s)
			compactionBuf.WriteByte('\n')
		}
	}
	return RenderedWorkerConfig{ConfigTOML: buf.Bytes(), CompactionTOML: compactionBuf.Bytes(), EnvVars: envVars, Errors: errs}
}

// validateWorkerBounds validates the merged worker fields against their
// supported ranges, returning a typed error per offending key.
func validateWorkerBounds(maxParallel *int32, m kubeadpv1alpha1.WorkerConfig) []WorkerConfigError {
	var errs []WorkerConfigError
	if maxParallel != nil && (*maxParallel < 1 || *maxParallel > 64) {
		errs = append(errs, WorkerConfigError{Key: "worker.max_parallel", Message: fmt.Sprintf("value %d out of bounds (1-64)", *maxParallel)})
	}
	type bound struct {
		key string
		val *int32
		min int32
	}
	checks := []bound{
		{"worker.gc_max_age_days", m.GCMaxAgeDays, 1},
		{"worker.stall_minutes", m.StallMinutes, 1},
		{"worker.launch_timeout_secs", m.LaunchTimeoutSecs, 1},
		{"worker.shutdown_grace_secs", m.ShutdownGraceSecs, 1},
	}
	if m.A2A != nil {
		checks = append(checks, bound{"worker.a2a_inbox_ttl_secs", m.A2A.InboxTTLDurationSecs, 10})
	}
	for _, c := range checks {
		if c.val != nil && *c.val < c.min {
			errs = append(errs, WorkerConfigError{Key: c.key, Message: fmt.Sprintf("must be at least %d", c.min)})
		}
	}
	return errs
}

// buildQuotaTOML maps an effective QuotaProvider onto the worker's [quota]
// TOML section. It returns the section and any validation errors (e.g. a cost
// budget that does not parse as a number).
func buildQuotaTOML(p *kubeadpv1alpha1.QuotaProvider) (quotaConfigTOML, []WorkerConfigError) {
	var q quotaConfigTOML
	if p == nil {
		return q, nil
	}
	var errs []WorkerConfigError
	parseCost := func(key, raw string) *float64 {
		if raw == "" {
			return nil
		}
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			errs = append(errs, WorkerConfigError{Key: key, Message: fmt.Sprintf("invalid number %q", raw)})
			return nil
		}
		return &f
	}
	q.Mode, q.AccountKey = strings.ToLower(string(p.Enforcement)), p.AccountKey
	if p.Windows != nil {
		if w := p.Windows.FiveHour; w != nil {
			q.FiveHourMinRemainingPct, q.FiveHourReservePct = w.MinRemainingPercent, w.ReservePercent
		}
		if w := p.Windows.Weekly; w != nil {
			q.WeeklyMinRemainingPercent, q.WeeklyReservePct, q.WeeklyPacing = w.MinRemainingPercent, w.ReservePercent, w.Pacing
		}
	}
	if p.Budgets != nil {
		if b := p.Budgets.FiveHour; b != nil {
			q.FiveHourTokens, q.FiveHourCostUSD = b.Tokens, parseCost("quota.budgets.fiveHour.costUSD", b.CostUSD)
		}
		if b := p.Budgets.Weekly; b != nil {
			q.WeeklyTokens, q.WeeklyCostUSD = b.Tokens, parseCost("quota.budgets.weekly.costUSD", b.CostUSD)
		}
	}
	if p.StaleAfter.Duration > 0 {
		q.StaleAfterSecs = int64(p.StaleAfter.Seconds())
	}
	if p.MinRefreshInterval.Duration > 0 {
		q.MinRefreshIntervalSecs = int64(p.MinRefreshInterval.Seconds())
	}
	return q, errs
}

// mergeSkipFields lists WorkerConfig fields resolved elsewhere (StallPolicy is per Job).
var mergeSkipFields = map[string]bool{"StallPolicy": true}

// nestedMergeTypes lists pointer-to-struct fields merged recursively instead of atomically.
var nestedMergeTypes = map[reflect.Type]bool{
	reflect.TypeFor[kubeadpv1alpha1.WorkerProxyConfig]():     true,
	reflect.TypeFor[kubeadpv1alpha1.WorkerHindsightConfig](): true,
	reflect.TypeFor[kubeadpv1alpha1.WorkerA2AConfig]():       true,
}

// mergeFirstSet merges struct layers highest-to-lowest; first non-nil/non-zero wins.
func mergeFirstSet[T any](layers ...*T) *T {
	var out *T
	for _, layer := range layers {
		if layer == nil {
			continue
		}
		if out == nil {
			out = new(T)
		}
		mergeStructValues(reflect.ValueOf(out).Elem(), reflect.ValueOf(layer).Elem())
	}
	return out
}

func mergeStructValues(dst, src reflect.Value) {
	rt := dst.Type()
	for i := 0; i < rt.NumField(); i++ {
		if mergeSkipFields[rt.Field(i).Name] {
			continue
		}
		df, sf := dst.Field(i), src.Field(i)
		if !df.CanSet() || sf.IsZero() {
			continue
		}
		if sf.Kind() == reflect.Pointer && nestedMergeTypes[sf.Elem().Type()] {
			if df.IsNil() {
				df.Set(reflect.New(sf.Elem().Type()))
			}
			mergeStructValues(df.Elem(), sf.Elem())
			continue
		}
		if df.IsZero() {
			df.Set(sf)
		}
	}
}

// MergeWorkerConfigs merges Agent > Template > Cluster WorkerConfig objects.
func MergeWorkerConfigs(agent, tmpl, cluster *kubeadpv1alpha1.WorkerConfig) kubeadpv1alpha1.WorkerConfig {
	if merged := mergeFirstSet(agent, tmpl, cluster); merged != nil {
		return *merged
	}
	return kubeadpv1alpha1.WorkerConfig{}
}

// mergeCompaction merges compaction config (Agent > template > defaults).
func mergeCompaction(agent, tmpl, defaults *kubeadpv1alpha1.CompactionConfig) *kubeadpv1alpha1.CompactionConfig {
	return mergeFirstSet(agent, tmpl, defaults)
}

var compactionFieldLabels = map[string]string{
	"thresholdTokens": "threshold tokens",
	"keepTokens":      "keep tokens",
	"model":           "compaction model",
	"instructions":    "compaction instructions",
}

// compactionEngineSupport mirrors website/docs/operator-guide/compaction.md.
var compactionEngineSupport = map[string]map[string]bool{
	"opencode":    {"auto": true, "keepTokens": true, "model": true},
	"claude-code": {"auto": true, "thresholdTokens": true, "instructions": true},
	"antigravity": {"thresholdTokens": true, "instructions": true},
}

// compactionUnsupportedFields reports set compaction fields the engine ignores.
func compactionUnsupportedFields(engine string, c *kubeadpv1alpha1.CompactionConfig) []string {
	if c == nil {
		return nil
	}
	supported := compactionEngineSupport[engine]
	if supported == nil {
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

// workerConfigHashForPod hashes config.toml (excluding hot-reloaded compaction)
// so the operator can fingerprint the config served to a Pod.
func workerConfigHashForPod(configTOML []byte) string {
	sum := sha256.Sum256(configTOML)
	return fmt.Sprintf("%x", sum)
}
