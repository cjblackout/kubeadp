// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// TestResolveDefaultEngine verifies the single engine an Agent's daemon runs
// every session/job on: the Agent's own engine wins, then the typed worker
// default, then the platform default. Empty values fall through.
func TestResolveDefaultEngine(t *testing.T) {
	cases := []struct {
		name string
		cfg  agentConfig
		want string
	}{
		{"agent engine wins", agentConfig{engine: ptr.To(kubeadpv1alpha1.AgentEngineClaudeCode)}, "claude-code"},
		{"worker default when no agent engine", agentConfig{worker: &kubeadpv1alpha1.WorkerConfig{DefaultEngine: ptr.To(kubeadpv1alpha1.AgentEngineAntigravity)}}, "antigravity"},
		{"platform default when nothing set", agentConfig{}, "opencode"},
		{"empty agent engine falls through to worker", agentConfig{engine: ptr.To(kubeadpv1alpha1.AgentEngine("")), worker: &kubeadpv1alpha1.WorkerConfig{DefaultEngine: ptr.To(kubeadpv1alpha1.AgentEngineOpenCode)}}, "opencode"},
		{"agent engine beats worker", agentConfig{engine: ptr.To(kubeadpv1alpha1.AgentEngineAntigravity), worker: &kubeadpv1alpha1.WorkerConfig{DefaultEngine: ptr.To(kubeadpv1alpha1.AgentEngineClaudeCode)}}, "antigravity"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.resolveDefaultEngine(); got != tc.want {
				t.Fatalf("resolveDefaultEngine() = %q, want %q", got, tc.want)
			}
		})
	}
}

func orchestratorEngineTestDeployment() *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "agent"}}},
			},
		},
	}
}

func orchestratorEngineTestAgent(withSupervisor bool) *kubeadpv1alpha1.Agent {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
	}
	if withSupervisor {
		agent.Spec.Orchestrator = &kubeadpv1alpha1.OrchestratorConfig{
			Supervisor: &kubeadpv1alpha1.OrchestratorSupervisor{ClaudeSessionArgs: "--resume"},
		}
	}
	return agent
}

func sessionEngineEnv(t *testing.T, dep *appsv1.Deployment) string {
	t.Helper()
	for _, env := range dep.Spec.Template.Spec.Containers[0].Env {
		if env.Name == "AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE" {
			return env.Value
		}
	}
	t.Fatalf("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE env var not found")
	return ""
}

// TestApplyOrchestrator_SessionEngineAlwaysAgentEngine verifies the operator
// ALWAYS passes the Agent's resolved engine to the daemon, regardless of
// whether a supervisor block is present, so a session can never fall back to
// a different engine's binary.
func TestApplyOrchestrator_SessionEngineAlwaysAgentEngine(t *testing.T) {
	cases := []struct {
		name           string
		withSupervisor bool
		cfg            agentConfig
		want           string
	}{
		{"no supervisor, default engine", false, agentConfig{}, "opencode"},
		{"with supervisor, default engine", true, agentConfig{}, "opencode"},
		{"no supervisor, agent engine", false, agentConfig{engine: ptr.To(kubeadpv1alpha1.AgentEngineClaudeCode)}, "claude-code"},
		{"with supervisor, agent engine", true, agentConfig{engine: ptr.To(kubeadpv1alpha1.AgentEngineAntigravity)}, "antigravity"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dep := orchestratorEngineTestDeployment()
			applyOrchestrator(dep, orchestratorEngineTestAgent(tc.withSupervisor), tc.cfg, nil, "hash", "hash")
			if got := sessionEngineEnv(t, dep); got != tc.want {
				t.Fatalf("AGENT_ORCHESTRATE_DEFAULT_SESSION_ENGINE = %q, want %q", got, tc.want)
			}
		})
	}
}
