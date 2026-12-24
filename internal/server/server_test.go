// Copyright Contributors to the kubeadp project

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/httprate"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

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
