// Copyright Contributors to the kubeadp project

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"k8s.io/client-go/kubernetes"

	"github.com/cjblackout/kubeadp/internal/logging"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/rbauth"
)

// AuthzRule defines the Kubernetes RBAC permission required for a REST endpoint.
type AuthzRule struct {
	Method      string
	Pattern     string
	Resource    string
	Verb        string
	Subresource string
}

// RouteAuthzTable and the routeAuthzIndex are projections of the single route
// table in routes.go: every kRBAC row becomes an AuthzRule here. Because the
// authz middleware default-refuses any route whose rule is absent, a route
// with no right would refuse to serve (default deny stays).
//
// /api/v1/info and /api/v1/features intentionally have no kRBAC row: they are
// authenticated-only metadata endpoints (the auth middleware still 401s
// unauthenticated callers) and must not require cluster-scoped RBAC from a
// namespaced user. The A2A mesh POST routes are own-token (self-authenticating)
// and likewise carry no RBAC row.
//
// The job-create route is mounted at both forms on top of the auth chain. Its
// trailing-slash form carries a jobs/create kRBAC row that documents the
// contract, which the handler enforces itself (runAwareJobCreate authorizes
// runs and users); the plain no-slash form is own-token. Because both are
// self-authenticating they are mounted without the authz middleware, so the
// default-deny rule does not apply to them.

// LookupAuthzRule returns the AuthzRule for a given HTTP method and chi route pattern.
func LookupAuthzRule(method, pattern string) (AuthzRule, bool) {
	if rule, ok := routeAuthzIndex[method+" "+pattern]; ok {
		return rule, true
	}
	// chi reports a subrouter root as "/x" or "/x/" depending on the request
	// path; the table lists collection routes with the trailing slash.
	if strings.HasSuffix(pattern, "/") {
		rule, ok := routeAuthzIndex[method+" "+strings.TrimSuffix(pattern, "/")]
		return rule, ok
	}
	rule, ok := routeAuthzIndex[method+" "+pattern+"/"]
	return rule, ok
}

// CheckSubjectAccessReview performs a SubjectAccessReview check for the current user.
// Returns true if allowed (or if auth is disabled / anonymous), or false with an error if the SAR call fails.
// The check itself lives in the rbauth package so handlers can share it without an import cycle.
func CheckSubjectAccessReview(ctx context.Context, clientset kubernetes.Interface, namespace, resource, verb, subresource string) (bool, error) {
	return rbauth.CheckSubjectAccessReview(ctx, clientset, namespace, resource, verb, subresource)
}

// RequireSubjectAccess ensures the user has permission to perform verb on resource in namespace.
func RequireSubjectAccess(w http.ResponseWriter, r *http.Request, clientset kubernetes.Interface, namespace, resource, verb, subresource string) bool {
	allowed, err := CheckSubjectAccessReview(r.Context(), clientset, namespace, resource, verb, subresource)
	if err != nil {
		http.Error(w, fmt.Sprintf("Authorization check failed: %v", err), http.StatusInternalServerError)
		return false
	}
	if !allowed {
		perm := resource
		if subresource != "" {
			perm = resource + "/" + subresource
		}
		var message string
		if namespace != "" {
			message = fmt.Sprintf("Forbidden: missing permission %s on %s (kubeadp.io) in namespace %s", verb, perm, namespace)
		} else {
			message = fmt.Sprintf("Forbidden: missing permission %s on %s (kubeadp.io)", verb, perm)
		}
		// A 4xx refusal is info, not an error: the caller's problem, with the
		// user, the resource and the verb named. Repeated identical refusals
		// from the same caller for the same permission are grouped by the
		// repetition control: one line per (caller, reason), not one per
		// request.
		user := authmiddleware.GetUserInfo(r.Context()).Username
		logging.Grouped(logging.Base().WithValues("method", r.Method, "route", logging.Route(r)), logging.LevelInfo, "refusal:"+user+"/"+perm,
			"refuse the request: the caller is not allowed",
			errors.New(message),
			logging.Object("Request", namespace, perm),
			logging.Str("user", user),
			logging.Str("verb", verb), logging.Int("status", http.StatusForbidden), logging.Action("ignored"))
		http.Error(w, message, http.StatusForbidden)
		return false
	}
	return true
}

// authzMiddleware enforces the RouteAuthzTable rule for the matched chi route.
// It must be registered inside the route or via a post-match wrapper; in chi,
// we wrap each handler with RequireAuthz(clientset) or use a table-driven middleware.
func (s *Server) authzMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rctx := chi.RouteContext(r.Context())
		pattern := rctx.RoutePattern()
		rule, ok := LookupAuthzRule(r.Method, pattern)
		if !ok {
			http.Error(w, fmt.Sprintf("Forbidden: no authorization rule for %s %s", r.Method, pattern), http.StatusForbidden)
			return
		}
		ns := chi.URLParam(r, "namespace")
		if !RequireSubjectAccess(w, r, s.clientset, ns, rule.Resource, rule.Verb, rule.Subresource) {
			return
		}
		next.ServeHTTP(w, r)
	})
}
