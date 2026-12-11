// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestRotateGroupSecret_OncePerNonceAndMemberEffects(t *testing.T) {
	ctx := context.Background()
	orch := teamAgent("orch", kubeadpv1alpha1.AgentRoleOrchestrator, true)
	worker := teamAgent("worker", kubeadpv1alpha1.AgentRoleWorker, true)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kubeadp-group-team",
			Namespace: "default",
		},
		Data: map[string][]byte{
			KubeadpAPITokenKey:      []byte("initial-token"),
			KubeadpJobsetRootKeyKey: []byte("initial-jobset-key"),
		},
	}

	cl := fake.NewClientBuilder().WithScheme(teamTestScheme(t)).WithObjects(orch, worker, secret).Build()
	r := &AgentReconciler{Client: cl}

	// Baseline tokenEpoch for every member and baseline kubeadp-secret-hash.
	for _, a := range []*kubeadpv1alpha1.Agent{orch, worker} {
		if _, err := r.reconcileTeamStatus(ctx, a); err != nil {
			t.Fatalf("baseline reconcileTeamStatus(%s): %v", a.Name, err)
		}
	}
	orchEpoch1 := orch.Status.Team.TokenEpoch
	workerEpoch1 := worker.Status.Team.TokenEpoch
	hashBefore, err := r.kubeadpSecretHash(ctx, worker)
	if err != nil {
		t.Fatalf("baseline kubeadpSecretHash: %v", err)
	}
	if hashBefore == "" {
		t.Fatalf("expected non-empty baseline kubeadpSecretHash")
	}

	// Trigger token rotation on one member with a nonce.
	orch.Annotations = map[string]string{AnnotationRotateGroupToken: "nonce-1"}
	if err := r.rotateGroupSecret(ctx, orch, secret); err != nil {
		t.Fatalf("rotateGroupSecret(nonce-1): %v", err)
	}

	var updated corev1.Secret
	if err := cl.Get(ctx, client.ObjectKeyFromObject(secret), &updated); err != nil {
		t.Fatalf("get rotated secret: %v", err)
	}
	rotatedToken := string(updated.Data[KubeadpAPITokenKey])
	if rotatedToken == "" || rotatedToken == "initial-token" {
		t.Fatalf("expected api-token to be re-issued, got %q", rotatedToken)
	}
	if got := string(updated.Data[KubeadpJobsetRootKeyKey]); got != "initial-jobset-key" {
		t.Fatalf("expected jobset root key untouched, got %q", got)
	}
	if got := updated.Annotations[SecretAnnotationRotatedTokenNonce]; got != "nonce-1" {
		t.Fatalf("expected rotated-token-nonce=nonce-1, got %q", got)
	}

	// Repeated reconcile with the same nonce changes nothing.
	if err := r.rotateGroupSecret(ctx, orch, &updated); err != nil {
		t.Fatalf("repeated rotateGroupSecret(nonce-1): %v", err)
	}
	var afterRepeat corev1.Secret
	if err := cl.Get(ctx, client.ObjectKeyFromObject(secret), &afterRepeat); err != nil {
		t.Fatalf("get secret after repeat: %v", err)
	}
	if string(afterRepeat.Data[KubeadpAPITokenKey]) != rotatedToken {
		t.Fatalf("expected api-token unchanged on repeated reconcile")
	}

	// Every member's tokenEpoch changes, and a repeated reconcile changes nothing.
	for _, a := range []*kubeadpv1alpha1.Agent{orch, worker} {
		changed, err := r.reconcileTeamStatus(ctx, a)
		if err != nil {
			t.Fatalf("post-rotation reconcileTeamStatus(%s): %v", a.Name, err)
		}
		if !changed {
			t.Fatalf("expected team status change for %s after rotation", a.Name)
		}
		changedAgain, err := r.reconcileTeamStatus(ctx, a)
		if err != nil {
			t.Fatalf("repeat reconcileTeamStatus(%s): %v", a.Name, err)
		}
		if changedAgain {
			t.Fatalf("expected repeated reconcileTeamStatus(%s) to change nothing", a.Name)
		}
	}
	if orch.Status.Team.TokenEpoch == orchEpoch1 {
		t.Fatalf("expected orch tokenEpoch to change, stayed %q", orchEpoch1)
	}
	if worker.Status.Team.TokenEpoch == workerEpoch1 {
		t.Fatalf("expected worker tokenEpoch to change, stayed %q", workerEpoch1)
	}

	// Member server pod template hash annotation changes.
	hashAfter, err := r.kubeadpSecretHash(ctx, worker)
	if err != nil {
		t.Fatalf("post-rotation kubeadpSecretHash: %v", err)
	}
	if hashAfter == "" || hashAfter == hashBefore {
		t.Fatalf("expected %s to change from %q, got %q", KubeadpSecretHashAnnotationKey, hashBefore, hashAfter)
	}

	// Rotating the jobset root key requires its own annotation and runs once.
	worker.Annotations = map[string]string{AnnotationRotateGroupJobsetKey: JobsetKeyRotationValue}
	if err := r.rotateGroupSecret(ctx, worker, &afterRepeat); err != nil {
		t.Fatalf("rotateGroupSecret(jobset-key): %v", err)
	}
	var afterJobset corev1.Secret
	if err := cl.Get(ctx, client.ObjectKeyFromObject(secret), &afterJobset); err != nil {
		t.Fatalf("get secret after jobset rotation: %v", err)
	}
	rotatedJobsetKey := string(afterJobset.Data[KubeadpJobsetRootKeyKey])
	if rotatedJobsetKey == "" || rotatedJobsetKey == "initial-jobset-key" {
		t.Fatalf("expected jobset root key to be re-issued, got %q", rotatedJobsetKey)
	}
	if string(afterJobset.Data[KubeadpAPITokenKey]) != rotatedToken {
		t.Fatalf("expected api-token unchanged during jobset-key-only rotation")
	}
}
