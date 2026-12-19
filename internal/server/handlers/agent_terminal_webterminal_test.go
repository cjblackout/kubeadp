// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestAgentTerminalWebTerminalSwitch(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	disabled := false
	agentDisabled := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "term-off", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			WebTerminal: &kubeadpv1alpha1.WebTerminalConfig{Enabled: &disabled},
		},
	}
	agentEnabled := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "term-on", Namespace: "default"},
	}

	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agentDisabled, agentEnabled).Build()
	h := NewAgentTerminalHandler(k8sClient, k8sfake.NewSimpleClientset(), &rest.Config{})

	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/agents/{name}/terminal", h.ServeTerminal)

	t.Run("denied when webTerminal.enabled is false", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/agents/term-off/terminal", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("allowed past switch when webTerminal is unset", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/agents/term-on/terminal", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		// Proceeds past the webTerminal switch to pod resolution (400 because no pod exists in fake client).
		if rec.Code == http.StatusForbidden {
			t.Fatalf("expected request not to be forbidden when webTerminal is default on")
		}
	})
}
