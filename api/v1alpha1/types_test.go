// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

func TestJobJSONRoundTrip(t *testing.T) {
	ptrBool := func(b bool) *bool { return &b }
	dur := metav1.Duration{Duration: 10 * time.Minute}
	job := Job{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "kubeadp.io/v1alpha1",
			Kind:       "Job",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-job",
			Namespace: "default",
		},
		Spec: JobSpec{
			AgentRef: &AgentReference{Name: "dev-agent"},
			Project:  "my-repo",
			GitRef:   "feat/xyz",
			Model:    "claude-3-7-sonnet",
			Effort:   "high",
			Sandbox:  ptrBool(true),
			AddDirs:  []string{"/workspace/extra"},
			Plan:     ptrBool(false),
			Timeout:  &dur,
			Hindsight: &JobHindsight{
				Enabled: ptrBool(true),
				Bank:    "dev-bank",
				Query:   "context priming",
			},
			Proxy: "http://proxy.local:8080",
			FromPatch: &FromPatchSource{
				Text: "diff --git a/file b/file...",
			},
			Jobset: "jobset-123",
		},
		Status: JobExecutionStatus{
			Phase: JobPhaseRunning,
			JobID: "job-456",
			Worker: &WorkerJobStatus{
				Status:         "running",
				Engine:         "antigravity",
				Model:          "claude-3-7-sonnet",
				ElapsedSeconds: 42,
				ConversationID: "conv-789",
				Branch:         "agent/worktree-1",
				Worktree:       "/workspace/.agent-jobs/job-456",
				Commit:         "abcdef1",
				Diff: &DiffStat{
					Files:     2,
					Additions: 20,
					Deletions: 5,
				},
				Todo: []TodoItemStatus{
					{Content: "Refactor core", Status: "done"},
					{Content: "Run tests", Status: "in_progress"},
				},
				PendingPermissions: 1,
				LastAction: &JobAction{
					Type:   "interrupt",
					By:     "user-admin",
					Time:   metav1.Now(),
					Result: "ok",
				},
			},
		},
	}

	bytes, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("failed to marshal job: %v", err)
	}

	var decoded Job
	if err := json.Unmarshal(bytes, &decoded); err != nil {
		t.Fatalf("failed to unmarshal job: %v", err)
	}

	if decoded.Spec.Project != "my-repo" {
		t.Errorf("expected project 'my-repo', got %q", decoded.Spec.Project)
	}
	if decoded.Status.Worker == nil || decoded.Status.JobID != "job-456" {
		t.Errorf("expected job id 'job-456', got %+v", decoded.Status.Worker)
	}
}

func TestAgentWorkerConfigJSONRoundTrip(t *testing.T) {
	ptrBool := func(b bool) *bool { return &b }
	ptrInt32 := func(i int32) *int32 { return &i }
	eng := AgentEngineAntigravity
	if EngineDisplayName(string(eng)) != "Antigravity" {
		t.Fatalf("expected Antigravity display name, got %q", EngineDisplayName(string(eng)))
	}

	agent := Agent{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "kubeadp.io/v1alpha1",
			Kind:       "Agent",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: AgentSpec{
			Engine: &eng,
			Worker: &WorkerConfig{
				MaxParallel:       ptrInt32(8),
				GCMaxAgeDays:      ptrInt32(7),
				StallMinutes:      ptrInt32(15),
				LaunchTimeoutSecs: ptrInt32(30),
				ShutdownGraceSecs: ptrInt32(25),
				DefaultModel:      "claude-3-7-sonnet",
				DefaultEffort:     "medium",
				DefaultBaseBranch: "main",
				DefaultEngine:     &eng,
				MaxRuntime:        "2h",
				JobsDirName:       ".agent-jobs",
				ReposRoot:         "/workspace/.agent-repos",
				Proxy: &WorkerProxyConfig{
					HTTP: &ValueOrSecretRef{
						SecretKeyRef: &corev1.SecretKeySelector{
							LocalObjectReference: corev1.LocalObjectReference{Name: "proxy-secret"},
							Key:                  "http_proxy",
						},
					},
				},
				Hindsight: &WorkerHindsightConfig{
					Enabled:    ptrBool(true),
					Bank:       "bank-1",
					AutoRecall: ptrBool(true),
					AutoRetain: ptrBool(false),
					APIKeySecretRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "hindsight-secret"},
						Key:                  "api-key",
					},
				},
				RemoteControl: &WorkerRemoteControlConfig{
					Enabled:   ptrBool(true),
					Autostart: ptrBool(true),
					CheckSecs: ptrInt32(30),
				},
				A2A: &WorkerA2AConfig{
					Enabled:          ptrBool(true),
					InterruptMinSecs: ptrInt32(15),
					LiveStdin:        ptrBool(true),
					Echo:             ptrBool(true),
				},
				Sandbox: &WorkerSandboxConfig{
					ROPaths:  []string{"/workspace/read-only", "/etc/instructions"},
					EnvAllow: []string{"CUSTOM_FLAG"},
				},
			},
		},
		Status: AgentStatus{
			Worker: &WorkerStatus{
				Version: "2026.11.64",
				Ready:   true,
				Capacity: &WorkerCapacityStatus{
					MaxParallel: 8,
					Running:     2,
				},
				Disk: &WorkerDiskStatus{
					TotalBytes: 100000000000,
					FreeBytes:  50000000000,
				},
				Auth: &WorkerAuthStatus{
					State: "ok",
					Engines: []WorkerEngineAuthState{
						{Engine: "opencode", State: "authenticated"},
						{Engine: "antigravity", State: "authenticated"},
					},
				},
				Capabilities: []WorkerCapability{
					{
						Engine:    "antigravity",
						Transport: "local",
						Endpoints: map[string]string{
							"job_start": "native",
							"pause":     "native",
						},
					},
				},
				Models: []string{"claude-3-7-sonnet", "gemini-2.5-pro"},
				Quota: []WorkerQuotaStatus{
					{
						Group:            "claude",
						RemainingPercent: 85,
					},
				},
				Projects: []WorkerProjectStatus{
					{
						Name:   "kubeadp",
						Branch: "main",
						Jobs:   12,
					},
				},
			},
		},
	}

	bytes, err := json.Marshal(agent)
	if err != nil {
		t.Fatalf("failed to marshal agent: %v", err)
	}

	var decoded Agent
	if err := json.Unmarshal(bytes, &decoded); err != nil {
		t.Fatalf("failed to unmarshal agent: %v", err)
	}

	if decoded.Spec.Worker == nil || *decoded.Spec.Worker.MaxParallel != 8 {
		t.Errorf("expected MaxParallel 8, got %+v", decoded.Spec.Worker)
	}
	if decoded.Status.Worker == nil || decoded.Status.Worker.Capacity.Running != 2 {
		t.Errorf("expected worker status running 2, got %+v", decoded.Status.Worker)
	}
}

func TestCRDYAMLsContainCELRulesAndEnums(t *testing.T) {
	crdFiles := []string{
		"deploy/crds/kubeadp.io_jobs.yaml",
		"deploy/crds/kubeadp.io_agents.yaml",
		"deploy/crds/kubeadp.io_agenttemplates.yaml",
		"deploy/crds/kubeadp.io_kubeadpconfigs.yaml",
		"charts/kubeadp/crds/kubeadp.io_jobs.yaml",
		"charts/kubeadp/crds/kubeadp.io_agents.yaml",
		"charts/kubeadp/crds/kubeadp.io_agenttemplates.yaml",
		"charts/kubeadp/crds/kubeadp.io_kubeadpconfigs.yaml",
	}

	for _, rel := range crdFiles {
		path := filepath.Join("../..", rel)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("failed to read CRD file %s: %v", path, err)
		}

		var raw map[string]any
		if err := yaml.Unmarshal(data, &raw); err != nil {
			t.Fatalf("failed to parse YAML in %s: %v", path, err)
		}

		content := string(data)
		switch {
		case filepath.Base(rel) == "kubeadp.io_jobs.yaml":
			// Assert CEL rules and enum values exist
			for _, exp := range []string{
				"either agentRef or templateRef must be specified",
				"quota-exhausted",
				"self-terminated",
			} {
				if !contains(content, exp) {
					t.Errorf("%s missing expected token %q", rel, exp)
				}
			}
		case filepath.Base(rel) == "kubeadp.io_agents.yaml":
			for _, exp := range []string{
				"spec.engine must match spec.worker.defaultEngine when both are",
				"opencode",
				"antigravity",
				"claude-code",
				"roPaths entries must be absolute paths without",
			} {
				if !contains(content, exp) {
					t.Errorf("%s missing expected token %q", rel, exp)
				}
			}
		}
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 || searchString(s, substr))
}

func searchString(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func TestAgentCRDEngineEnum(t *testing.T) {
	for _, rel := range []string{
		filepath.Join("..", "..", "deploy", "crds", "kubeadp.io_agents.yaml"),
		filepath.Join("..", "..", "deploy", "crds", "kubeadp.io_agenttemplates.yaml"),
		filepath.Join("..", "..", "charts", "kubeadp", "crds", "kubeadp.io_agents.yaml"),
		filepath.Join("..", "..", "charts", "kubeadp", "crds", "kubeadp.io_agenttemplates.yaml"),
	} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(data)
		for _, eng := range []string{"opencode", "antigravity", "claude-code"} {
			if !strings.Contains(text, "- "+eng+"\n") {
				t.Fatalf("%s must allow %s", rel, eng)
			}
		}
	}
}

func TestEngineDisplayName(t *testing.T) {
	cases := map[string]string{
		"antigravity": "Antigravity",
		"opencode":    "OpenCode",
		"claude-code": "Claude Code",
		"custom":      "custom",
	}
	for in, want := range cases {
		if got := EngineDisplayName(in); got != want {
			t.Fatalf("EngineDisplayName(%q) = %q, want %q", in, got, want)
		}
	}
}
