// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakekubeadp "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestAgentWorkerHandler(t *testing.T) {
	fw := fakekubeadp.New("token-xyz")
	defer fw.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:   fw.URL(),
			Ready: true,
		},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      controller.KubeadpSecretName("test-agent"),
			Namespace: "default",
		},
		Data: map[string][]byte{
			controller.KubeadpAPITokenKey: []byte("token-xyz"),
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret).Build()
	h := NewAgentWorkerHandler(cl, "cluster.local")

	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/agents/{name}/worker/info", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/info"))
	r.Get("/namespaces/{namespace}/agents/{name}/worker/capabilities", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities"))
	r.Get("/namespaces/{namespace}/agents/{name}/worker/models", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/models"))
	r.Get("/namespaces/{namespace}/agents/{name}/worker/quota", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/quota"))
	r.Get("/namespaces/{namespace}/agents/{name}/worker/projects", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/projects"))
	r.Get("/namespaces/{namespace}/agents/{name}/worker/auth/status", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status"))
	r.Post("/namespaces/{namespace}/agents/{name}/worker/gc", h.GC)
	r.Post("/namespaces/{namespace}/agents/{name}/worker/init", h.Init)
	r.Post("/namespaces/{namespace}/agents/{name}/worker/jobs/repair", h.ProxyHandler("POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair"))

	// 1. Info
	req := httptest.NewRequest(http.MethodGet, "/namespaces/default/agents/test-agent/worker/info", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 from worker info, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Capabilities
	reqCaps := httptest.NewRequest(http.MethodGet, "/namespaces/default/agents/test-agent/worker/capabilities", nil)
	wCaps := httptest.NewRecorder()
	r.ServeHTTP(wCaps, reqCaps)
	if wCaps.Code != http.StatusOK {
		t.Fatalf("expected 200 from worker capabilities, got %d: %s", wCaps.Code, wCaps.Body.String())
	}

	// 3. Models
	reqModels := httptest.NewRequest(http.MethodGet, "/namespaces/default/agents/test-agent/worker/models", nil)
	wModels := httptest.NewRecorder()
	r.ServeHTTP(wModels, reqModels)
	if wModels.Code != http.StatusOK {
		t.Fatalf("expected 200 from worker models, got %d: %s", wModels.Code, wModels.Body.String())
	}

	// 5. GC
	reqGC := httptest.NewRequest(http.MethodPost, "/namespaces/default/agents/test-agent/worker/gc", strings.NewReader(`{}`))
	wGC := httptest.NewRecorder()
	r.ServeHTTP(wGC, reqGC)
	if wGC.Code != http.StatusOK {
		t.Fatalf("expected 200 from worker gc, got %d: %s", wGC.Code, wGC.Body.String())
	}
}

func TestAgentWorkerHandlerMissingAgentIs404(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	h := NewAgentWorkerHandler(cl, "cluster.local")

	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/agents/{name}/worker/info", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/info"))
	r.Get("/namespaces/{namespace}/agents/{name}/worker/projects", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/projects"))

	// A missing Agent is a 404, not a 502: the resolution failed on the
	// server's own API, there is no upstream to blame.
	for _, path := range []string{
		"/namespaces/default/agents/ghost/worker/info",
		"/namespaces/default/agents/ghost/worker/projects",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: expected 404 for missing agent, got %d: %s", path, w.Code, w.Body.String())
		}
	}
}

func TestAgentWorkerHandlerAuthRoutes(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	h := NewAgentWorkerHandler(cl, "cluster.local")

	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/agents/{name}/worker/auth/methods", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods"))
	r.Put("/namespaces/{namespace}/agents/{name}/worker/auth/credentials", h.AuthSetCredentials)
	r.Delete("/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}", h.AuthDeleteCredentials)

	// Missing api_key -> 400 before touching cluster.
	reqBad := httptest.NewRequest(http.MethodPut, "/namespaces/default/agents/a1/worker/auth/credentials", strings.NewReader(`{"provider":"anthropic"}`))
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing api_key, got %d: %s", wBad.Code, wBad.Body.String())
	}

	// Missing agent -> 404 on methods and delete.
	reqMethods := httptest.NewRequest(http.MethodGet, "/namespaces/default/agents/ghost/worker/auth/methods", nil)
	wMethods := httptest.NewRecorder()
	r.ServeHTTP(wMethods, reqMethods)
	if wMethods.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing agent on methods, got %d: %s", wMethods.Code, wMethods.Body.String())
	}

	reqDel := httptest.NewRequest(http.MethodDelete, "/namespaces/default/agents/ghost/worker/auth/credentials/anthropic", nil)
	wDel := httptest.NewRecorder()
	r.ServeHTTP(wDel, reqDel)
	if wDel.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing agent on delete, got %d: %s", wDel.Code, wDel.Body.String())
	}
}

func TestQuotaV2MarksStaleSnapshots(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	now := metav1.NewTime(time.Now())
	future := metav1.NewTime(time.Now().Add(3 * time.Hour))
	past := metav1.NewTime(time.Now().Add(-48 * time.Hour))
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Quota: &kubeadpv1alpha1.QuotaConfig{
				Provider: &kubeadpv1alpha1.QuotaProvider{Enforcement: kubeadpv1alpha1.QuotaEnforcementWarn},
			},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Quota: &kubeadpv1alpha1.QuotaStatus{
				FetchedAt: &now,
				Snapshots: []kubeadpv1alpha1.QuotaSnapshotStatus{{
					Engine:    "opencode",
					FetchedAt: now,
					Windows: []kubeadpv1alpha1.QuotaWindowStatus{
						{Name: kubeadpv1alpha1.QuotaWindowFiveHour, Group: "g", RemainingPercent: 60, ResetsAt: &future},
						{Name: kubeadpv1alpha1.QuotaWindowWeekly, Group: "g", RemainingPercent: 27, ResetsAt: &past},
					},
				}},
			},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent).Build()
	h := NewAgentWorkerHandler(cl, "cluster.local")
	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/agents/{name}/quota", h.QuotaV2)

	req := httptest.NewRequest(http.MethodGet, "/namespaces/default/agents/test-agent/quota", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 from quota view, got %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		Snapshots []kubeadp.QuotaSnapshot `json:"snapshots"`
		Decision  *kubeadp.QuotaDecision  `json:"decision"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Snapshots) != 1 || len(resp.Snapshots[0].Windows) != 2 {
		t.Fatalf("expected one snapshot with two windows, got %s", w.Body.String())
	}
	if resp.Snapshots[0].Windows[0].Stale {
		t.Fatalf("live window must not be stale: %+v", resp.Snapshots[0].Windows[0])
	}
	if !resp.Snapshots[0].Windows[1].Stale {
		t.Fatalf("window past its reset must be marked stale in the REST answer: %+v", resp.Snapshots[0].Windows[1])
	}
	if resp.Decision == nil || !resp.Decision.Stale {
		t.Fatalf("expected the decision to be marked stale for an expired snapshot: %+v", resp.Decision)
	}
}
