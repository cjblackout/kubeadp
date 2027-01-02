// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// Changing another setting of an enabled share link must not move its expiry or drop its address list.
func TestUpdateShareKeepsUnsetFields(t *testing.T) {
	expiry := metav1.NewTime(time.Now().Add(3 * time.Hour).Truncate(time.Second))
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
			Share:    &kubeadpv1alpha1.ShareConfig{Enabled: true, ExpiresAt: &expiry},
		},
	}
	c := fake.NewClientBuilder().WithScheme(newTestScheme()).WithObjects(session).Build()
	h := NewAgentSessionHandler(c, k8sfake.NewSimpleClientset(), "cluster.local")
	r := chi.NewRouter()
	r.Post("/namespaces/{namespace}/agentsessions/{name}/share", h.UpdateShare)

	update := func(body string) (int, *metav1.Time) {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/namespaces/default/agentsessions/s/share", strings.NewReader(body)))
		var got kubeadpv1alpha1.AgentSession
		if err := c.Get(context.Background(), client.ObjectKeyFromObject(session), &got); err != nil {
			t.Fatal(err)
		}
		return rec.Code, got.Spec.Share.ExpiresAt
	}

	allowed := func() []string {
		t.Helper()
		var got kubeadpv1alpha1.AgentSession
		if err := c.Get(context.Background(), client.ObjectKeyFromObject(session), &got); err != nil {
			t.Fatal(err)
		}
		return got.Spec.Share.AllowedIPs
	}

	if code, got := update(`{"enabled":true,"allowedIPs":["10.0.0.0/8"]}`); code != http.StatusOK || got == nil || !got.Time.Equal(expiry.Time) {
		t.Fatalf("status %d, expiry %v, want unchanged %v", code, got, expiry)
	}
	if code, _ := update(`{"enabled":true}`); code != http.StatusOK || len(allowed()) != 1 {
		t.Fatalf("status %d, allowed addresses %v, want the list kept", code, allowed())
	}
	if code, _ := update(`{"enabled":true,"allowedIPs":[]}`); code != http.StatusOK || len(allowed()) != 0 {
		t.Fatalf("status %d, allowed addresses %v, want none", code, allowed())
	}
	if code, _ := update(`{"enabled":true,"expiresIn":"-1h"}`); code != http.StatusBadRequest {
		t.Fatalf("negative expiry: status %d, want 400", code)
	}
	if code, got := update(`{"enabled":true,"expiresIn":"0"}`); code != http.StatusOK || got != nil {
		t.Fatalf("status %d, expiry %v, want none", code, got)
	}
}

func TestUpdateShareRejectsUnknownFields(t *testing.T) {
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(newTestScheme()).WithObjects(session).Build()
	h := NewAgentSessionHandler(c, k8sfake.NewSimpleClientset(), "cluster.local")
	r := chi.NewRouter()
	r.Post("/namespaces/{namespace}/agentsessions/{name}/share", h.UpdateShare)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/namespaces/default/agentsessions/s/share",
		strings.NewReader(`{"enabled":true,"expiresAt":"2027-01-02T00:00:00Z"}`),
	))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "expiresAt") {
		t.Fatalf("expected error body to name unknown field expiresAt, got %q", rec.Body.String())
	}
}
