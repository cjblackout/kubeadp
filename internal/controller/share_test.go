// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestGenerateShareToken(t *testing.T) {
	token1, err := generateShareToken()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if token1 == "" {
		t.Fatal("expected non-empty token")
	}
	// base64url of 32 bytes = 43 characters (no padding with RawURLEncoding)
	if len(token1) != 43 {
		t.Errorf("expected token length 43, got %d", len(token1))
	}

	// Ensure uniqueness
	token2, err := generateShareToken()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if token1 == token2 {
		t.Error("expected unique tokens, got duplicates")
	}
}

func TestShareSecretName(t *testing.T) {
	tests := []struct {
		agentName string
		expected  string
	}{
		{"my-agent", "my-agent-share"},
		{"dev", "dev-share"},
	}
	for _, tt := range tests {
		got := ShareSecretName(tt.agentName)
		if got != tt.expected {
			t.Errorf("ShareSecretName(%q) = %q, want %q", tt.agentName, got, tt.expected)
		}
	}
}

func shareControllerTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = corev1.AddToScheme(s)
	_ = kubeadpv1alpha1.AddToScheme(s)
	return s
}

func TestReconcileShareReplacesLegacyAgentSecret(t *testing.T) {
	scheme := shareControllerTestScheme()
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "my-name", Namespace: "default", UID: "sess-uid-1"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			Share: &kubeadpv1alpha1.ShareConfig{Enabled: true},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
	}
	legacy := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "my-name-share",
			Namespace: "default",
			Labels:    map[string]string{LabelShareToken: "true"},
			Annotations: map[string]string{
				legacyShareAgentNameAnnotation: "my-name",
				"kubeadp.io/agent-namespace":   "default",
			},
		},
		Data: map[string][]byte{ShareTokenKey: []byte("old-agent-token")},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(session, legacy).Build()
	r := &AgentSessionReconciler{Client: c, Scheme: scheme}

	if err := r.reconcileShare(context.Background(), session); err != nil {
		t.Fatalf("reconcileShare: %v", err)
	}

	var got corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "my-name-share"}, &got); err != nil {
		t.Fatalf("get replacement share secret: %v", err)
	}
	if !metav1.IsControlledBy(&got, session) {
		t.Errorf("expected replacement secret to be controlled by session")
	}
	if got.Annotations[AnnotationShareSessionName] != "my-name" {
		t.Errorf("session-name annotation = %q, want my-name", got.Annotations[AnnotationShareSessionName])
	}
	if string(got.Data[ShareTokenKey]) == "old-agent-token" {
		t.Errorf("expected old agent token to be replaced")
	}
}

func TestSessionThatIsNotRunningHasAShareLink(t *testing.T) {
	scheme := shareControllerTestScheme()
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "waiting", Namespace: "default", UID: "sess-uid-1"},
		Spec:       kubeadpv1alpha1.AgentSessionSpec{Share: &kubeadpv1alpha1.ShareConfig{Enabled: true}},
		Status:     kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhasePending},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(session).WithStatusSubresource(session).Build()
	r := &AgentSessionReconciler{Client: c, Scheme: scheme}
	if err := r.writeStatus(context.Background(), session, nil); err != nil {
		t.Fatalf("writeStatus: %v", err)
	}
	var got corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "waiting-share"}, &got); err != nil {
		t.Fatalf("a session that waits has a share link: %v", err)
	}
	if session.Status.Share == nil || session.Status.Share.Active {
		t.Errorf("share status = %+v, want an inactive link", session.Status.Share)
	}
}

func TestReconcileShareReportsConflictOnForeignSecret(t *testing.T) {
	scheme := shareControllerTestScheme()
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "my-name", Namespace: "default", UID: "sess-uid-1"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			Share: &kubeadpv1alpha1.ShareConfig{Enabled: true},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{Phase: kubeadpv1alpha1.AgentSessionPhaseRunning},
	}
	foreign := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "my-name-share", Namespace: "default"},
		Data:       map[string][]byte{"key": []byte("user-data")},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(session, foreign).Build()
	r := &AgentSessionReconciler{Client: c, Scheme: scheme}

	if err := r.reconcileShare(context.Background(), session); err != nil {
		t.Fatalf("reconcileShare: %v", err)
	}

	var got corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "my-name-share"}, &got); err != nil {
		t.Fatalf("foreign secret must not be deleted: %v", err)
	}
	cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionShareReady)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "SecretConflict" {
		t.Fatalf("expected ShareReady=False/SecretConflict, got %+v", cond)
	}
	if !strings.Contains(cond.Message, "my-name-share") {
		t.Errorf("expected conflict message to name secret, got %q", cond.Message)
	}
}

func TestCleanupLegacyAgentShareSecret(t *testing.T) {
	scheme := shareControllerTestScheme()
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "old-ag", Namespace: "default"}}
	legacy := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "old-ag-share",
			Namespace:   "default",
			Labels:      map[string]string{LabelShareToken: "true"},
			Annotations: map[string]string{legacyShareAgentNameAnnotation: "old-ag"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, legacy).Build()

	if err := cleanupLegacyAgentShareSecret(context.Background(), c, agent); err != nil {
		t.Fatalf("cleanupLegacyAgentShareSecret: %v", err)
	}
	var got corev1.Secret
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "old-ag-share"}, &got); !apierrors.IsNotFound(err) {
		t.Fatalf("expected legacy secret deleted, got err=%v", err)
	}

	// Foreign secret without our label/annotation must stay untouched.
	foreign := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "old-ag-share", Namespace: "default"},
	}
	c2 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, foreign).Build()
	if err := cleanupLegacyAgentShareSecret(context.Background(), c2, agent); err != nil {
		t.Fatalf("cleanupLegacyAgentShareSecret(foreign): %v", err)
	}
	if err := c2.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "old-ag-share"}, &got); err != nil {
		t.Fatalf("expected foreign secret kept, got err=%v", err)
	}
}
