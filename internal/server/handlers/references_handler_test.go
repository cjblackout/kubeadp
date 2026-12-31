// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	nodev1 "k8s.io/api/node/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestReferencesHandler_List(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "beta-secret", Namespace: "team-a"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "alpha-secret", Namespace: "team-a"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "other-ns", Namespace: "team-b"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "agent-1-kubeadp", Namespace: "team-a",
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "kubeadp.io/v1alpha1", Kind: "Agent", Name: "agent-1", UID: "u1"}}}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.app.v1", Namespace: "team-a", Labels: map[string]string{"owner": "helm"}}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "from-store", Namespace: "team-a",
			Labels:          map[string]string{"app.kubernetes.io/managed-by": "kubeadp"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "external-secrets.io/v1", Kind: "ExternalSecret", Name: "from-store", UID: "u2"}}}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app-cfg", Namespace: "team-a"}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "kube-root-ca.crt", Namespace: "team-a"}},
		&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "shared-pvc", Namespace: "team-a"}},
		&nodev1.RuntimeClass{ObjectMeta: metav1.ObjectMeta{Name: "gvisor"}},
	).Build()

	h := NewReferencesHandler(c)
	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/references/{kind}", h.List)

	tests := []struct {
		name     string
		url      string
		wantCode int
		want     []string
	}{
		{
			name:     "secrets sorted and namespace-scoped",
			url:      "/api/v1/namespaces/team-a/references/secrets",
			wantCode: http.StatusOK,
			want:     []string{"alpha-secret", "beta-secret", "from-store"},
		},
		{
			name:     "configmaps",
			url:      "/api/v1/namespaces/team-a/references/configmaps",
			wantCode: http.StatusOK,
			want:     []string{"app-cfg"},
		},
		{
			name:     "persistentvolumeclaims",
			url:      "/api/v1/namespaces/team-a/references/persistentvolumeclaims",
			wantCode: http.StatusOK,
			want:     []string{"shared-pvc"},
		},
		{
			name:     "runtimeclasses cluster-scoped",
			url:      "/api/v1/namespaces/team-a/references/runtimeclasses",
			wantCode: http.StatusOK,
			want:     []string{"gvisor"},
		},
		{
			name:     "unsupported kind returns 400",
			url:      "/api/v1/namespaces/team-a/references/pods",
			wantCode: http.StatusBadRequest,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("expected %d, got %d: %s", tc.wantCode, rec.Code, rec.Body.String())
			}
			if tc.want != nil {
				var body struct {
					Items []string `json:"items"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode: %v", err)
				}
				if !reflect.DeepEqual(body.Items, tc.want) {
					t.Fatalf("expected items %v, got %v", tc.want, body.Items)
				}
			}
		})
	}

	t.Run("forbidden returns 403", func(t *testing.T) {
		denied := interceptor.NewClient(c, interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				return apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", errors.New("denied"))
			},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/team-a/references/secrets", nil)
		req = req.WithContext(context.WithValue(req.Context(), ClientContextKey{}, denied))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestReferencesHandler_Keys(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "token", Namespace: "team-a"},
			Data: map[string][]byte{"username": []byte("u"), "password": []byte("hidden-value")}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cfg", Namespace: "team-a"},
			Data: map[string]string{"b.md": "x"}, BinaryData: map[string][]byte{"a.bin": {1}}},
	).Build()
	h := NewReferencesHandler(c)
	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/references/{kind}/{name}/keys", h.Keys)

	for _, tc := range []struct {
		path string
		code int
		want []string
	}{
		{"secrets/token", http.StatusOK, []string{"password", "username"}},
		{"configmaps/cfg", http.StatusOK, []string{"a.bin", "b.md"}},
		{"secrets/missing", http.StatusNotFound, nil},
		{"runtimeclasses/gvisor", http.StatusBadRequest, nil},
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/team-a/references/"+tc.path+"/keys", nil))
		if rec.Code != tc.code {
			t.Fatalf("%s: status = %d, want %d: %s", tc.path, rec.Code, tc.code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), "hidden-value") {
			t.Fatalf("%s: the response contains a value", tc.path)
		}
		if tc.want == nil {
			continue
		}
		var got struct {
			Items []string `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Items, tc.want) {
			t.Errorf("%s: keys = %v, want %v", tc.path, got.Items, tc.want)
		}
	}
}

// A cluster without the External Secrets Operator has no stores; that is not an error.
func TestReferencesHandler_MissingKind(t *testing.T) {
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "external-secrets.io", Kind: "ClusterSecretStore"}}
		},
	}).Build()
	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/references/{kind}", NewReferencesHandler(c).List)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/team-a/references/clustersecretstores", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
}
