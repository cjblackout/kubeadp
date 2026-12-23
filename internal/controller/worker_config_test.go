// Copyright Contributors to the kubeadp project

package controller

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestRenderWorkerConfigGolden(t *testing.T) {
	ptrBool := func(b bool) *bool { return &b }
	ptrInt32 := func(i int32) *int32 { return &i }
	engAntigravity := kubeadpv1alpha1.AgentEngineAntigravity
	engOpenCode := kubeadpv1alpha1.AgentEngineOpenCode
	proxyVal := "http://proxy.corp.internal:8080"

	clusterCfg := &kubeadpv1alpha1.KubeadpConfig{
		Spec: kubeadpv1alpha1.KubeadpConfigSpec{
			WorkerDefaults: &kubeadpv1alpha1.WorkerConfig{
				MaxParallel:       ptrInt32(4),
				GCMaxAgeDays:      ptrInt32(14),
				DefaultModel:      "default-cluster-model",
				DefaultEngine:     &engOpenCode,
				ShutdownGraceSecs: ptrInt32(30),
			},
		},
	}

	tmpl := &kubeadpv1alpha1.AgentTemplate{
		Spec: kubeadpv1alpha1.AgentTemplateSpec{
			Engine: &engAntigravity,
			Worker: &kubeadpv1alpha1.WorkerConfig{
				MaxParallel:  ptrInt32(8),
				DefaultModel: "template-model",
				StallMinutes: ptrInt32(20),
				A2A: &kubeadpv1alpha1.WorkerA2AConfig{
					InterruptMinSecs: ptrInt32(15),
					LiveStdin:        ptrBool(true),
					Echo:             ptrBool(true),
				},
				Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{
					ROPaths: []string{"/etc/global-instructions", "/workspace/shared"},
				},
			},
		},
	}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Engine: &engAntigravity,
			Worker: &kubeadpv1alpha1.WorkerConfig{
				MaxParallel:       ptrInt32(16), // Overrides tmpl (8) and cluster (4)
				LaunchTimeoutSecs: ptrInt32(25),
				MaxRuntime:        "1h30m",
				Proxy: &kubeadpv1alpha1.WorkerProxyConfig{
					HTTP: &kubeadpv1alpha1.ValueOrSecretRef{
						Value: &proxyVal,
					},
					HTTPS: &kubeadpv1alpha1.ValueOrSecretRef{
						SecretKeyRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: "proxy-secret"},
							Key:                  "https_proxy",
						},
					},
				},
				Hindsight: &kubeadpv1alpha1.WorkerHindsightConfig{
					Enabled:    ptrBool(true),
					Bank:       "bank-42",
					AutoRecall: ptrBool(true),
					APIKeySecretRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "hs-secret"},
						Key:                  "key",
					},
				},
				RemoteControl: &kubeadpv1alpha1.WorkerRemoteControlConfig{
					Enabled:   ptrBool(true),
					Autostart: ptrBool(true),
					CheckSecs: ptrInt32(20),
				},
			},
		},
	}

	rendered := RenderWorkerConfig(agent, tmpl, clusterCfg)
	if len(rendered.Errors) > 0 {
		t.Fatalf("unexpected validation errors: %+v", rendered.Errors)
	}

	tomlStr := string(rendered.ConfigTOML)

	// Verify sections and key values in rendered TOML
	expectedLines := []string{
		"[common]",
		`http_proxy = "http://proxy.corp.internal:8080"`,
		`sandbox_ro_paths = ["/etc/global-instructions", "/workspace/shared"]`,
		"[worker]",
		`a2a_echo = true`,
		`a2a_interrupt_min_secs = 15`,
		`a2a_live_stdin = true`,
		`default_engine = "antigravity"`,
		`default_model = "template-model"`,
		`gc_max_age_days = 14`,
		`hindsight_auto_recall = true`,
		`hindsight_bank = "bank-42"`,
		`hindsight_enabled = true`,
		`launch_timeout_secs = 25`,
		`max_parallel = 16`,
		`max_runtime = "1h30m"`,
		`remote_control = true`,
		`remote_control_autostart = true`,
		`remote_control_check_secs = 20`,
		`shutdown_grace_secs = 30`,
		`stall_minutes = 20`,
	}

	for _, line := range expectedLines {
		if !strings.Contains(tomlStr, line) {
			t.Errorf("rendered TOML missing line %q\nFull output:\n%s", line, tomlStr)
		}
	}

	// Verify environment variables (Secret refs)
	if len(rendered.EnvVars) != 2 {
		t.Fatalf("expected 2 secret env vars, got %d: %+v", len(rendered.EnvVars), rendered.EnvVars)
	}

	foundHTTPSProxy := false
	foundHindsightKey := false
	for _, env := range rendered.EnvVars {
		if env.Name == "AGENT_RUN_HTTPS_PROXY" && env.ValueFrom.SecretKeyRef.Name == "proxy-secret" {
			foundHTTPSProxy = true
		}
		if env.Name == "AGENT_RUN_HINDSIGHT_API_KEY" && env.ValueFrom.SecretKeyRef.Name == "hs-secret" {
			foundHindsightKey = true
		}
	}
	if !foundHTTPSProxy || !foundHindsightKey {
		t.Errorf("expected secret env vars AGENT_RUN_HTTPS_PROXY and AGENT_RUN_HINDSIGHT_API_KEY, got %+v", rendered.EnvVars)
	}
}

func TestRenderWorkerConfigValidationErrors(t *testing.T) {
	ptrInt32 := func(i int32) *int32 { return &i }

	agent := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Worker: &kubeadpv1alpha1.WorkerConfig{
				MaxParallel:       ptrInt32(100), // Out of bounds (1-64)
				GCMaxAgeDays:      ptrInt32(0),   // Must be >= 1
				StallMinutes:      ptrInt32(-1),  // Must be >= 1
				LaunchTimeoutSecs: ptrInt32(0),   // Must be >= 1
				ShutdownGraceSecs: ptrInt32(0),   // Must be >= 1
				RemoteControl: &kubeadpv1alpha1.WorkerRemoteControlConfig{
					CheckSecs: ptrInt32(5), // Minimum 10
				},
				A2A: &kubeadpv1alpha1.WorkerA2AConfig{
					InboxTTLDurationSecs: ptrInt32(3), // Minimum 10
				},
				Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{
					ROPaths: []string{"relative/path", "/var/../etc"},
				},
			},
		},
	}

	rendered := RenderWorkerConfig(agent, nil, nil)
	if len(rendered.Errors) != 9 {
		t.Fatalf("expected 9 validation errors, got %d: %+v", len(rendered.Errors), rendered.Errors)
	}

	errorKeys := make(map[string]bool)
	for _, err := range rendered.Errors {
		errorKeys[err.Key] = true
	}

	for _, expectedKey := range []string{
		"worker.max_parallel",
		"worker.gc_max_age_days",
		"worker.stall_minutes",
		"worker.launch_timeout_secs",
		"worker.shutdown_grace_secs",
		"worker.remote_control_check_secs",
		"worker.a2a_inbox_ttl_secs",
		"common.sandbox_ro_paths",
	} {
		if !errorKeys[expectedKey] {
			t.Errorf("expected validation error for key %q, got errors: %+v", expectedKey, rendered.Errors)
		}
	}
}

func TestRenderWorkerConfigSandboxROPathsDotsInName(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Worker: &kubeadpv1alpha1.WorkerConfig{
				Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{
					ROPaths: []string{"/srv/a..b", "/etc/..data"},
				},
			},
		},
	}

	rendered := RenderWorkerConfig(agent, nil, nil)
	if len(rendered.Errors) != 0 {
		t.Fatalf("expected no validation errors, got %+v", rendered.Errors)
	}
}

func TestRenderWorkerConfigQuotaBudgets(t *testing.T) {
	// An agent with a fully-specified provider budget renders a [quota] section.
	agent := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Quota: &kubeadpv1alpha1.QuotaConfig{
				Provider: &kubeadpv1alpha1.QuotaProvider{
					Enforcement: kubeadpv1alpha1.QuotaEnforcementStrict,
					Windows: &kubeadpv1alpha1.QuotaWindows{
						FiveHour: &kubeadpv1alpha1.QuotaWindow{MinRemainingPercent: int32Ptr(10), ReservePercent: 5},
						Weekly:   &kubeadpv1alpha1.QuotaWindow{MinRemainingPercent: int32Ptr(5), Pacing: true},
					},
					AccountKey:         "acct-1",
					StaleAfter:         metav1.Duration{Duration: 6 * time.Hour},
					OnStale:            kubeadpv1alpha1.QuotaOnStaleDeny,
					MinRefreshInterval: metav1.Duration{Duration: 30 * time.Second},
					Budgets: &kubeadpv1alpha1.QuotaBudgets{
						FiveHour: &kubeadpv1alpha1.QuotaBudget{Tokens: 2000, CostUSD: "1.5"},
						Weekly:   &kubeadpv1alpha1.QuotaBudget{Tokens: 50000, CostUSD: "10"},
					},
				},
			},
		},
	}

	rendered := RenderWorkerConfig(agent, nil, nil)
	if len(rendered.Errors) > 0 {
		t.Fatalf("unexpected validation errors: %+v", rendered.Errors)
	}
	tomlStr := string(rendered.ConfigTOML)

	expectedLines := []string{
		"[quota]",
		"mode = \"strict\"",
		"five_hour_min_remaining_percent = 10",
		"five_hour_reserve_percent = 5",
		"weekly_min_remaining_percent = 5",
		"weekly_pacing = true",
		"five_hour_tokens = 2000",
		"five_hour_cost_usd = 1.5",
		"weekly_tokens = 50000",
		"weekly_cost_usd = 10",
		"account_key = \"acct-1\"",
		"stale_after_secs = 21600",
		"on_stale = \"deny\"",
		"min_refresh_interval_secs = 30",
	}
	for _, line := range expectedLines {
		if !strings.Contains(tomlStr, line) {
			t.Errorf("rendered TOML missing line %q\nFull output:\n%s", line, tomlStr)
		}
	}
}

func TestRenderWorkerConfigNoProviderNoQuota(t *testing.T) {
	// An agent with no provider renders no [quota] section (keeps existing TOML).
	agent := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Worker: &kubeadpv1alpha1.WorkerConfig{},
		},
	}
	rendered := RenderWorkerConfig(agent, nil, nil)
	if strings.Contains(string(rendered.ConfigTOML), "[quota]") {
		t.Errorf("unexpected [quota] section for agent without provider:\n%s", string(rendered.ConfigTOML))
	}

	// A template provider is used when the agent has none.
	tmpl := &kubeadpv1alpha1.AgentTemplate{
		Spec: kubeadpv1alpha1.AgentTemplateSpec{
			Quota: &kubeadpv1alpha1.QuotaConfig{
				Provider: &kubeadpv1alpha1.QuotaProvider{
					Enforcement: kubeadpv1alpha1.QuotaEnforcementWarn,
					Budgets: &kubeadpv1alpha1.QuotaBudgets{
						FiveHour: &kubeadpv1alpha1.QuotaBudget{Tokens: 1000},
					},
				},
			},
		},
	}
	rendered2 := RenderWorkerConfig(agent, tmpl, nil)
	tomlStr := string(rendered2.ConfigTOML)
	if !strings.Contains(tomlStr, "[quota]") || !strings.Contains(tomlStr, "five_hour_tokens = 1000") {
		t.Errorf("expected [quota] from template provider:\n%s", tomlStr)
	}

	// An agent provider wins over a template provider.
	agentWithProvider := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Quota: &kubeadpv1alpha1.QuotaConfig{
				Provider: &kubeadpv1alpha1.QuotaProvider{
					Budgets: &kubeadpv1alpha1.QuotaBudgets{
						FiveHour: &kubeadpv1alpha1.QuotaBudget{Tokens: 42},
					},
				},
			},
		},
	}
	rendered3 := RenderWorkerConfig(agentWithProvider, tmpl, nil)
	if !strings.Contains(string(rendered3.ConfigTOML), "five_hour_tokens = 42") {
		t.Errorf("agent provider should win over template:\n%s", string(rendered3.ConfigTOML))
	}
	if strings.Contains(string(rendered3.ConfigTOML), "five_hour_tokens = 1000") {
		t.Errorf("template provider should not leak into agent render:\n%s", string(rendered3.ConfigTOML))
	}

	// An agent that sets only enforcement and inherits its budgets from the
	// template must still render those budgets to the worker (the gate and the
	// worker config must use the same merged quota).
	agentOnlyEnforcement := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Quota: &kubeadpv1alpha1.QuotaConfig{
				Provider: &kubeadpv1alpha1.QuotaProvider{
					Enforcement: kubeadpv1alpha1.QuotaEnforcementStrict,
				},
			},
		},
	}
	tmplBudgets := &kubeadpv1alpha1.AgentTemplate{
		Spec: kubeadpv1alpha1.AgentTemplateSpec{
			Quota: &kubeadpv1alpha1.QuotaConfig{
				Provider: &kubeadpv1alpha1.QuotaProvider{
					AccountKey: "tmpl-acct",
					Budgets: &kubeadpv1alpha1.QuotaBudgets{
						FiveHour: &kubeadpv1alpha1.QuotaBudget{Tokens: 2000},
						Weekly:   &kubeadpv1alpha1.QuotaBudget{Tokens: 50000},
					},
				},
			},
		},
	}
	rendered4 := RenderWorkerConfig(agentOnlyEnforcement, tmplBudgets, nil)
	tomlStr4 := string(rendered4.ConfigTOML)
	for _, want := range []string{
		"[quota]",
		"mode = \"strict\"",
		"account_key = \"tmpl-acct\"",
		"five_hour_tokens = 2000",
		"weekly_tokens = 50000",
	} {
		if !strings.Contains(tomlStr4, want) {
			t.Errorf("expected merged provider to render %q to the worker:\n%s", want, tomlStr4)
		}
	}
}

func TestRenderWorkerConfigQuotaBadCost(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Quota: &kubeadpv1alpha1.QuotaConfig{
				Provider: &kubeadpv1alpha1.QuotaProvider{
					Budgets: &kubeadpv1alpha1.QuotaBudgets{
						FiveHour: &kubeadpv1alpha1.QuotaBudget{CostUSD: "not-a-number"},
					},
				},
			},
		},
	}
	rendered := RenderWorkerConfig(agent, nil, nil)
	if len(rendered.Errors) == 0 {
		t.Fatalf("expected a validation error for bad costUSD")
	}
	found := false
	for _, e := range rendered.Errors {
		if e.Key == "quota.budgets.fiveHour.costUSD" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected error key quota.budgets.fiveHour.costUSD, got %+v", rendered.Errors)
	}
}

func TestRenderWorkerConfigRemoteControlStaticName(t *testing.T) {
	enabled := true
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "antigravity-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Worker: &kubeadpv1alpha1.WorkerConfig{
				RemoteControl: &kubeadpv1alpha1.WorkerRemoteControlConfig{
					Enabled:   &enabled,
					Autostart: &enabled,
				},
			},
		},
	}
	rendered := RenderWorkerConfig(agent, nil, nil)
	if len(rendered.Errors) > 0 {
		t.Fatalf("unexpected validation errors: %+v", rendered.Errors)
	}
	tomlStr := string(rendered.ConfigTOML)
	if !strings.Contains(tomlStr, `remote_control_name = "antigravity-orch"`) {
		t.Errorf("expected static remote_control_name in TOML, got:\n%s", tomlStr)
	}
}
