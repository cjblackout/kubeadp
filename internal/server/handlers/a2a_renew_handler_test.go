// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

func newTestRenewRouter(t *testing.T, reviewUser string, reviewAuds []string, reviewAuth bool) (http.Handler, *k8sfake.Clientset) {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	objs := []runtime.Object{
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "orch-1", Namespace: "agents"},
			Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
		},
		&kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "sess-1", Namespace: "agents"},
			Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"}},
		},
		&kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "sess-other", Namespace: "agents"},
			Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "other-agent"}},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: a2a.SessionSAName("sess-1"), Namespace: "agents", UID: "sec-uid-1"},
		},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()

	// the handler reads the bound Secret through the typed clientset
	cs := k8sfake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: a2a.SessionSAName("sess-1"), Namespace: "agents", UID: "sec-uid-1"},
	})
	cs.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.TokenReview{
			Status: authv1.TokenReviewStatus{
				Authenticated: reviewAuth,
				Audiences:     reviewAuds,
				User:          authv1.UserInfo{Username: reviewUser},
			},
		}, nil
	})
	cs.PrependReactor("create", "serviceaccounts", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() == "token" {
			return true, &authv1.TokenRequest{
				Status: authv1.TokenRequestStatus{
					Token:               "renewed-jwt-token",
					ExpirationTimestamp: metav1.NewTime(time.Now().Add(10 * time.Minute)),
				},
			}, nil
		}
		return false, nil, nil
	})

	h := NewA2ARenewHandler(cs, kubeClient)
	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/a2a/tokens/renew", h.RenewToken)
	return r, cs
}

func TestRenewToken_Success(t *testing.T) {
	r, _ := newTestRenewRouter(t, "system:serviceaccount:agents:kubeadp-agent-orch-1", []string{a2a.DefaultMeshAudience}, true)
	body := bytes.NewBufferString(`{"kind":"session","name":"sess-1"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/agents/a2a/tokens/renew", body)
	req.Header.Set("Authorization", "Bearer agent-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp RenewTokenResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Token != "renewed-jwt-token" || resp.Audience != a2a.DefaultMeshAudience {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestRenewToken_UnadoptedJobCreatesSAAndSecret(t *testing.T) {
	r, cs := newTestRenewRouter(t, "system:serviceaccount:agents:kubeadp-agent-orch-1", []string{a2a.DefaultMeshAudience}, true)
	body := bytes.NewBufferString(`{"kind":"job","name":"direct-job-1"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/agents/a2a/tokens/renew", body)
	req.Header.Set("Authorization", "Bearer agent-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	sa, err := cs.CoreV1().ServiceAccounts("agents").Get(req.Context(), a2a.JobSAName("direct-job-1"), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected unadopted job SA to be created: %v", err)
	}
	if sa.Labels["kubeadp.io/a2a-unadopted-job"] != "direct-job-1" {
		t.Fatalf("unexpected SA labels: %+v", sa.Labels)
	}
	if _, err := cs.CoreV1().Secrets("agents").Get(req.Context(), a2a.JobSAName("direct-job-1"), metav1.GetOptions{}); err != nil {
		t.Fatalf("expected unadopted job bound Secret to be created: %v", err)
	}
}

func TestRenewToken_UnadoptedJobOfAnotherAgentRefused(t *testing.T) {
	r, cs := newTestRenewRouter(t, "system:serviceaccount:agents:kubeadp-agent-orch-1", []string{a2a.DefaultMeshAudience}, true)
	_, err := cs.CoreV1().ServiceAccounts("agents").Create(context.Background(), &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      a2a.JobSAName("their-job"),
			Namespace: "agents",
			Labels:    map[string]string{"kubeadp.io/agent": "other-agent", "kubeadp.io/a2a-unadopted-job": "their-job"},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("seed SA: %v", err)
	}
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"kind":"job","name":"their-job"}`, http.StatusForbidden},
		{`{"kind":"job","name":"Bad_Name"}`, http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/agents/a2a/tokens/renew", bytes.NewBufferString(tc.body))
		req.Header.Set("Authorization", "Bearer agent-token")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("%s: status = %d, want %d; body = %s", tc.body, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestRenewToken_Refusals(t *testing.T) {
	cases := []struct {
		name       string
		authHeader string
		body       string
		user       string
		auds       []string
		auth       bool
		wantCode   int
	}{
		{name: "no token", body: `{"kind":"session","name":"sess-1"}`, wantCode: http.StatusUnauthorized},
		{name: "wrong audience", authHeader: "Bearer t", body: `{"kind":"session","name":"sess-1"}`, user: "system:serviceaccount:agents:kubeadp-agent-orch-1", auds: []string{"other"}, auth: true, wantCode: http.StatusUnauthorized},
		{name: "other agent session", authHeader: "Bearer t", body: `{"kind":"session","name":"sess-other"}`, user: "system:serviceaccount:agents:kubeadp-agent-orch-1", auds: []string{a2a.DefaultMeshAudience}, auth: true, wantCode: http.StatusForbidden},
		{name: "unknown field", authHeader: "Bearer t", body: `{"kind":"session","name":"sess-1","principal":"evil"}`, user: "system:serviceaccount:agents:kubeadp-agent-orch-1", auds: []string{a2a.DefaultMeshAudience}, auth: true, wantCode: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := newTestRenewRouter(t, tc.user, tc.auds, tc.auth)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/agents/a2a/tokens/renew", bytes.NewBufferString(tc.body))
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantCode, rec.Body.String())
			}
		})
	}
}
