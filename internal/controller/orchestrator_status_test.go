// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func orchestratorTestAgent(name string) *kubeadpv1alpha1.Agent {
	return &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID("uid-" + name)},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role: kubeadpv1alpha1.AgentRoleOrchestrator,
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Preview: &kubeadpv1alpha1.OrchestratorPreviewConfig{PortStart: 8000, PortEnd: 8100},
			},
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions:  &kubeadpv1alpha1.VolumePersistence{},
				Workspace: &kubeadpv1alpha1.VolumePersistence{},
			},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Orchestrator: &kubeadpv1alpha1.OrchestratorStatus{RepoSyncRepos: 2},
		},
	}
}

func TestReconcileOrchestratorComponentStatus(t *testing.T) {
	agent := orchestratorTestAgent("orch")
	cl := fake.NewClientBuilder().WithScheme(teamTestScheme(t)).Build()
	r := &AgentReconciler{Client: cl}

	r.reconcileOrchestratorComponentStatus(context.Background(), agent, true)

	st := agent.Status.Orchestrator
	if st == nil {
		t.Fatal("expected orchestrator status")
	}
	if !st.DeploymentReady {
		t.Fatal("expected deploymentReady true")
	}
	if st.RepoSyncReady == nil || *st.RepoSyncReady {
		t.Fatalf("expected RepoSyncReady false without a running pod, got %+v", st.RepoSyncReady)
	}
	wantServices := []string{ServerServiceName("orch"), PreviewServiceName("orch")}
	if len(st.Services) != 2 || st.Services[0] != wantServices[0] || st.Services[1] != wantServices[1] {
		t.Fatalf("expected services %v, got %v", wantServices, st.Services)
	}
	wantPVCs := []string{ServerSessionPVCName("orch"), ServerWorkspacePVCName("orch")}
	if len(st.PVCs) != 2 || st.PVCs[0] != wantPVCs[0] || st.PVCs[1] != wantPVCs[1] {
		t.Fatalf("expected pvcs %v, got %v", wantPVCs, st.PVCs)
	}
	if st.ObservedAt.IsZero() {
		t.Fatal("expected observedAt to be set")
	}
}

func TestReconcileOrchestratorComponentStatus_NotReady(t *testing.T) {
	agent := orchestratorTestAgent("orch")
	agent.Status.Orchestrator.RepoSyncRepos = 0
	cl := fake.NewClientBuilder().WithScheme(teamTestScheme(t)).Build()
	r := &AgentReconciler{Client: cl}

	r.reconcileOrchestratorComponentStatus(context.Background(), agent, false)

	st := agent.Status.Orchestrator
	if st == nil {
		t.Fatal("expected orchestrator status")
	}
	if st.DeploymentReady {
		t.Fatal("expected deploymentReady false")
	}
	if st.RepoSyncReady != nil {
		t.Fatalf("expected nil RepoSyncReady when no repo-sync is configured, got %v", *st.RepoSyncReady)
	}
}

func TestReconcileOrchestratorComponentStatus_RepoSyncSidecar(t *testing.T) {
	agent := orchestratorTestAgent("orch")
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: ServerDeploymentName(agent.Name) + "-abc", Namespace: "default", Labels: getServerLabels(agent.Name)},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: RepoSyncContainerName, Ready: true},
			},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(teamTestScheme(t)).WithObjects(pod).Build()
	r := &AgentReconciler{Client: cl}

	r.reconcileOrchestratorComponentStatus(context.Background(), agent, true)

	st := agent.Status.Orchestrator
	if st == nil || st.RepoSyncReady == nil {
		t.Fatalf("expected RepoSyncReady to be set, got %+v", st)
	}
	if !*st.RepoSyncReady {
		t.Fatal("expected repoSyncReady true")
	}
}

func TestApplyOrchestrator_LegacySessionPrefix(t *testing.T) {
	agent := orchestratorTestAgent("orch-legacy")
	agent.Spec.Orchestrator.Supervisor = &kubeadpv1alpha1.OrchestratorSupervisor{
		LegacySessionPrefix: "old-prefix",
	}
	dep := BuildServerDeployment(agent, agentConfig{}, defaultSystemConfig(), nil, nil, nil, nil, nil)
	applyOrchestrator(dep, agent, agentConfig{}, nil, "hash", "")

	env := dep.Spec.Template.Spec.Containers[0].Env
	val, ok := envValue(env, "CLAUDE_LEGACY_SESSION_PREFIX")
	if !ok || val != "old-prefix" {
		t.Fatalf("expected CLAUDE_LEGACY_SESSION_PREFIX=old-prefix, got ok=%v val=%q", ok, val)
	}
}

func TestApplyOrchestrator_LegacySessionPrefixUnset(t *testing.T) {
	agent := orchestratorTestAgent("orch-plain")
	dep := BuildServerDeployment(agent, agentConfig{}, defaultSystemConfig(), nil, nil, nil, nil, nil)
	applyOrchestrator(dep, agent, agentConfig{}, nil, "hash", "")

	env := dep.Spec.Template.Spec.Containers[0].Env
	if _, ok := envValue(env, "CLAUDE_LEGACY_SESSION_PREFIX"); ok {
		t.Fatal("expected CLAUDE_LEGACY_SESSION_PREFIX to be absent when unset")
	}
}

func TestReconcileOrchestratorComponentStatus_SkipsWorkers(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "w", Namespace: "default", UID: types.UID("uid-w")},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker},
	}
	cl := fake.NewClientBuilder().WithScheme(teamTestScheme(t)).Build()
	r := &AgentReconciler{Client: cl}

	r.reconcileOrchestratorComponentStatus(context.Background(), agent, true)

	if agent.Status.Orchestrator != nil {
		t.Fatalf("expected no orchestrator status for a worker, got %+v", agent.Status.Orchestrator)
	}
}
