// Copyright Contributors to the kubeadp project
package server

// This file records the router-level behavior that must not change whatever
// internals the route table refactor takes: unknown API paths are refused by
// the /api/v1 surface (401 anonymous, 404 logged in), a collection answers
// both with and without the trailing slash under the same RBAC right, and the
// three /s/{token} share routes share one per-IP rate limit. It is
// self-contained (its own server helper) so it can run unchanged against the
// router before and after the refactor.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	authv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// surfaceServer builds a server whose SAR and TokenReview reactors are wired
// so authentication and authorization answers can be exercised. The token
// "valid-token" authenticates as user "bob"; allowedFn decides every
// SubjectAccessReview outcome.
func surfaceServer(allowedFn func(ra *authzv1.ResourceAttributes) bool, opts Options) *Server {
	clientset := fake.NewSimpleClientset()
	clientset.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		sar.Status.Allowed = allowedFn(sar.Spec.ResourceAttributes)
		return true, sar, nil
	})
	clientset.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		tr := action.(k8stesting.CreateAction).GetObject().(*authv1.TokenReview)
		if tr.Spec.Token == "valid-token" {
			tr.Status.Authenticated = true
			tr.Status.User = authv1.UserInfo{Username: "bob"}
		}
		return true, tr, nil
	})
	s := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(s)
	k8sClient := ctrlfake.NewClientBuilder().WithScheme(s).Build()
	return &Server{
		opts:          opts,
		clientset:     clientset,
		k8sClient:     k8sClient,
		restConfig:    &rest.Config{Host: "http://localhost"},
		clusterDomain: "cluster.local",
	}
}

func surfaceLogin(req *http.Request) *http.Request {
	req.Header.Set("Authorization", "Bearer valid-token")
	return req
}

func surf(router http.Handler, method, path string, login bool) int {
	req := httptest.NewRequest(method, path, nil)
	if login {
		req = surfaceLogin(req)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec.Code
}

// surfUser runs a request carrying the given request context (used to inject
// an authenticated user without going through the auth middleware).
func surfUser(ctx context.Context, router http.Handler, method, path string) int {
	req := httptest.NewRequest(method, path, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec.Code
}

// TestSurfaceUnknownAPIPaths: the /api/v1 router owns everything below
// /api/v1, so a path in no row and a wrong method on a real path are refused
// by the API surface and never served the console HTML: 401 without a login,
// 404 with one.
func TestSurfaceUnknownAPIPaths(t *testing.T) {
	router := surfaceServer(func(ra *authzv1.ResourceAttributes) bool { return false }, Options{AuthEnabled: true}).setupRoutes()

	for _, c := range []struct {
		method, path        string
		wantAnon, wantLogin int
	}{
		{http.MethodGet, "/api/v1/does-not-exist", http.StatusUnauthorized, http.StatusNotFound},  // a typo in an API call
		{http.MethodDelete, "/api/v1/info", http.StatusUnauthorized, http.StatusMethodNotAllowed}, // a wrong method: 405
	} {
		if got := surf(router, c.method, c.path, false); got != c.wantAnon {
			t.Errorf("%s %s (anonymous): status = %d, want %d", c.method, c.path, got, c.wantAnon)
		}
		if got := surf(router, c.method, c.path, true); got != c.wantLogin {
			t.Errorf("%s %s (logged in): status = %d, want %d", c.method, c.path, got, c.wantLogin)
		}
	}
}

// TestSurfaceCollectionsBothSlashForms: a collection answers both with and
// without the trailing slash, under the same RBAC right. Every namespace
// collection of the table is checked (deny-all makes each answer 403); the
// public share page answers both forms equally.
func TestSurfaceCollectionsBothSlashForms(t *testing.T) {
	srv := surfaceServer(func(ra *authzv1.ResourceAttributes) bool { return false }, Options{})
	router := srv.setupRoutes()
	ctx := context.WithValue(context.Background(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{Username: "bob"})

	collections := []struct {
		method, path string
		rbac         bool
	}{
		{http.MethodGet, "/api/v1/namespaces/ns/jobs", true},
		{http.MethodGet, "/api/v1/namespaces/ns/cronjobs", true},
		{http.MethodPost, "/api/v1/namespaces/ns/cronjobs", true},
		{http.MethodGet, "/api/v1/namespaces/ns/agenttemplates", true},
		{http.MethodPost, "/api/v1/namespaces/ns/agenttemplates", true},
		{http.MethodGet, "/api/v1/namespaces/ns/agentsessions", true},
		{http.MethodPost, "/api/v1/namespaces/ns/agentsessions", true},
		{http.MethodGet, "/api/v1/namespaces/ns/teams", true},
		{http.MethodPost, "/api/v1/namespaces/ns/teams", true},
		{http.MethodGet, "/api/v1/namespaces/ns/a2apolicies", true},
		{http.MethodPost, "/api/v1/namespaces/ns/a2apolicies", true},
		{http.MethodGet, "/api/v1/namespaces/ns/agents", true},
		{http.MethodPost, "/api/v1/namespaces/ns/agents", true},
		{http.MethodGet, "/api/v1/namespaces/ns/projects", true},
		{http.MethodPost, "/api/v1/namespaces/ns/projects", true},
		{http.MethodGet, "/api/v1/namespaces/ns/roles", true},
		{http.MethodPost, "/api/v1/namespaces/ns/roles", true},
		{http.MethodGet, "/s/token", false},
	}

	for _, c := range collections {
		noSlash := surfUser(ctx, router, c.method, c.path)
		withSlash := surfUser(ctx, router, c.method, c.path+"/")
		if noSlash != withSlash {
			t.Errorf("%s %s vs %s/: status = %d vs %d, want the same answer", c.method, c.path, c.path, noSlash, withSlash)
			continue
		}
		if c.rbac && noSlash != http.StatusForbidden {
			t.Errorf("%s %s (denied caller): status = %d, want 403", c.method, c.path, noSlash)
		}
	}
}

// TestSurfaceShareLimitsSharedAcrossRoutes: a token scan of the three share
// routes must be limited as one budget, not three independent ones. Spreading
// more than the per-IP per-minute allowance across the page, info and
// terminal routes from one address must trip a single shared limiter (429);
// if each route had its own limiter, no single one would be exhausted.
func TestSurfaceShareLimitsSharedAcrossRoutes(t *testing.T) {
	router := surfaceServer(func(ra *authzv1.ResourceAttributes) bool { return true }, Options{}).setupRoutes()

	const clientIP = "198.51.100.77:12345"
	routes := []string{"/s/abc", "/s/abc/info", "/s/abc/terminal"}

	first429 := -1
	for i := 0; i < shareRequestsPerMinute+5; i++ {
		req := httptest.NewRequest(http.MethodGet, routes[i%len(routes)], nil)
		req.RemoteAddr = clientIP
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			first429 = i
			break
		}
	}
	if first429 < 0 {
		t.Fatalf("share routes did not share one rate limiter: %d requests spread over %d routes produced no 429",
			shareRequestsPerMinute+5, len(routes))
	}
	if first429 <= shareRequestsPerMinute/len(routes) {
		t.Fatalf("unexpected early 429 at request %d (wanted the shared budget to hold)", first429)
	}
}
