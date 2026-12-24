// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func newSecretTestReconciler(t *testing.T, objs ...client.Object) *AgentReconciler {
	t.Helper()
	scheme := newTestAgentReconcilerScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	return &AgentReconciler{Client: c, Scheme: scheme}
}

// TestReconcileKubeadpSecretCreatesPerAgentSecret confirms that an existing
// Agent gets its own "<agent>-kubeadp" Secret with an api-token on reconcile,
// without touching any existing Secret. This is the upgrade path for Agents
// that predate the per-Agent token model. It must be safe on a restart: a
// second call is a no-op that keeps the existing Secret.
func TestReconcileKubeadpSecretCreatesPerAgentSecret(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "u-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	r := newSecretTestReconciler(t, agent)
	ctx := context.Background()

	if err := r.reconcileKubeadpSecret(ctx, agent); err != nil {
		t.Fatalf("reconcileKubeadpSecret: %v", err)
	}
	var secret corev1.Secret
	if err := r.Get(ctx, types.NamespacedName{Namespace: "default", Name: KubeadpSecretNameFor(agent)}, &secret); err != nil {
		t.Fatalf("per-Agent kubeadp Secret not created: %v", err)
	}
	if _, ok := secret.Data[KubeadpAPITokenKey]; !ok || len(secret.Data[KubeadpAPITokenKey]) == 0 {
		t.Fatalf("per-Agent kubeadp Secret must hold %q", KubeadpAPITokenKey)
	}

	// Restart mid-way: running it again must not overwrite the existing Secret.
	firstToken := string(secret.Data[KubeadpAPITokenKey])
	if err := r.reconcileKubeadpSecret(ctx, agent); err != nil {
		t.Fatalf("reconcileKubeadpSecret (2nd): %v", err)
	}
	if err := r.Get(ctx, types.NamespacedName{Namespace: "default", Name: KubeadpSecretNameFor(agent)}, &secret); err != nil {
		t.Fatalf("per-Agent secret gone after restart: %v", err)
	}
	if string(secret.Data[KubeadpAPITokenKey]) != firstToken {
		t.Fatalf("restart must not rotate the api-token")
	}
}

// TestUpgradeDeletesLeftoverGroupSecret confirms that the old team-shared
// "kubeadp-group-<team>" Secret (which carries the marker the old peerGroup-based
// release set on it) is removed once no Deployment of the namespace refers to it
// any more, even while another Agent of the same team still exists. Safe on a
// restart: a missing Secret is a no-op.
func TestUpgradeDeletesLeftoverGroupSecret(t *testing.T) {
	a1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "t"}, WorkspaceDir: "/workspace"},
	}
	// a second Agent of the same team, so the leftover is not removed just
	// because the team has a single member.
	b1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "b1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "t"}, WorkspaceDir: "/workspace"},
	}
	leftover := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kubeadp-group-t",
			Namespace: "default",
			// marker the old release set (peer-group label)
			Labels: map[string]string{legacyPeerGroupLabel: "t"},
		},
		Data: map[string][]byte{KubeadpAPITokenKey: []byte("old"), "jobset-root-key": []byte("old-root")},
	}
	r := newSecretTestReconciler(t, a1, b1, leftover)
	ctx := context.Background()

	if err := r.reconcileKubeadpSecret(ctx, a1); err != nil {
		t.Fatalf("reconcileKubeadpSecret: %v", err)
	}
	if err := r.Get(ctx, types.NamespacedName{Namespace: "default", Name: "kubeadp-group-t"}, &corev1.Secret{}); err == nil || !apierrors.IsNotFound(err) {
		t.Fatalf("leftover group Secret should be deleted, err=%v", err)
	}
	// A missing Secret is a no-op (restart-safe) and the per-Agent Secret exists.
	if err := r.reconcileKubeadpSecret(ctx, a1); err != nil {
		t.Fatalf("reconcileKubeadpSecret (2nd): %v", err)
	}
}

// TestUpgradeKeepsLeftoverGroupSecretWhileDeploymentReferencesIt confirms a team
// of two Agents: the leftover group Secret is kept while one Deployment still
// refers to it (its pod is the old release), and deleted only after both
// Deployments are new (no reference remains).
func TestUpgradeKeepsLeftoverGroupSecretWhileDeploymentReferencesIt(t *testing.T) {
	a1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "t"}, WorkspaceDir: "/workspace"},
	}
	b1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "b1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "t"}, WorkspaceDir: "/workspace"},
	}
	leftover := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kubeadp-group-t",
			Namespace: "default",
			Labels:    map[string]string{legacyPeerGroupLabel: "t"},
		},
		Data: map[string][]byte{KubeadpAPITokenKey: []byte("old")},
	}
	// old release: a Deployment (of a1) whose pod template mounts the group Secret
	// via envFrom. b1's Deployment is already new (no reference).
	depOld := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name: "server",
						EnvFrom: []corev1.EnvFromSource{{
							SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "kubeadp-group-t"}},
						}},
					}},
				},
			},
		},
	}
	depNew := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "b1", Namespace: "default"},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "server"}}},
			},
		},
	}
	r := newSecretTestReconciler(t, a1, b1, leftover, depOld, depNew)
	ctx := context.Background()

	if err := r.reconcileKubeadpSecret(ctx, a1); err != nil {
		t.Fatalf("reconcileKubeadpSecret: %v", err)
	}
	if err := r.Get(ctx, types.NamespacedName{Namespace: "default", Name: "kubeadp-group-t"}, &corev1.Secret{}); err != nil {
		t.Fatalf("group Secret must be kept while a Deployment still references it: %v", err)
	}

	// Both Deployments are new now: a1's Deployment stops referencing the Secret.
	depOld.Spec.Template.Spec.Containers[0].EnvFrom = nil
	if err := r.Update(ctx, depOld); err != nil {
		t.Fatalf("update Deployment: %v", err)
	}
	if err := r.cleanupLeftoverGroupSecret(ctx, a1, "kubeadp-group-t"); err != nil {
		t.Fatalf("cleanupLeftoverGroupSecret: %v", err)
	}
	if err := r.Get(ctx, types.NamespacedName{Namespace: "default", Name: "kubeadp-group-t"}, &corev1.Secret{}); err == nil || !apierrors.IsNotFound(err) {
		t.Fatalf("group Secret should be deleted after both Deployments are new, err=%v", err)
	}
}

// TestUpgradeKeepsUserSecretNamedLikeGroupSecret confirms that a user Secret that
// merely carries the name "kubeadp-group-<team>" but none of the markers the old
// release set (no peer-group label, no owner reference to an Agent) is never
// deleted, even when nothing references it.
func TestUpgradeKeepsUserSecretNamedLikeGroupSecret(t *testing.T) {
	a1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "t"}, WorkspaceDir: "/workspace"},
	}
	userSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-t", Namespace: "default"},
		Data:       map[string][]byte{"my-key": []byte("user-value")},
	}
	r := newSecretTestReconciler(t, a1, userSecret)
	ctx := context.Background()

	if err := r.reconcileKubeadpSecret(ctx, a1); err != nil {
		t.Fatalf("reconcileKubeadpSecret: %v", err)
	}
	var got corev1.Secret
	if err := r.Get(ctx, types.NamespacedName{Namespace: "default", Name: "kubeadp-group-t"}, &got); err != nil {
		t.Fatalf("user Secret must be kept, err=%v", err)
	}
	if _, ok := got.Data["my-key"]; !ok {
		t.Fatalf("user Secret content must be untouched")
	}
}
