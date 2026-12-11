// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-jose/go-jose/v4"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

func newTestA2AHandler(t *testing.T, trReactor kubetesting.ReactionFunc, objs ...runtime.Object) (*A2ACredentialsHandler, *chi.Mux) {
	t.Helper()

	ks := &a2a.Keyset{}
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	if _, err := ks.EnsureActive(now, 24*time.Hour, 2*time.Hour); err != nil {
		t.Fatalf("ensure active key: %v", err)
	}
	rawKS, err := ks.Marshal()
	if err != nil {
		t.Fatalf("marshal keyset: %v", err)
	}

	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      a2a.DefaultSigningSecretName,
			Namespace: "kubeadp-system",
		},
		Data: map[string][]byte{
			a2a.DefaultSigningSecretKey: rawKS,
		},
	}

	cs := fake.NewSimpleClientset(sec)
	if trReactor != nil {
		cs.PrependReactor("create", "tokenreviews", trReactor)
	}

	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	k8sClient := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()

	h := &A2ACredentialsHandler{
		clientset:         cs,
		kubeClient:        k8sClient,
		operatorNamespace: "kubeadp-system",
		secretName:        a2a.DefaultSigningSecretName,
		nowFunc:           func() time.Time { return now },
	}

	r := chi.NewRouter()
	r.Get("/api/v1/a2a/jwks.json", h.GetJWKS)
	r.Post("/api/v1/namespaces/{namespace}/a2a/credentials", h.MintCredential)
	return h, r
}

func tokenReviewReactor(authenticated bool, username string, audiences []string) kubetesting.ReactionFunc {
	return func(action kubetesting.Action) (bool, runtime.Object, error) {
		tr := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview).DeepCopy()
		tr.Status = authv1.TokenReviewStatus{
			Authenticated: authenticated,
			User:          authv1.UserInfo{Username: username},
			Audiences:     audiences,
		}
		return true, tr, nil
	}
}

func TestMintCredential_Success(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
	}
	_, r := newTestA2AHandler(t, tokenReviewReactor(true, "system:serviceaccount:team-a:worker-1", []string{a2a.DefaultMeshAudience}), agent)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/team-a/a2a/credentials", bytes.NewBufferString(`{"ttlSeconds":300}`))
	req.Header.Set("Authorization", "Bearer valid-sa-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp MintCredentialResponse
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Token == "" || resp.Subject != "system:serviceaccount:team-a:worker-1" || resp.Audience != a2a.DefaultMeshAudience {
		t.Fatalf("unexpected response: %+v", resp)
	}
}

func TestMintCredential_Refusals(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "team-a"},
	}

	tests := []struct {
		name       string
		authHeader string
		body       string
		reactor    kubetesting.ReactionFunc
		wantStatus int
	}{
		{
			name:       "no token",
			authHeader: "",
			reactor:    tokenReviewReactor(true, "system:serviceaccount:team-a:worker-1", []string{a2a.DefaultMeshAudience}),
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "expired token",
			authHeader: "Bearer expired-token",
			reactor:    tokenReviewReactor(false, "", nil),
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "wrong audience",
			authHeader: "Bearer wrong-aud-token",
			reactor:    tokenReviewReactor(true, "system:serviceaccount:team-a:worker-1", []string{"other-audience"}),
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "other namespace",
			authHeader: "Bearer other-ns-token",
			reactor:    tokenReviewReactor(true, "system:serviceaccount:team-b:worker-1", []string{a2a.DefaultMeshAudience}),
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "unknown ServiceAccount",
			authHeader: "Bearer unknown-sa-token",
			reactor:    tokenReviewReactor(true, "system:serviceaccount:team-a:unknown-sa", []string{a2a.DefaultMeshAudience}),
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "user token",
			authHeader: "Bearer user-token",
			reactor:    tokenReviewReactor(true, "alice@example.com", []string{a2a.DefaultMeshAudience}),
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "principal field in body rejected",
			authHeader: "Bearer valid-sa-token",
			body:       `{"subject":"system:serviceaccount:team-a:admin"}`,
			reactor:    tokenReviewReactor(true, "system:serviceaccount:team-a:worker-1", []string{a2a.DefaultMeshAudience}),
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, r := newTestA2AHandler(t, tc.reactor, agent)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/team-a/a2a/credentials", bytes.NewBufferString(tc.body))
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("expected %d, got %d: %s", tc.wantStatus, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestGetJWKS_RotationOverlap(t *testing.T) {
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	ks := &a2a.Keyset{}
	if _, err := ks.EnsureActive(now, 24*time.Hour, 2*time.Hour); err != nil {
		t.Fatalf("ensure active: %v", err)
	}
	if err := ks.Rotate(now.Add(time.Hour), 24*time.Hour, 2*time.Hour); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	rawKS, _ := ks.Marshal()

	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: a2a.DefaultSigningSecretName, Namespace: "kubeadp-system"},
		Data:       map[string][]byte{a2a.DefaultSigningSecretKey: rawKS},
	}
	cs := fake.NewSimpleClientset(sec)
	h := &A2ACredentialsHandler{
		clientset:         cs,
		operatorNamespace: "kubeadp-system",
		secretName:        a2a.DefaultSigningSecretName,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/jwks.json", nil)
	rec := httptest.NewRecorder()
	h.GetJWKS(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var jwks jose.JSONWebKeySet
	if err := json.NewDecoder(rec.Body).Decode(&jwks); err != nil {
		t.Fatalf("decode jwks: %v", err)
	}
	if len(jwks.Keys) != 2 {
		t.Fatalf("expected 2 keys during overlap, got %d", len(jwks.Keys))
	}
}
