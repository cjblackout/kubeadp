// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"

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
// "kubeadp-group-<team>" Secret is removed once the last Agent of the team is
// reconciled, and left in place while another Agent of the same team still
// exists. Safe on a restart: a missing Secret is a no-op.
func TestUpgradeDeletesLeftoverGroupSecret(t *testing.T) {
	a1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "t"}, WorkspaceDir: "/workspace"},
	}
	leftover := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-t", Namespace: "default"},
		Data:       map[string][]byte{"api-token": []byte("old")},
	}
	r := newSecretTestReconciler(t, a1, leftover)
	ctx := context.Background()

	if err := r.reconcileKubeadpSecret(ctx, a1); err != nil {
		t.Fatalf("reconcileKubeadpSecret: %v", err)
	}
	if err := r.Get(ctx, types.NamespacedName{Namespace: "default", Name: "kubeadp-group-t"}, &corev1.Secret{}); err == nil || !apierrors.IsNotFound(err) {
		t.Fatalf("leftover group Secret should be deleted, err=%v", err)
	}
	// A missing Secret is a no-op (restart-safe).
	if err := r.reconcileKubeadpSecret(ctx, a1); err != nil {
		t.Fatalf("reconcileKubeadpSecret (2nd): %v", err)
	}
}

// TestUpgradeKeepsLeftoverGroupSecretWithStillActiveMember confirms the group
// Secret stays while another Agent of the same team exists.
func TestUpgradeKeepsLeftoverGroupSecretWithStillActiveMember(t *testing.T) {
	a1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "t"}, WorkspaceDir: "/workspace"},
	}
	b1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "b1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: &kubeadpv1alpha1.TeamReference{Name: "t"}, WorkspaceDir: "/workspace"},
	}
	leftover := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-t", Namespace: "default"},
		Data:       map[string][]byte{"api-token": []byte("old")},
	}
	r := newSecretTestReconciler(t, a1, b1, leftover)
	ctx := context.Background()

	if err := r.reconcileKubeadpSecret(ctx, a1); err != nil {
		t.Fatalf("reconcileKubeadpSecret: %v", err)
	}
	var got corev1.Secret
	if err := r.Get(ctx, client.ObjectKey{Namespace: "default", Name: "kubeadp-group-t"}, &got); err != nil {
		t.Fatalf("group Secret should stay while another member exists: %v", err)
	}
}
