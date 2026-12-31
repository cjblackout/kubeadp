// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
)

func TestWorkerProxy_RequestAndResponseSecurity(t *testing.T) {
	prevLoopback := allowLoopbackWorkers
	allowLoopbackWorkers = true
	t.Cleanup(func() { allowLoopbackWorkers = prevLoopback })

	cases := []struct {
		name           string
		agentToken     string
		method         string
		path           string
		query          string
		reqBody        string
		workerStatus   int
		workerCT       string
		workerBody     string
		workerHeaders  map[string]string
		wantStatus     int
		wantCTPrefix   string
		wantBodySubstr string
		wantQuery      string
		wantRetryAfter string
	}{
		{
			name:           "200 strips Set-Cookie and forbidden caller headers without token",
			agentToken:     "",
			method:         http.MethodGet,
			path:           "/namespaces/default/agents/dev/worker/info",
			workerStatus:   http.StatusOK,
			workerCT:       "application/json",
			workerBody:     `{"ok":true}`,
			workerHeaders:  map[string]string{"Set-Cookie": "evil=1", "X-Agent-Extra": "nope"},
			wantStatus:     http.StatusOK,
			wantCTPrefix:   "application/json",
			wantBodySubstr: `{"ok":true}`,
		},
		{
			name:           "201 normalized to 200 on Info",
			agentToken:     "agent-tok",
			method:         http.MethodGet,
			path:           "/namespaces/default/agents/dev/worker/info",
			workerStatus:   http.StatusCreated,
			workerCT:       "application/json",
			workerBody:     `{"ok":true}`,
			wantStatus:     http.StatusOK,
			wantCTPrefix:   "application/json",
			wantBodySubstr: `{"ok":true}`,
		},
		{
			name:           "201 preserved on StartWorkerJob",
			agentToken:     "agent-tok",
			method:         http.MethodPost,
			path:           "/namespaces/default/agents/dev/worker/jobs",
			reqBody:        `{"project":"p1"}`,
			workerStatus:   http.StatusCreated,
			workerCT:       "application/json",
			workerBody:     `{"id":"j1"}`,
			wantStatus:     http.StatusCreated,
			wantCTPrefix:   "application/json",
			wantBodySubstr: `{"id":"j1"}`,
		},
		{
			name:           "HTML response downgraded to text/plain",
			agentToken:     "agent-tok",
			method:         http.MethodGet,
			path:           "/namespaces/default/agents/dev/worker/info",
			workerStatus:   http.StatusOK,
			workerCT:       "text/html; charset=utf-8",
			workerBody:     `<script>alert(1)</script>`,
			wantStatus:     http.StatusOK,
			wantCTPrefix:   "text/plain",
			wantBodySubstr: `<script>`,
		},
		{
			name:          "302 redirect rejected as 502 without Location",
			agentToken:    "agent-tok",
			method:        http.MethodGet,
			path:          "/namespaces/default/agents/dev/worker/info",
			workerStatus:  http.StatusFound,
			workerCT:      "text/plain",
			workerBody:    `redirect`,
			workerHeaders: map[string]string{"Location": "https://evil.example.org"},
			wantStatus:    http.StatusBadGateway,
			wantCTPrefix:  "application/json",
		},
		{
			name:           "401 relayed through writeWorkerError",
			agentToken:     "agent-tok",
			method:         http.MethodGet,
			path:           "/namespaces/default/agents/dev/worker/info",
			workerStatus:   http.StatusUnauthorized,
			workerCT:       "application/json",
			workerBody:     `{"code":"unauthorized","message":"bad token"}`,
			wantStatus:     http.StatusUnauthorized,
			wantCTPrefix:   "application/json",
			wantBodySubstr: "bad token",
		},
		{
			name:           "404 relayed with status",
			agentToken:     "agent-tok",
			method:         http.MethodGet,
			path:           "/namespaces/default/agents/dev/worker/info",
			workerStatus:   http.StatusNotFound,
			workerCT:       "application/json",
			workerBody:     `{"code":"not_found","message":"missing"}`,
			wantStatus:     http.StatusNotFound,
			wantCTPrefix:   "application/json",
			wantBodySubstr: "missing",
		},
		{
			name:           "409 relayed with status",
			agentToken:     "agent-tok",
			method:         http.MethodGet,
			path:           "/namespaces/default/agents/dev/worker/info",
			workerStatus:   http.StatusConflict,
			workerCT:       "application/json",
			workerBody:     `{"code":"conflict","message":"busy"}`,
			wantStatus:     http.StatusConflict,
			wantCTPrefix:   "application/json",
			wantBodySubstr: "busy",
		},
		{
			name:           "429 preserves Retry-After",
			agentToken:     "agent-tok",
			method:         http.MethodGet,
			path:           "/namespaces/default/agents/dev/worker/info",
			workerStatus:   http.StatusTooManyRequests,
			workerCT:       "application/json",
			workerBody:     `{"code":"rate_limited","message":"slow down"}`,
			workerHeaders:  map[string]string{"Retry-After": "30"},
			wantStatus:     http.StatusTooManyRequests,
			wantCTPrefix:   "application/json",
			wantRetryAfter: "30",
		},
		{
			name:         "500 mapped to 502",
			agentToken:   "agent-tok",
			method:       http.MethodGet,
			path:         "/namespaces/default/agents/dev/worker/info",
			workerStatus: http.StatusInternalServerError,
			workerCT:     "application/json",
			workerBody:   `{"message":"boom"}`,
			wantStatus:   http.StatusBadGateway,
			wantCTPrefix: "application/json",
		},
		{
			name:           "501 with code preserved",
			agentToken:     "agent-tok",
			method:         http.MethodGet,
			path:           "/namespaces/default/agents/dev/worker/info",
			workerStatus:   http.StatusNotImplemented,
			workerCT:       "application/json",
			workerBody:     `{"code":"unsupported","message":"not supported"}`,
			wantStatus:     http.StatusNotImplemented,
			wantCTPrefix:   "application/json",
			wantBodySubstr: "unsupported",
		},
		{
			name:         "query allowlist strips unknown params on Quota",
			agentToken:   "agent-tok",
			method:       http.MethodGet,
			path:         "/namespaces/default/agents/dev/worker/quota",
			query:        "fresh=true&evil=1",
			workerStatus: http.StatusOK,
			workerCT:     "application/json",
			workerBody:   `{"ok":true}`,
			wantStatus:   http.StatusOK,
			wantCTPrefix: "application/json",
			wantQuery:    "fresh=true",
		},
		{
			name:           "AuthCancel returns static cancelled JSON",
			agentToken:     "agent-tok",
			method:         http.MethodPost,
			path:           "/namespaces/default/agents/dev/worker/auth/cancel",
			workerStatus:   http.StatusNoContent,
			workerCT:       "text/plain",
			workerBody:     ``,
			wantStatus:     http.StatusOK,
			wantCTPrefix:   "application/json",
			wantBodySubstr: `{"status":"cancelled"}`,
		},
		{
			name:           "RepairJobs returns static repaired JSON",
			agentToken:     "agent-tok",
			method:         http.MethodPost,
			path:           "/namespaces/default/agents/dev/worker/jobs/repair",
			workerStatus:   http.StatusOK,
			workerCT:       "application/json",
			workerBody:     `{}`,
			wantStatus:     http.StatusOK,
			wantCTPrefix:   "application/json",
			wantBodySubstr: `{"status":"repaired"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotHeaders http.Header
			var gotQuery string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotHeaders = r.Header.Clone()
				gotQuery = r.URL.RawQuery
				for k, v := range tc.workerHeaders {
					w.Header().Set(k, v)
				}
				if tc.workerCT != "" {
					w.Header().Set("Content-Type", tc.workerCT)
				}
				w.WriteHeader(tc.workerStatus)
				_, _ = w.Write([]byte(tc.workerBody))
			}))
			defer srv.Close()

			scheme := runtime.NewScheme()
			_ = corev1.AddToScheme(scheme)
			_ = kubeadpv1alpha1.AddToScheme(scheme)
			objs := []runtime.Object{
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "dev", Namespace: "default"},
					Status:     kubeadpv1alpha1.AgentStatus{URL: srv.URL, Ready: true},
				},
			}
			if tc.agentToken != "" {
				objs = append(objs, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: controller.KubeadpSecretName("dev"), Namespace: "default"},
					Data:       map[string][]byte{controller.KubeadpAPITokenKey: []byte(tc.agentToken)},
				})
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()
			h := NewAgentWorkerHandler(cl, "cluster.local")

			r := chi.NewRouter()
			r.Get("/namespaces/{namespace}/agents/{name}/worker/info", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/info"))
			r.Get("/namespaces/{namespace}/agents/{name}/worker/quota", h.ProxyHandler("GET /api/v1/namespaces/{namespace}/agents/{name}/worker/quota"))
			r.Post("/namespaces/{namespace}/agents/{name}/worker/jobs", h.StartWorkerJob)
			r.Post("/namespaces/{namespace}/agents/{name}/worker/auth/cancel", h.ProxyHandler("POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel"))
			r.Post("/namespaces/{namespace}/agents/{name}/worker/jobs/repair", h.ProxyHandler("POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair"))

			target := tc.path
			if tc.query != "" {
				target += "?" + tc.query
			}
			req := httptest.NewRequest(tc.method, target, strings.NewReader(tc.reqBody))
			req.Header.Set("Authorization", "Bearer user-secret-token")
			req.Header.Set("Cookie", "kubeadp_session=secret")
			req.Header.Set("X-Kubeadp-Caller", "spoofed")
			req.Header.Set("X-CSRF-Token", "csrf")
			req.Header.Set("Impersonate-User", "system:admin")
			req.Header.Set("Upgrade", "websocket")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantCTPrefix != "" && !strings.HasPrefix(w.Header().Get("Content-Type"), tc.wantCTPrefix) {
				t.Errorf("Content-Type = %q, want prefix %q", w.Header().Get("Content-Type"), tc.wantCTPrefix)
			}
			if w.Header().Get("Set-Cookie") != "" {
				t.Errorf("Set-Cookie leaked from worker: %q", w.Header().Get("Set-Cookie"))
			}
			if w.Header().Get("Location") != "" {
				t.Errorf("Location leaked from worker: %q", w.Header().Get("Location"))
			}
			if w.Header().Get("X-Agent-Extra") != "" {
				t.Errorf("X-Agent-Extra leaked from worker: %q", w.Header().Get("X-Agent-Extra"))
			}
			if tc.wantRetryAfter != "" && w.Header().Get("Retry-After") != tc.wantRetryAfter {
				t.Errorf("Retry-After = %q, want %q", w.Header().Get("Retry-After"), tc.wantRetryAfter)
			}
			if tc.wantBodySubstr != "" && !strings.Contains(w.Body.String(), tc.wantBodySubstr) {
				t.Errorf("body = %q, want substring %q", w.Body.String(), tc.wantBodySubstr)
			}
			if tc.wantQuery != "" && gotQuery != tc.wantQuery {
				t.Errorf("worker query = %q, want %q", gotQuery, tc.wantQuery)
			}
			// Verify caller forbidden headers never reached the worker.
			for _, forbidden := range []string{"Cookie", "X-Kubeadp-Caller", "X-CSRF-Token", "Impersonate-User", "Upgrade"} {
				if v := gotHeaders.Get(forbidden); v != "" {
					t.Errorf("forbidden caller header %s leaked to worker: %q", forbidden, v)
				}
			}
			wantAuth := ""
			if tc.agentToken != "" {
				wantAuth = "Bearer " + tc.agentToken
			}
			if gotAuth := gotHeaders.Get("Authorization"); gotAuth != wantAuth {
				t.Errorf("worker Authorization = %q, want %q", gotAuth, wantAuth)
			}
		})
	}
}

func TestWorkerProxy_RejectsUnknownBodyFields(t *testing.T) {
	h := NewAgentWorkerHandler(nil, "cluster.local")
	r := chi.NewRouter()
	r.Post("/namespaces/{namespace}/agents/{name}/worker/gc", h.GC)
	r.Post("/namespaces/{namespace}/agents/{name}/worker/init", h.Init)
	r.Post("/namespaces/{namespace}/agents/{name}/worker/auth/start", h.AuthStart)

	for _, path := range []string{
		"/namespaces/default/agents/dev/worker/gc",
		"/namespaces/default/agents/dev/worker/init",
		"/namespaces/default/agents/dev/worker/auth/start",
	} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"unknown_field":true}`))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: unknown field status = %d, want 400 (body=%s)", path, w.Code, w.Body.String())
		}
		var errResp map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &errResp); err != nil {
			t.Errorf("%s: expected JSON error, got %q", path, w.Body.String())
		}
	}
}
