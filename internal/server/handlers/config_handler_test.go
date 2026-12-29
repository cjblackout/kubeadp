// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestConfigHandler_Get(t *testing.T) {
	tests := []struct {
		name       string
		objects    []runtime.Object
		wantStatus int
		wantName   string
	}{
		{
			name: "returns config response",
			objects: []runtime.Object{
				&kubeadpv1alpha1.KubeadpConfig{
					ObjectMeta: metav1.ObjectMeta{
						Name: "cluster",
					},
					Spec: kubeadpv1alpha1.KubeadpConfigSpec{
						Cleanup: &kubeadpv1alpha1.CleanupConfig{
							TTLSecondsAfterFinished: int32Ptr(3600),
						},
					},
				},
			},
			wantStatus: http.StatusOK,
			wantName:   "cluster",
		},
		{
			name:       "handles not found",
			objects:    []runtime.Object{},
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := newTestScheme()
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tt.objects...).
				Build()
			handler := NewConfigHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/v1/config", nil)
			r.URL = &url.URL{Path: "/api/v1/config"}

			handler.Get(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusOK {
				var resp types.ConfigResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if resp.Name != tt.wantName {
					t.Errorf("expected name %q, got %q", tt.wantName, resp.Name)
				}
				if resp.Cleanup == nil {
					t.Fatal("expected non-nil Cleanup")
				}
				if resp.Cleanup.TTLSecondsAfterFinished == nil || *resp.Cleanup.TTLSecondsAfterFinished != 3600 {
					t.Errorf("expected TTLSecondsAfterFinished=3600, got %v", resp.Cleanup.TTLSecondsAfterFinished)
				}
			}
		})
	}
}

func TestConfigHandler_Update(t *testing.T) {
	tests := []struct {
		name       string
		objects    []runtime.Object
		body       string
		wantStatus int
	}{
		{
			name: "updates config spec",
			objects: []runtime.Object{
				&kubeadpv1alpha1.KubeadpConfig{
					ObjectMeta: metav1.ObjectMeta{
						Name: "cluster",
					},
					Spec: kubeadpv1alpha1.KubeadpConfigSpec{},
				},
			},
			body:       `{"spec":{"cleanup":{"ttlSecondsAfterFinished":7200}}}`,
			wantStatus: http.StatusOK,
		},
		{
			name:       "handles not found",
			objects:    []runtime.Object{},
			body:       `{"spec":{"cleanup":{"ttlSecondsAfterFinished":7200}}}`,
			wantStatus: http.StatusNotFound,
		},
		{
			name: "handles invalid YAML",
			objects: []runtime.Object{
				&kubeadpv1alpha1.KubeadpConfig{
					ObjectMeta: metav1.ObjectMeta{
						Name: "cluster",
					},
					Spec: kubeadpv1alpha1.KubeadpConfigSpec{},
				},
			},
			body:       `{not valid yaml or json`,
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := newTestScheme()
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tt.objects...).
				Build()
			handler := NewConfigHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewBufferString(tt.body))
			r.URL = &url.URL{Path: "/api/v1/config"}

			handler.Update(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusOK {
				var resp types.ConfigResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if resp.Name != "cluster" {
					t.Errorf("expected name %q, got %q", "cluster", resp.Name)
				}
			}
		})
	}
}

func TestConfigHandlerUpdateK8sErrorMapping(t *testing.T) {
	cfg := &kubeadpv1alpha1.KubeadpConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Spec:       kubeadpv1alpha1.KubeadpConfigSpec{},
	}
	body := `{"spec":{"cleanup":{"ttlSecondsAfterFinished":7200}}}`

	t.Run("forbidden read answers 403", func(t *testing.T) {
		k8sClient := fake.NewClientBuilder().
			WithScheme(newTestScheme()).
			WithRuntimeObjects(cfg).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return apierrors.NewForbidden(schema.GroupResource{Resource: "kubeadpconfigs"}, "cluster", errors.New("denied"))
				},
			}).
			Build()
		handler := NewConfigHandler(k8sClient)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewBufferString(body))
		handler.Update(w, r)

		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("conflicting update answers 409", func(t *testing.T) {
		k8sClient := fake.NewClientBuilder().
			WithScheme(newTestScheme()).
			WithRuntimeObjects(cfg).
			WithInterceptorFuncs(interceptor.Funcs{
				Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
					return apierrors.NewConflict(schema.GroupResource{Resource: "kubeadpconfigs"}, "cluster", errors.New("resource version mismatch"))
				},
			}).
			Build()
		handler := NewConfigHandler(k8sClient)

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPut, "/api/v1/config", bytes.NewBufferString(body))
		handler.Update(w, r)

		if w.Code != http.StatusConflict {
			t.Fatalf("expected 409, got %d: %s", w.Code, w.Body.String())
		}
	})
}

// int32Ptr returns a pointer to an int32 value.
func int32Ptr(v int32) *int32 {
	return &v
}
