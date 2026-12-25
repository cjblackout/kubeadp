// Copyright Contributors to the kubeadp project

package controller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestRenderWorkerConfigMatchesGolden(t *testing.T) {
	int32Ptr := func(v int32) *int32 { return &v }
	int64Ptr := func(v int64) *int64 { return &v }
	boolPtr := func(v bool) *bool { return &v }
	strPtr := func(v string) *string { return &v }
	engine := kubeadpv1alpha1.AgentEngineOpenCode

	agent := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Engine:            &engine,
			MaxConcurrentJobs: int32Ptr(4),
			Compaction: &kubeadpv1alpha1.CompactionConfig{
				Auto:            boolPtr(true),
				ThresholdTokens: int64Ptr(8000),
				KeepTokens:      int64Ptr(2000),
				Model:           "claude-sonnet-4-20250514",
				Instructions:    "Keep all decisions and open questions",
				BeforeRetry:     boolPtr(true),
			},
			Worker: &kubeadpv1alpha1.WorkerConfig{
				GCMaxAgeDays:      int32Ptr(14),
				StallMinutes:      int32Ptr(15),
				LaunchTimeoutSecs: int32Ptr(90),
				ShutdownGraceSecs: int32Ptr(30),
				DefaultModel:      "claude-sonnet-4-20250514",
				DefaultEffort:     "high",
				MaxRuntime:        "2h",
				Proxy: &kubeadpv1alpha1.WorkerProxyConfig{
					HTTP:    &kubeadpv1alpha1.ValueOrSecretRef{Value: strPtr("http://proxy.example.com:8080")},
					HTTPS:   &kubeadpv1alpha1.ValueOrSecretRef{Value: strPtr("https://proxy.example.com:8443")},
					NoProxy: &kubeadpv1alpha1.ValueOrSecretRef{Value: strPtr("localhost,127.0.0.1,.cluster.local")},
				},
				Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{
					ROPaths:  []string{"/etc/ssl/certs", "/opt/tools"},
					EnvAllow: []string{"CUSTOM_VAR", "ANOTHER_VAR"},
				},
				Hindsight: &kubeadpv1alpha1.WorkerHindsightConfig{
					Enabled:    boolPtr(true),
					Tag:        "v1",
					URL:        "http://hindsight.example.com:8888",
					Profile:    "default",
					AutoRecall: boolPtr(true),
					AutoRetain: boolPtr(true),
				},
				RemoteControl: &kubeadpv1alpha1.WorkerRemoteControlConfig{
					Enabled:   boolPtr(true),
					Autostart: boolPtr(false),
					CheckSecs: int32Ptr(30),
				},
				A2A: &kubeadpv1alpha1.WorkerA2AConfig{
					InterruptMinSecs:     int32Ptr(20),
					LiveStdin:            boolPtr(true),
					LiveIdleSecs:         int32Ptr(60),
					MCPEnabled:           boolPtr(true),
					AckSecs:              int32Ptr(15),
					ForceSecs:            int32Ptr(45),
					Echo:                 boolPtr(true),
					InboxTTLDurationSecs: int32Ptr(300),
				},
			},
			Quota: &kubeadpv1alpha1.QuotaConfig{
				Provider: &kubeadpv1alpha1.QuotaProvider{
					Enforcement:        kubeadpv1alpha1.QuotaEnforcementStrict,
					AccountKey:         "team-alpha",
					StaleAfter:         metav1.Duration{Duration: 2 * time.Hour},
					MinRefreshInterval: metav1.Duration{Duration: 2 * time.Minute},
					Windows: &kubeadpv1alpha1.QuotaWindows{
						FiveHour: &kubeadpv1alpha1.QuotaWindow{
							MinRemainingPercent: int32Ptr(15),
							ReservePercent:      5,
						},
						Weekly: &kubeadpv1alpha1.QuotaWindow{
							MinRemainingPercent: int32Ptr(10),
							ReservePercent:      2,
							Pacing:              true,
						},
					},
					Budgets: &kubeadpv1alpha1.QuotaBudgets{
						FiveHour: &kubeadpv1alpha1.QuotaBudget{
							Tokens:  500000,
							CostUSD: "12.50",
						},
						Weekly: &kubeadpv1alpha1.QuotaBudget{
							Tokens:  2500000,
							CostUSD: "100.25",
						},
					},
				},
			},
		},
	}

	rendered := RenderWorkerConfig(agent, nil, nil)
	if len(rendered.Errors) > 0 {
		t.Fatalf("unexpected render errors: %v", rendered.Errors)
	}

	goldenPath := filepath.Join("..", "..", "src", "kubeadp-agent", "tests", "golden_worker_config.toml")
	goldenBytes, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("failed to read golden file %s: %v", goldenPath, err)
	}

	if string(rendered.ConfigTOML) != string(goldenBytes) {
		t.Fatalf("rendered config.toml does not match golden file %s:\n--- got ---\n%s\n--- want ---\n%s",
			goldenPath, string(rendered.ConfigTOML), string(goldenBytes))
	}

	// Compaction is rendered into its own output so it can be served from the
	// hot-reloaded compaction ConfigMap, never from the subPath-mounted
	// config.toml. Assert it matches a separate golden section.
	compactionGoldenPath := filepath.Join("..", "..", "src", "kubeadp-agent", "tests", "golden_compaction.toml")
	compactionGolden, err := os.ReadFile(compactionGoldenPath)
	if err != nil {
		t.Fatalf("failed to read golden compaction file %s: %v", compactionGoldenPath, err)
	}
	if string(rendered.CompactionTOML) != string(compactionGolden) {
		t.Fatalf("rendered compaction does not match golden file %s:\n--- got ---\n%s\n--- want ---\n%s",
			compactionGoldenPath, string(rendered.CompactionTOML), string(compactionGolden))
	}
	// And it must not be embedded in config.toml (which a running Pod cannot see
	// change and which the agent program reads only once at start).
	if strings.Contains(string(rendered.ConfigTOML), "[compaction]") {
		t.Fatalf("config.toml must not carry a [compaction] section, got:\n%s", string(rendered.ConfigTOML))
	}
}
