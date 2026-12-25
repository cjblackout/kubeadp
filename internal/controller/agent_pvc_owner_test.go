// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func agentPVCTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("add corev1 to scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add kubeadp to scheme: %v", err)
	}
	return s
}

func TestReconcilePVCCreatesWithOwnerOnDeletePolicy(t *testing.T) {
	scheme := agentPVCTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyDelete}
	if err := r.reconcilePVC(context.Background(), agent, persistence, "session", true); err != nil {
		t.Fatalf("reconcilePVC: %v", err)
	}

	var pvc corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &pvc); err != nil {
		t.Fatalf("expected PVC created: %v", err)
	}
	if len(pvc.OwnerReferences) != 1 || pvc.OwnerReferences[0].Name != "a" || pvc.OwnerReferences[0].Controller == nil || !*pvc.OwnerReferences[0].Controller {
		t.Fatalf("expected controller owner reference to agent, got %+v", pvc.OwnerReferences)
	}
}

func TestReconcilePVCCreatesWithoutOwnerOnRetainPolicy(t *testing.T) {
	scheme := agentPVCTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyRetain}
	if err := r.reconcilePVC(context.Background(), agent, persistence, "session", true); err != nil {
		t.Fatalf("reconcilePVC: %v", err)
	}

	var pvc corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &pvc); err != nil {
		t.Fatalf("expected PVC created: %v", err)
	}
	if len(pvc.OwnerReferences) != 0 {
		t.Fatalf("expected no owner reference under retain policy, got %+v", pvc.OwnerReferences)
	}
}

func TestReconcilePVCRemovesOwnerOnRetainPolicy(t *testing.T) {
	scheme := agentPVCTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("uid")},
	}
	existing := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerSessionPVCName("a"),
			Namespace: "ns",
			Labels:    getServerLabels("a"),
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: kubeadpv1alpha1.GroupVersion.String(),
				Kind:       "Agent",
				Name:       "a",
				UID:        types.UID("uid"),
				Controller: ptrTrue(),
			}},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyRetain}
	if err := r.reconcilePVC(context.Background(), agent, persistence, "session", true); err != nil {
		t.Fatalf("reconcilePVC: %v", err)
	}

	var pvc corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &pvc); err != nil {
		t.Fatalf("expected PVC: %v", err)
	}
	if len(pvc.OwnerReferences) != 0 {
		t.Fatalf("expected owner reference removed under retain policy, got %+v", pvc.OwnerReferences)
	}
}

func TestReconcilePVCRepairsMissingOwnerOnDeletePolicy(t *testing.T) {
	scheme := agentPVCTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("agent-uid")},
	}
	existing := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerSessionPVCName("a"),
			Namespace: "ns",
			Labels:    getServerLabels("a"),
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(existing).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyDelete}
	if err := r.reconcilePVC(context.Background(), agent, persistence, "session", true); err != nil {
		t.Fatalf("reconcilePVC: %v", err)
	}

	var pvc corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &pvc); err != nil {
		t.Fatalf("expected PVC: %v", err)
	}
	if len(pvc.OwnerReferences) != 1 || pvc.OwnerReferences[0].Name != "a" || pvc.OwnerReferences[0].Controller == nil || !*pvc.OwnerReferences[0].Controller {
		t.Fatalf("expected repaired controller owner reference, got %+v", pvc.OwnerReferences)
	}
}

// TestReconcilePVCDoesNotTouchOtherAgentsClaims verifies that a claim without this
// Agent's labels is never modified.
func TestReconcilePVCDoesNotTouchOtherAgentsClaims(t *testing.T) {
	scheme := agentPVCTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("agent-uid")},
	}
	other := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "not-this-agent",
			Namespace: "ns",
			Labels:    getServerLabels("other-agent"),
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(other).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	// The desired PVC has this Agent's name; existing lookup misses; a new PVC is
	// created (named after this Agent). The unrelated claim must remain untouched.
	persistence := &kubeadpv1alpha1.PersistenceConfig{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyDelete}
	if err := r.reconcilePVC(context.Background(), agent, persistence, "session", true); err != nil {
		t.Fatalf("reconcilePVC: %v", err)
	}

	var untouched corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "not-this-agent"}, &untouched); err != nil {
		t.Fatalf("expected unrelated claim to remain: %v", err)
	}
	if len(untouched.OwnerReferences) != 0 {
		t.Fatalf("expected unrelated claim owner refs untouched, got %+v", untouched.OwnerReferences)
	}
}

func TestReconcilePVCMixedPerVolumePolicies(t *testing.T) {
	scheme := agentPVCTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns", UID: types.UID("agent-uid")},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &AgentReconciler{Client: cl, Scheme: scheme}

	persistence := &kubeadpv1alpha1.PersistenceConfig{
		Sessions:  &kubeadpv1alpha1.VolumePersistence{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyDelete},
		Workspace: &kubeadpv1alpha1.VolumePersistence{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyRetain},
	}
	if err := r.reconcilePVC(context.Background(), agent, persistence, "session", true); err != nil {
		t.Fatalf("reconcilePVC session: %v", err)
	}
	if err := r.reconcilePVC(context.Background(), agent, persistence, "workspace", true); err != nil {
		t.Fatalf("reconcilePVC workspace: %v", err)
	}

	var sessionPVC corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerSessionPVCName("a")}, &sessionPVC); err != nil {
		t.Fatalf("get session PVC: %v", err)
	}
	if len(sessionPVC.OwnerReferences) != 1 || sessionPVC.OwnerReferences[0].Name != "a" {
		t.Fatalf("expected controller owner ref on session PVC, got %+v", sessionPVC.OwnerReferences)
	}

	var workspacePVC corev1.PersistentVolumeClaim
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: ServerWorkspacePVCName("a")}, &workspacePVC); err != nil {
		t.Fatalf("get workspace PVC: %v", err)
	}
	if len(workspacePVC.OwnerReferences) != 0 {
		t.Fatalf("expected no owner ref on retained workspace PVC, got %+v", workspacePVC.OwnerReferences)
	}
}

func ptrTrue() *bool {
	b := true
	return &b
}
