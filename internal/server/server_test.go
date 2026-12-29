// Copyright Contributors to the kubeadp project

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/httprate"
	authv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	kubetesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/server/handlers"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

func TestCORSAllowMethodsIncludesPatch(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	h := corsMiddleware([]string{"*"})(next)

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/config", nil)
	req.Header.Set("Origin", "https://example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want %d", rec.Code, http.StatusNoContent)
	}
	methods := rec.Header().Get("Access-Control-Allow-Methods")
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		if !strings.Contains(methods, m) {
			t.Errorf("Access-Control-Allow-Methods %q does not include %s", methods, m)
		}
	}
}

func TestShareRateLimit(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := httprate.LimitByIP(shareRequestsPerMinute, time.Minute)(next)

	seenOK := 0
	seen429 := 0
	req := httptest.NewRequest(http.MethodGet, "/s/x/info", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	for i := 0; i < 60+10; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		switch rec.Code {
		case http.StatusOK:
			seenOK++
		case http.StatusTooManyRequests:
			seen429++
			if rec.Header().Get("Retry-After") == "" {
				t.Errorf("429 response must carry a Retry-After header")
			}
		default:
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}
	if seenOK != 60 {
		t.Errorf("expected exactly 60 requests to pass, got %d", seenOK)
	}
	if seen429 != 10 {
		t.Errorf("expected 10 requests to be rejected, got %d", seen429)
	}

	// A different client is independent of the first.
	rec := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/s/x/info", nil)
	req2.RemoteAddr = "192.0.2.20:1234"
	h.ServeHTTP(rec, req2)
	if rec.Code != http.StatusOK {
		t.Errorf("a fresh client should not be rate limited, got %d", rec.Code)
	}
}

func TestImpersonationSharesRESTMapper(t *testing.T) {
	s := &Server{restConfig: &rest.Config{Host: "http://localhost"}}

	var first, second meta.RESTMapper
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		impersonated := r.Context().Value(handlers.ClientContextKey{}).(client.Client)
		if first == nil {
			first = impersonated.RESTMapper()
		} else {
			second = impersonated.RESTMapper()
		}
		w.WriteHeader(http.StatusOK)
	})
	h := s.impersonationMiddleware(next)

	do := func() {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/jobs", nil)
		r = r.WithContext(context.WithValue(r.Context(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{Username: "alice"}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}

	// Two separate requests for the same (impersonated) user: the REST mapper
	// that backs their clients must be the same instance, so API resource
	// discovery runs once instead of on every request. A fresh mapper per
	// request would repeat the discovery round-trip against the API server.
	do()
	do()

	if first == nil {
		t.Fatal("expected an impersonated client with a REST mapper")
	}
	if first != second {
		t.Fatal("REST mapper changed between requests; discovery would repeat per request")
	}
}

func TestRunAwareJobCreate_ImpersonatesRunServiceAccount(t *testing.T) {
	var gotMethod, gotPath, gotUser string
	var gotGroups []string
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotUser = r.Header.Get("Impersonate-User")
		gotGroups = r.Header.Values("Impersonate-Group")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(&kubeadpv1alpha1.Job{
			TypeMeta:   metav1.TypeMeta{APIVersion: kubeadpv1alpha1.GroupVersion.String(), Kind: "Job"},
			ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "ns"},
		})
	}))
	defer apiServer.Close()

	cr := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(
		&kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "team-o", Namespace: "ns"}},
		&kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "team-w", Namespace: "ns"}},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "ns"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-o"},
			},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "ns"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef:  &kubeadpv1alpha1.TeamReference{Name: "team-w"},
				Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			},
		},
		&kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "sess", Namespace: "ns"},
			Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"}},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "orch-pod",
				Namespace: "ns",
				UID:       "orch-pod-uid",
				Labels:    map[string]string{"kubeadp.io/agent": "orch"},
			},
		},
		&kubeadpv1alpha1.A2APolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "allow-start", Namespace: "ns"},
			Spec: kubeadpv1alpha1.A2APolicySpec{
				Rules: []kubeadpv1alpha1.A2APolicyRule{
					{
						Name:    "orch-start",
						Effect:  kubeadpv1alpha1.A2APolicyEffectAllow,
						From:    &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-o"},
						To:      &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-w"},
						Actions: []kubeadpv1alpha1.A2APolicyAction{kubeadpv1alpha1.A2APolicyAction(a2a.ActionJobsStart)},
					},
				},
			},
		},
	).Build()

	saName := a2a.SessionSAName("sess")
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		tr := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview).DeepCopy()
		tr.Status = authv1.TokenReviewStatus{
			Authenticated: true,
			User: authv1.UserInfo{
				Username: "system:serviceaccount:ns:" + saName,
				Extra: map[string]authv1.ExtraValue{
					"authentication.kubernetes.io/pod-name": {"orch-pod"},
					"authentication.kubernetes.io/pod-uid":  {"orch-pod-uid"},
				},
			},
			Audiences: []string{a2a.DefaultMeshAudience},
		}
		return true, tr, nil
	})
	cs.PrependReactor("create", "subjectaccessreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		sar := action.(kubetesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview).DeepCopy()
		sar.Status = authzv1.SubjectAccessReviewStatus{Allowed: true}
		return true, sar, nil
	})

	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{kubeadpv1alpha1.GroupVersion})
	mapper.Add(kubeadpv1alpha1.GroupVersion.WithKind("Job"), meta.RESTScopeNamespace)

	s := &Server{
		k8sClient:  cr,
		clientset:  cs,
		restConfig: &rest.Config{Host: apiServer.URL},
		a2aStore:   a2a.NewBundleStore(),
		restMapper: mapper,
	}
	// Mark restMapperOnce as done so buildImpersonatedClients uses the test mapper.
	s.restMapperOnce.Do(func() {})

	jh := handlers.NewJobHandlerWithClusterDomain(cr, "cluster.local").WithMesh(cs, s.a2aStore, cr)
	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/jobs", s.runAwareJobCreate(jh, authmiddleware.AuthConfig{Enabled: true}))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/ns/jobs", strings.NewReader(`{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"}}`))
	req.Header.Set("Authorization", "Bearer mesh-token")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body = %s", rec.Code, rec.Body.String())
	}
	wantUser := "system:serviceaccount:ns:" + saName
	if gotMethod != http.MethodPost || !strings.HasSuffix(gotPath, "/namespaces/ns/jobs") {
		t.Fatalf("api request = %s %s, want POST .../namespaces/ns/jobs", gotMethod, gotPath)
	}
	if gotUser != wantUser {
		t.Fatalf("Impersonate-User = %q, want %q", gotUser, wantUser)
	}
	wantGroups := map[string]bool{
		"system:serviceaccounts":    true,
		"system:serviceaccounts:ns": true,
		"system:authenticated":      true,
	}
	for _, g := range gotGroups {
		delete(wantGroups, g)
	}
	if len(wantGroups) > 0 {
		t.Fatalf("missing Impersonate-Group entries: %v (got %v)", wantGroups, gotGroups)
	}
}

func TestJobCreateSharesAPIRateLimitWithV1Group(t *testing.T) {
	cr := ctrlfake.NewClientBuilder().WithScheme(scheme).Build()
	cs := fake.NewSimpleClientset()

	entered := make(chan struct{})
	release := make(chan struct{})
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-release
		tr := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview).DeepCopy()
		tr.Status = authv1.TokenReviewStatus{Authenticated: false}
		return true, tr, nil
	})

	s := &Server{
		opts:      Options{AuthEnabled: true, APIRateLimit: 1},
		k8sClient: cr,
		clientset: cs,
		a2aStore:  a2a.NewBundleStore(),
	}
	router := s.setupRoutes()

	done := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/ns/jobs", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer user-token")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		done <- rec.Code
	}()

	<-entered
	// While the job-create request holds the single APIRateLimit slot, a
	// request to another /api/v1 route must be rejected by the same throttle.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/info", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	close(release)
	<-done

	if rec2.Code != http.StatusServiceUnavailable && rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("/api/v1/info status while job-create holds throttle = %d, want 503 or 429", rec2.Code)
	}
}

func TestRunAwareJobCreate_UserChainKeepsAuth(t *testing.T) {
	cr := ctrlfake.NewClientBuilder().WithScheme(scheme).Build()
	cs := fake.NewSimpleClientset()
	s := &Server{
		opts:      Options{AuthEnabled: true},
		k8sClient: cr,
		clientset: cs,
		a2aStore:  a2a.NewBundleStore(),
	}
	router := s.setupRoutes()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/ns/jobs", strings.NewReader(`{"description":"d","project":"default","model":"m","agentRef":{"name":"worker"}}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/v1/namespaces/ns/jobs status = %d, want 401", rec.Code)
	}
}
