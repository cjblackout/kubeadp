// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func teamTestAgent(name, ns, group string, role kubeadpv1alpha1.AgentRole, ready bool) *kubeadpv1alpha1.Agent {
	var teamRef *kubeadpv1alpha1.TeamReference
	if group != "" {
		teamRef = &kubeadpv1alpha1.TeamReference{Name: group}
	}
	a := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: teamRef, Role: role},
	}
	a.Status.Ready = ready
	return a
}

func TestTeamHandlerList(t *testing.T) {
	tests := []struct {
		name      string
		objects   []runtime.Object
		path      string
		wantTotal int
		wantGroup string
		wantValid bool
		wantErr   int
	}{
		{
			name:      "no teams",
			objects:   []runtime.Object{teamTestAgent("solo", "ns1", "", kubeadpv1alpha1.AgentRoleWorker, true)},
			path:      "/api/v1/namespaces/ns1/teams",
			wantTotal: 0,
		},
		{
			name: "two teams",
			objects: []runtime.Object{
				teamTestAgent("o", "ns1", "a", kubeadpv1alpha1.AgentRoleOrchestrator, true),
				teamTestAgent("w", "ns1", "a", kubeadpv1alpha1.AgentRoleWorker, true),
				teamTestAgent("w2", "ns1", "b", kubeadpv1alpha1.AgentRoleWorker, false),
			},
			path:      "/api/v1/namespaces/ns1/teams",
			wantTotal: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k8sClient := fake.NewClientBuilder().WithScheme(newTestScheme()).WithRuntimeObjects(tt.objects...).Build()
			h := NewTeamHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, tt.path, nil)
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "ns1")
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
			h.List(w, r)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
			}
			var resp types.TeamListResponse
			if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if resp.Total != tt.wantTotal {
				t.Errorf("total = %d, want %d", resp.Total, tt.wantTotal)
			}
			if len(resp.Teams) != tt.wantTotal {
				t.Fatalf("teams = %d, want %d", len(resp.Teams), tt.wantTotal)
			}
			for _, team := range resp.Teams {
				if len(team.Conditions) != 1 || team.Conditions[0].Type != "TeamValid" {
					t.Errorf("team %s conditions = %+v", team.Group, team.Conditions)
				}
			}
		})
	}
}

func TestTeamHandlerGet(t *testing.T) {
	k8sClient := fake.NewClientBuilder().WithScheme(newTestScheme()).WithRuntimeObjects(
		teamTestAgent("o", "ns1", "g1", kubeadpv1alpha1.AgentRoleOrchestrator, true),
		teamTestAgent("w", "ns1", "g1", kubeadpv1alpha1.AgentRoleWorker, false),
	).Build()
	h := NewTeamHandler(k8sClient)

	t.Run("found", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/ns1/teams/g1", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", "ns1")
		rctx.URLParams.Add("group", "g1")
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		h.Get(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		var resp types.TeamResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Group != "g1" || resp.SecretName != "kubeadp-group-g1" {
			t.Errorf("group/secret = %q/%q", resp.Group, resp.SecretName)
		}
		if resp.Valid {
			t.Error("valid = true, want false")
		}
		if len(resp.Members) != 2 {
			t.Errorf("members = %d, want 2", len(resp.Members))
		}
		roles := map[string]bool{}
		for _, m := range resp.Members {
			roles[m.Role] = true
		}
		if !roles["orchestrator"] || !roles["worker"] {
			t.Errorf("roles = %v", roles)
		}
	})

	t.Run("not found", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/ns1/teams/unknown", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", "ns1")
		rctx.URLParams.Add("group", "unknown")
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		h.Get(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", w.Code)
		}
	})
}
