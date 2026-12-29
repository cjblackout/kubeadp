// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func writeSpec(handle http.HandlerFunc, method, name, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/", strings.NewReader(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	rctx.URLParams.Add("name", name)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	handle(w, r)
	return w
}

func TestAgentHandler_Patch(t *testing.T) {
	limit := int32(2)
	agent := func() *kubeadpv1alpha1.Agent {
		return &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{
				Name: "a", Namespace: "default", Generation: 4,
				Labels: map[string]string{"keep": "me"},
			},
			Spec: kubeadpv1alpha1.AgentSpec{
				WorkspaceDir:      "/workspace",
				Profile:           "old",
				MaxConcurrentJobs: &limit,
				Projects:          []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
			},
		}
	}
	tests := []struct {
		name       string
		target     string
		body       string
		wantStatus int
		check      func(*testing.T, *kubeadpv1alpha1.Agent)
	}{
		{
			name: "changes only the named fields", target: "a", wantStatus: http.StatusOK,
			body: `{"generation":4,"spec":{"profile":"new"}}`,
			check: func(t *testing.T, a *kubeadpv1alpha1.Agent) {
				if a.Spec.Profile != "new" || a.Spec.WorkspaceDir != "/workspace" ||
					a.Spec.MaxConcurrentJobs == nil || len(a.Spec.Projects) != 1 || a.Labels["keep"] != "me" {
					t.Errorf("unexpected agent: %+v", a)
				}
			},
		},
		{
			name: "null removes a field and a list is replaced", target: "a", wantStatus: http.StatusOK,
			body: `{"spec":{"maxConcurrentJobs":null,"projects":[{"name":"api"},{"name":"docs"}]}}`,
			check: func(t *testing.T, a *kubeadpv1alpha1.Agent) {
				if a.Spec.MaxConcurrentJobs != nil || len(a.Spec.Projects) != 2 || a.Spec.Profile != "old" {
					t.Errorf("unexpected spec: %+v", a.Spec)
				}
			},
		},
		{name: "refuses an older generation", target: "a", body: `{"generation":3,"spec":{"profile":"x"}}`, wantStatus: http.StatusConflict},
		{name: "refuses an unknown spec field", target: "a", body: `{"spec":{"nope":1}}`, wantStatus: http.StatusBadRequest},
		{name: "refuses a flat body", target: "a", body: `{"profile":"x"}`, wantStatus: http.StatusBadRequest},
		{name: "refuses a value of the wrong type", target: "a", body: `{"spec":{"profile":{"a":1}}}`, wantStatus: http.StatusBadRequest},
		{name: "reports a missing agent", target: "b", body: `{"spec":{"profile":"x"}}`, wantStatus: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(newTestScheme()).WithObjects(agent()).Build()
			w := writeSpec(NewAgentHandler(c).Patch, http.MethodPatch, tt.target, tt.body)
			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.wantStatus, w.Body.String())
			}
			got := &kubeadpv1alpha1.Agent{}
			if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "a"}, got); err != nil {
				t.Fatal(err)
			}
			if tt.check != nil {
				tt.check(t, got)
			} else if got.Spec.Profile != "old" {
				t.Errorf("a refused change was written: %+v", got.Spec)
			}
		})
	}
}

func TestAgentTemplateHandler_Patch(t *testing.T) {
	tmpl := &kubeadpv1alpha1.AgentTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentTemplateSpec{WorkspaceDir: "/workspace", KubeadpImage: "img:1"},
	}
	c := fake.NewClientBuilder().WithScheme(newTestScheme()).WithObjects(tmpl).Build()
	w := writeSpec(NewAgentTemplateHandler(c).Patch, http.MethodPatch, "t", `{"spec":{"workspaceDir":"/src"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	got := &kubeadpv1alpha1.AgentTemplate{}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(tmpl), got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.WorkspaceDir != "/src" || got.Spec.KubeadpImage != "img:1" {
		t.Errorf("unexpected spec: %+v", got.Spec)
	}
}

func TestUpdateRefusesABodyThatIsNotAManifest(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}
	c := fake.NewClientBuilder().WithScheme(newTestScheme()).WithObjects(agent).Build()
	w := writeSpec(NewAgentHandler(c).Update, http.MethodPut, "a", `{"projects":[{"name":"web"}]}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
}
