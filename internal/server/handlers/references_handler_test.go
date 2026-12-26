// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	nodev1 "k8s.io/api/node/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app-cfg", Namespace: "team-a"}},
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
			want:     []string{"alpha-secret", "beta-secret"},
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
