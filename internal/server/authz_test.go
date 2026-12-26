// Copyright Contributors to the kubeadp project

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

func newTestServerWithSAR(allowedFn func(ra *authzv1.ResourceAttributes) bool) *Server {
	clientset := fake.NewSimpleClientset()
	clientset.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		createAction := action.(k8stesting.CreateAction)
		sar := createAction.GetObject().(*authzv1.SubjectAccessReview)
		allowed := allowedFn(sar.Spec.ResourceAttributes)
		sar.Status.Allowed = allowed
		return true, sar, nil
	})

	s := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(s)
	k8sClient := ctrlfake.NewClientBuilder().WithScheme(s).Build()

	return &Server{
		clientset:     clientset,
		k8sClient:     k8sClient,
		restConfig:    &rest.Config{Host: "http://localhost"},
		clusterDomain: "cluster.local",
	}
}

func TestRouteAuthzTable(t *testing.T) {
	if len(RouteAuthzTable) == 0 {
		t.Fatal("RouteAuthzTable must not be empty")
	}

	for _, rule := range RouteAuthzTable {
		t.Run(rule.Method+" "+rule.Pattern, func(t *testing.T) {
			got, ok := LookupAuthzRule(rule.Method, rule.Pattern)
			if !ok {
				t.Fatalf("LookupAuthzRule(%q, %q) returned false", rule.Method, rule.Pattern)
			}
			if got != rule {
				t.Fatalf("LookupAuthzRule(%q, %q) = %+v, want %+v", rule.Method, rule.Pattern, got, rule)
			}
		})
	}
}

func TestLookupAuthzRule_A2ADirectory(t *testing.T) {
	rule, ok := LookupAuthzRule(http.MethodGet, "/api/v1/a2a/v1/directory")
	if !ok {
		t.Fatal("expected RouteAuthzTable entry for GET /api/v1/a2a/v1/directory")
	}
	if rule.Resource != "agents" || rule.Verb != "list" {
		t.Fatalf("got %+v, want Resource=agents Verb=list", rule)
	}
}

// Point 3: the cluster-role routes gate on the "clusterroles" resource (what
// the chart grants), not on "roles".
func TestLookupAuthzRule_ClusterRolesUseClusterRolesResource(t *testing.T) {
	cases := []struct {
		method, pattern, sub string
	}{
		{http.MethodGet, "/api/v1/clusterroles", ""},
		{http.MethodPost, "/api/v1/clusterroles", ""},
		{http.MethodGet, "/api/v1/clusterroles/{name}", ""},
		{http.MethodPut, "/api/v1/clusterroles/{name}", ""},
		{http.MethodDelete, "/api/v1/clusterroles/{name}", ""},
		{http.MethodPost, "/api/v1/clusterroles/{name}/available", "available"},
	}
	for _, c := range cases {
		rule, ok := LookupAuthzRule(c.method, c.pattern)
		if !ok {
			t.Fatalf("expected RouteAuthzTable entry for %s %s", c.method, c.pattern)
		}
		if rule.Resource != "clusterroles" {
			t.Fatalf("%s %s: got Resource=%q, want %q", c.method, c.pattern, rule.Resource, "clusterroles")
		}
		if rule.Subresource != c.sub {
			t.Fatalf("%s %s: got Subresource=%q, want %q", c.method, c.pattern, rule.Subresource, c.sub)
		}
	}
}

func TestRequireSubjectAccess_AnonymousAllowed(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	clientset.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		t.Fatal("SAR should not be called when userInfo is nil (anonymous/auth-disabled)")
		return false, nil, nil
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/jobs", nil)
	rec := httptest.NewRecorder()
	if !RequireSubjectAccess(rec, req, clientset, "default", "jobs", "list", "") {
		t.Fatal("expected anonymous request to be allowed")
	}
}

func TestRequireSubjectAccess_AllowedAndDenied(t *testing.T) {
	for _, rule := range RouteAuthzTable {
		t.Run("allowed/"+rule.Method+"_"+rule.Pattern, func(t *testing.T) {
			clientset := fake.NewSimpleClientset()
			clientset.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
				sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
				ra := sar.Spec.ResourceAttributes
				sar.Status.Allowed = ra.Group == "kubeadp.io" &&
					ra.Resource == rule.Resource &&
					ra.Verb == rule.Verb &&
					ra.Subresource == rule.Subresource
				return true, sar, nil
			})

			ctx := context.WithValue(context.Background(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{
				Username: "alice",
			})
			req := httptest.NewRequest(rule.Method, "/test", nil).WithContext(ctx)
			rec := httptest.NewRecorder()
			if !RequireSubjectAccess(rec, req, clientset, "default", rule.Resource, rule.Verb, rule.Subresource) {
				t.Fatalf("expected allowed for %+v", rule)
			}
		})

		t.Run("denied/"+rule.Method+"_"+rule.Pattern, func(t *testing.T) {
			clientset := fake.NewSimpleClientset()
			clientset.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
				sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
				sar.Status.Allowed = false
				return true, sar, nil
			})

			ctx := context.WithValue(context.Background(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{
				Username: "alice",
			})
			req := httptest.NewRequest(rule.Method, "/test", nil).WithContext(ctx)
			rec := httptest.NewRecorder()
			if RequireSubjectAccess(rec, req, clientset, "default", rule.Resource, rule.Verb, rule.Subresource) {
				t.Fatalf("expected denied for %+v", rule)
			}
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(body, rule.Resource) || !strings.Contains(body, rule.Verb) {
				t.Fatalf("403 body %q should name missing permission (%s %s)", body, rule.Verb, rule.Resource)
			}
			if rule.Subresource != "" && !strings.Contains(body, rule.Subresource) {
				t.Fatalf("403 body %q should name missing subresource %q", body, rule.Subresource)
			}
		})
	}
}

func TestHandlerAuthz_DeniedReturns403(t *testing.T) {
	srv := newTestServerWithSAR(func(ra *authzv1.ResourceAttributes) bool {
		return false
	})
	router := srv.setupRoutes()

	paths := []struct {
		method string
		path   string
		want   string
	}{
		{http.MethodGet, "/api/v1/jobs", "jobs"},
		{http.MethodPost, "/api/v1/namespaces/default/jobs/my-job/kill", "jobs/kill"},
		{http.MethodPost, "/api/v1/namespaces/default/cronjobs/my-cron/trigger", "cronjobs/trigger"},
		{http.MethodGet, "/api/v1/namespaces/default/agents/my-agent/worker/jobs", "agents/worker/jobs"},
		{http.MethodPost, "/api/v1/namespaces/default/agents/my-agent/worker/gc", "agents/worker/maintenance"},
		{http.MethodGet, "/api/v1/namespaces/default/agents/my-agent/terminal", "agents/terminal"},
		{http.MethodPost, "/api/v1/namespaces/default/agentsessions/my-sess/share", "agentsessions/share"},
		{http.MethodPost, "/api/v1/namespaces/default/agentsessions/my-sess/message", "agentsessions/input"},
		{http.MethodGet, "/api/v1/namespaces/default/agentsessions/my-sess/log", "agentsessions/logs"},
		{http.MethodGet, "/api/v1/system/logs", "kubeadpconfigs/logs"},
		{http.MethodGet, "/api/v1/system/logs/my-release-server-0", "kubeadpconfigs/logs"},
	}

	for _, tc := range paths {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{
				Username: "bob",
			})
			req := httptest.NewRequest(tc.method, tc.path, nil).WithContext(ctx)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s: status = %d, want 403 (body: %s)", tc.method, tc.path, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("%s %s: body %q does not contain %q", tc.method, tc.path, rec.Body.String(), tc.want)
			}
		})
	}
}

func TestMetadataEndpointsNeedNoClusterScope(t *testing.T) {
	// /api/v1/info and /api/v1/features are authenticated-only metadata
	// endpoints: they must be reachable by a namespaced user whose RBAC never
	// grants a cluster-scoped kubeadpconfigs get. A deny-all SAR therefore must
	// not block them for an authenticated caller.
	srv := newTestServerWithSAR(func(ra *authzv1.ResourceAttributes) bool {
		return false
	})
	router := srv.setupRoutes()

	paths := []string{"/api/v1/info", "/api/v1/features"}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{
				Username: "namespaced-user",
			})
			req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s: status = %d, want 200 (body: %s)", path, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestLookupAuthzRuleTrailingSlash(t *testing.T) {
	for _, pat := range []string{"/api/v1/namespaces/{namespace}/jobs", "/api/v1/namespaces/{namespace}/jobs/"} {
		rule, ok := LookupAuthzRule(http.MethodGet, pat)
		if !ok || rule.Resource != "jobs" || rule.Verb != "list" {
			t.Fatalf("pattern %q: got %+v ok=%v", pat, rule, ok)
		}
		rule, ok = LookupAuthzRule(http.MethodPost, pat)
		if !ok || rule.Verb != "create" {
			t.Fatalf("pattern %q POST: got %+v ok=%v", pat, rule, ok)
		}
	}
}
