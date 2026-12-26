// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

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

func teamTestAgent(name, ns, group string, hosts []kubeadpv1alpha1.AgentHost, ready bool) *kubeadpv1alpha1.Agent {
	var teamRef *kubeadpv1alpha1.TeamReference
	if group != "" {
		teamRef = &kubeadpv1alpha1.TeamReference{Name: group}
	}
	a := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: teamRef, Hosts: hosts},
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
			objects:   []runtime.Object{teamTestAgent("solo", "ns1", "", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, true)},
			path:      "/api/v1/namespaces/ns1/teams",
			wantTotal: 0,
		},
		{
			name: "two teams",
			objects: []runtime.Object{
				teamTestAgent("o", "ns1", "a", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, true),
				teamTestAgent("w", "ns1", "a", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, true),
				teamTestAgent("w2", "ns1", "b", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, false),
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

func TestTeamHandlerListCRListError(t *testing.T) {
	k8sClient := fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithRuntimeObjects(teamTestAgent("o", "ns1", "a", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, true)).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, ok := list.(*kubeadpv1alpha1.TeamList); ok {
					return apierrors.NewForbidden(schema.GroupResource{Resource: "teams"}, "", errors.New("denied"))
				}
				return c.List(ctx, list, opts...)
			},
		}).
		Build()
	h := NewTeamHandler(k8sClient)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/ns1/teams", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "ns1")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	h.List(w, r)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", w.Code, w.Body.String())
	}
}

func TestTeamHandlerGet(t *testing.T) {
	k8sClient := fake.NewClientBuilder().WithScheme(newTestScheme()).WithRuntimeObjects(
		teamTestAgent("o", "ns1", "g1", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, true),
		teamTestAgent("w", "ns1", "g1", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, false),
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
		if resp.Group != "g1" {
			t.Errorf("group = %q", resp.Group)
		}
		if resp.Valid {
			t.Error("valid = true, want false")
		}
		if len(resp.Members) != 2 {
			t.Errorf("members = %d, want 2", len(resp.Members))
		}
		hosts := map[string]bool{}
		for _, m := range resp.Members {
			for _, h := range m.Hosts {
				hosts[h] = true
			}
		}
		if !hosts["sessions"] || !hosts["jobs"] {
			t.Errorf("hosts = %v", hosts)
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

func TestTeamHandlerCreateUpdateAndGetCR(t *testing.T) {
	k8sClient := fake.NewClientBuilder().WithScheme(newTestScheme()).Build()
	h := NewTeamHandler(k8sClient)

	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/teams", h.Create)
	r.Get("/api/v1/namespaces/{namespace}/teams", h.List)
	r.Get("/api/v1/namespaces/{namespace}/teams/{group}", h.Get)
	r.Put("/api/v1/namespaces/{namespace}/teams/{group}", h.Update)

	createBody := `{
		"name": "platform",
		"displayName": "Platform Team",
		"description": "Core platform",
		"suspend": true,
		"a2a": {"enabled": true, "maxMessageBytes": 65536, "rateLimit": {"requestsPerMinute": 60, "burst": 10}},
		"defaults": {
			"templateRef": {"name": "default-agent"},
			"projects": ["demo"],
			"engine": "opencode",
			"maxConcurrentJobs": 4,
			"sandbox": {"roPaths": ["/opt/tools"], "envAllow": ["GOPROXY"]},
			"quota": {"fiveHour": {"minRemainingPercent": 15, "reservePercent": 5}}
		}
	}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/ns1/teams", bytes.NewBufferString(createBody))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/ns1/teams/platform", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var got types.TeamResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal get: %v", err)
	}
	if got.Group != "platform" || got.DisplayName != "Platform Team" || got.Spec == nil || got.Spec.A2A == nil || got.Spec.A2A.Enabled == nil || !*got.Spec.A2A.Enabled {
		t.Fatalf("expected retained fields in get response, got: %+v", got)
	}
	// Removed Team fields (suspend, defaults, a2a.maxMessageBytes, a2a.rateLimit)
	// are dropped silently (structural pruning); serializing the spec must not
	// contain any of them.
	specJSON, err := json.Marshal(got.Spec)
	if err != nil {
		t.Fatalf("marshal spec: %v", err)
	}
	for _, removed := range []string{`"suspend"`, `"defaults"`, `"maxMessageBytes"`, `"rateLimit"`} {
		if bytes.Contains(specJSON, []byte(removed)) {
			t.Fatalf("removed team field %q should be dropped, got: %s", removed, specJSON)
		}
	}
	if !bytes.Contains(specJSON, []byte(`"displayName"`)) || !bytes.Contains(specJSON, []byte(`"a2a"`)) {
		t.Fatalf("retained team fields missing from spec, got: %s", specJSON)
	}

	updateBody := `{
		"displayName": "Platform Updated",
		"description": "Updated desc"
	}`
	req = httptest.NewRequest(http.MethodPut, "/api/v1/namespaces/ns1/teams/platform", bytes.NewBufferString(updateBody))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/ns1/teams", nil)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var list types.TeamListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if list.Total != 1 || list.Teams[0].DisplayName != "Platform Updated" {
		t.Fatalf("unexpected list response: %+v", list)
	}
}
