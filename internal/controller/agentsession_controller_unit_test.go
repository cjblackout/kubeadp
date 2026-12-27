// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestAgentSessionReconcileRecordsSessionStopError(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadpv1alpha1: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/sessions/sess-1"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"sess-1","status":"running","paused":false}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sessions/sess-1/stop"):
			http.Error(w, `{"error":"supervisor refused stop"}`, http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orch-1",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: srv.URL,
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("orch-1"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token")},
	}
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sess-1",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef:  kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
			Suspended: true,
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{WorkDir: "/workspace/sessions/orch-1"},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, session).
		WithStatusSubresource(agent, session).
		Build()

	recorder := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: recorder,
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: session.Name, Namespace: session.Namespace},
	}); err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}

	var updated kubeadpv1alpha1.AgentSession
	if err := c.Get(context.Background(), types.NamespacedName{Name: session.Name, Namespace: session.Namespace}, &updated); err != nil {
		t.Fatalf("get session failed: %v", err)
	}
	cond := meta.FindStatusCondition(updated.Status.Conditions, SessionConditionSupervised)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "SessionStopFailed" {
		t.Fatalf("expected Supervised=False with reason SessionStopFailed, got %+v", cond)
	}
	select {
	case ev := <-recorder.Events:
		if !strings.Contains(ev, "SessionStopFailed") {
			t.Errorf("expected SessionStopFailed warning event, got %q", ev)
		}
	default:
		t.Error("expected a Warning event to be recorded")
	}
}

func TestAgentSessionReconcileRejectsProjectNotAttached(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadpv1alpha1: %v", err)
	}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "sess-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
			Project:  "other",
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, session).
		WithStatusSubresource(agent, session).
		Build()

	r := &AgentSessionReconciler{Client: c, Scheme: scheme}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: session.Name, Namespace: session.Namespace},
	}); err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}

	var updated kubeadpv1alpha1.AgentSession
	if err := c.Get(context.Background(), types.NamespacedName{Name: session.Name, Namespace: session.Namespace}, &updated); err != nil {
		t.Fatalf("get session failed: %v", err)
	}
	cond := meta.FindStatusCondition(updated.Status.Conditions, SessionConditionConfigValid)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "InvalidProject" {
		t.Fatalf("expected ConfigValid=False with reason InvalidProject, got %+v", cond)
	}
	if !strings.Contains(cond.Message, "Project other is not attached to Agent orch-1") {
		t.Fatalf("unexpected message: %q", cond.Message)
	}
}
