// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func newTestAgentReconcilerScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("add appsv1: %v", err)
	}
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatalf("add rbacv1: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadpv1alpha1: %v", err)
	}
	return scheme
}

func TestReconcileDeploymentPreservesRestartAnnotationWorker(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
		WithStatusSubresource(agent).
		Build()

	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}

	ctx := context.Background()
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "worker-agent"}}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	var dep appsv1.Deployment
	depKey := types.NamespacedName{Namespace: "default", Name: ServerDeploymentName("worker-agent")}
	if err := c.Get(ctx, depKey, &dep); err != nil {
		t.Fatalf("get deployment: %v", err)
	}

	const restartKey = "kubectl.kubernetes.io/restartedAt"
	const restartVal = "2026-12-05T16:00:00Z"
	if dep.Spec.Template.Annotations == nil {
		dep.Spec.Template.Annotations = map[string]string{}
	}
	dep.Spec.Template.Annotations[restartKey] = restartVal
	if err := c.Update(ctx, &dep); err != nil {
		t.Fatalf("update deployment with restart annotation: %v", err)
	}

	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}

	if err := c.Get(ctx, depKey, &dep); err != nil {
		t.Fatalf("get deployment after second reconcile: %v", err)
	}
	if got := dep.Spec.Template.Annotations[restartKey]; got != restartVal {
		t.Fatalf("expected %s=%q to survive reconcile, got %q", restartKey, restartVal, got)
	}
}

func TestReconcileDeploymentPreservesRestartAnnotationOrchestratorAndDropsRemovedManagedAnnotation(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	insCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orch-ins",
			Namespace: "default",
		},
		Data: map[string]string{
			"global.md": "initial instructions",
		},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orch-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			WorkspaceDir: "/workspace",
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Instructions: &kubeadpv1alpha1.OrchestratorInstructions{
					Global: &corev1.ConfigMapKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "orch-ins"},
						Key:                  "global.md",
					},
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, insCM, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
		WithStatusSubresource(agent).
		Build()

	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}

	ctx := context.Background()
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "orch-agent"}}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	var dep appsv1.Deployment
	depKey := types.NamespacedName{Namespace: "default", Name: ServerDeploymentName("orch-agent")}
	if err := c.Get(ctx, depKey, &dep); err != nil {
		t.Fatalf("get deployment: %v", err)
	}

	if dep.Spec.Template.Annotations[OrchestratorConfigHashAnnotationKey] == "" {
		t.Fatalf("expected %s to be set", OrchestratorConfigHashAnnotationKey)
	}
	if dep.Spec.Template.Annotations[InstructionsHashAnnotationKey] == "" {
		t.Fatalf("expected %s to be set", InstructionsHashAnnotationKey)
	}

	const restartKey = "kubectl.kubernetes.io/restartedAt"
	const restartVal = "2026-12-05T16:00:00Z"
	dep.Spec.Template.Annotations[restartKey] = restartVal
	if err := c.Update(ctx, &dep); err != nil {
		t.Fatalf("update deployment with restart annotation: %v", err)
	}

	// Remove instructions so InstructionsHashAnnotationKey is no longer desired.
	if err := c.Get(ctx, req.NamespacedName, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.Orchestrator.Instructions = nil
	if err := c.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}

	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}

	if err := c.Get(ctx, depKey, &dep); err != nil {
		t.Fatalf("get deployment after second reconcile: %v", err)
	}
	if got := dep.Spec.Template.Annotations[restartKey]; got != restartVal {
		t.Fatalf("expected %s=%q to survive reconcile, got %q", restartKey, restartVal, got)
	}
	if dep.Spec.Template.Annotations[OrchestratorConfigHashAnnotationKey] == "" {
		t.Fatalf("expected %s to remain set", OrchestratorConfigHashAnnotationKey)
	}
	if _, exists := dep.Spec.Template.Annotations[InstructionsHashAnnotationKey]; exists {
		t.Fatalf("expected %s to be removed when instructions are cleared", InstructionsHashAnnotationKey)
	}
}

func TestReconcileWorkerInstructionsAnnotationAndMount(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	insCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "global-ins",
			Namespace: "default",
		},
		Data: map[string]string{
			"instructions.md": "always be polite",
		},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-ins-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			WorkspaceDir: "/workspace",
			Instructions: &kubeadpv1alpha1.OrchestratorInstructions{
				Global: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "global-ins"},
					Key:                  "instructions.md",
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, insCM, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
		WithStatusSubresource(agent).
		Build()

	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}

	ctx := context.Background()
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "worker-ins-agent"}}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	var dep appsv1.Deployment
	depKey := types.NamespacedName{Namespace: "default", Name: ServerDeploymentName("worker-ins-agent")}
	if err := c.Get(ctx, depKey, &dep); err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	if dep.Spec.Template.Annotations[InstructionsHashAnnotationKey] == "" {
		t.Fatalf("expected %s to be set", InstructionsHashAnnotationKey)
	}

	// The global instruction ConfigMap is projected read-only at the worker's
	// instruction path.
	var mount *corev1.VolumeMount
	for i := range dep.Spec.Template.Spec.Containers[0].VolumeMounts {
		vm := &dep.Spec.Template.Spec.Containers[0].VolumeMounts[i]
		if vm.Name == instructionsVolume && vm.MountPath == InstructionsMountPath && vm.ReadOnly {
			mount = vm
		}
	}
	if mount == nil {
		t.Fatalf("expected read-only instructions mount at %s: %+v", InstructionsMountPath, dep.Spec.Template.Spec.Containers[0].VolumeMounts)
	}
	var vol *corev1.Volume
	for i := range dep.Spec.Template.Spec.Volumes {
		v := &dep.Spec.Template.Spec.Volumes[i]
		if v.Name == instructionsVolume && v.Projected != nil {
			vol = v
		}
	}
	if vol == nil || vol.Projected.Sources[0].ConfigMap == nil || vol.Projected.Sources[0].ConfigMap.Name != "global-ins" {
		t.Fatalf("expected projected instructions volume from global-ins: %+v", vol)
	}

	// Clearing spec.instructions drops the managed annotation and the mount.
	if err := c.Get(ctx, req.NamespacedName, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.Instructions = nil
	if err := c.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if err := c.Get(ctx, depKey, &dep); err != nil {
		t.Fatalf("get deployment after second reconcile: %v", err)
	}
	if _, exists := dep.Spec.Template.Annotations[InstructionsHashAnnotationKey]; exists {
		t.Fatalf("expected %s to be removed when instructions are cleared", InstructionsHashAnnotationKey)
	}
	for i := range dep.Spec.Template.Spec.Containers[0].VolumeMounts {
		if dep.Spec.Template.Spec.Containers[0].VolumeMounts[i].Name == instructionsVolume {
			t.Fatalf("expected instructions mount to be removed")
		}
	}
}

func TestReconcileDeploymentDropsRemovedPodSpecAnnotation(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "podspec-ann-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
			PodSpec: &kubeadpv1alpha1.AgentPodSpec{
				Annotations: map[string]string{
					"example.com/custom": "v1",
				},
			},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
		WithStatusSubresource(agent).
		Build()

	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}

	ctx := context.Background()
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "podspec-ann-agent"}}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	var dep appsv1.Deployment
	depKey := types.NamespacedName{Namespace: "default", Name: ServerDeploymentName("podspec-ann-agent")}
	if err := c.Get(ctx, depKey, &dep); err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	if got := dep.Spec.Template.Annotations["example.com/custom"]; got != "v1" {
		t.Fatalf("expected example.com/custom=v1, got %q", got)
	}

	if err := c.Get(ctx, req.NamespacedName, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.PodSpec.Annotations = nil
	if err := c.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}

	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}

	if err := c.Get(ctx, depKey, &dep); err != nil {
		t.Fatalf("get deployment after second reconcile: %v", err)
	}
	if _, exists := dep.Spec.Template.Annotations["example.com/custom"]; exists {
		t.Fatalf("expected removed podSpec annotation example.com/custom to be dropped from Deployment")
	}
}
