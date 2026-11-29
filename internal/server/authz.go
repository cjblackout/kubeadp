// Copyright Contributors to the KubeOpenCode project

package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	authmiddleware "github.com/kubeopencode/kubeopencode/internal/server/middleware"
)

// AuthzRule defines the Kubernetes RBAC permission required for a REST endpoint.
type AuthzRule struct {
	Method      string
	Pattern     string
	Resource    string
	Verb        string
	Subresource string
}

// RouteAuthzTable maps REST endpoints (method + route pattern) to Kubernetes RBAC
// resource, verb, and subresource in the kubeopencode.io group.
var RouteAuthzTable = []AuthzRule{
	// Info endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/info", Resource: "kubeopencodeconfigs", Verb: "get"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces", Resource: "tasks", Verb: "list"},

	// Task endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/tasks", Resource: "tasks", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/", Resource: "tasks", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/", Resource: "tasks", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}", Resource: "tasks", Verb: "get"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}", Resource: "tasks", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/stop", Resource: "tasks", Verb: "update", Subresource: "stop"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/logs", Resource: "tasks", Verb: "get", Subresource: "logs"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/session", Resource: "tasks", Verb: "get", Subresource: "session"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/session/messages", Resource: "tasks", Verb: "get", Subresource: "session"},

	// Task actions
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/retry", Resource: "tasks", Verb: "update", Subresource: "retry"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/kill", Resource: "tasks", Verb: "update", Subresource: "kill"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/commit", Resource: "tasks", Verb: "update", Subresource: "commit"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/discard", Resource: "tasks", Verb: "update", Subresource: "discard"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/clean", Resource: "tasks", Verb: "update", Subresource: "clean"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/review", Resource: "tasks", Verb: "update", Subresource: "review"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/message", Resource: "tasks", Verb: "update", Subresource: "message"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/interrupt", Resource: "tasks", Verb: "update", Subresource: "interrupt"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/pause", Resource: "tasks", Verb: "update", Subresource: "pause"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/resume", Resource: "tasks", Verb: "update", Subresource: "resume"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/unrevert", Resource: "tasks", Verb: "update", Subresource: "unrevert"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/compact", Resource: "tasks", Verb: "update", Subresource: "compact"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/fork", Resource: "tasks", Verb: "update", Subresource: "fork"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/revert", Resource: "tasks", Verb: "update", Subresource: "revert"},

	// Task inspections
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/export", Resource: "tasks", Verb: "get", Subresource: "export"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/diff", Resource: "tasks", Verb: "get", Subresource: "diff"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/files", Resource: "tasks", Verb: "get", Subresource: "files"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/cat", Resource: "tasks", Verb: "get", Subresource: "files"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/job-log", Resource: "tasks", Verb: "get", Subresource: "logs"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/events", Resource: "tasks", Verb: "get", Subresource: "events"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/todo", Resource: "tasks", Verb: "get", Subresource: "todo"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/tasks/{name}/permissions", Resource: "tasks", Verb: "get", Subresource: "permissions"},

	// CronTask endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/crontasks", Resource: "crontasks", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/crontasks/", Resource: "crontasks", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/crontasks/", Resource: "crontasks", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/crontasks/{name}", Resource: "crontasks", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/crontasks/{name}", Resource: "crontasks", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/crontasks/{name}", Resource: "crontasks", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/crontasks/{name}/suspend", Resource: "crontasks", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/crontasks/{name}/resume", Resource: "crontasks", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/crontasks/{name}/trigger", Resource: "crontasks", Verb: "create", Subresource: "trigger"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/crontasks/{name}/history", Resource: "crontasks", Verb: "get"},

	// AgentTemplate endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/agenttemplates", Resource: "agenttemplates", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/", Resource: "agenttemplates", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/", Resource: "agenttemplates", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/{name}", Resource: "agenttemplates", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/{name}", Resource: "agenttemplates", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/{name}", Resource: "agenttemplates", Verb: "delete"},

	// AgentSession endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/agentsessions", Resource: "agentsessions", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/", Resource: "agentsessions", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/", Resource: "agentsessions", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}", Resource: "agentsessions", Verb: "get"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}", Resource: "agentsessions", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/start", Resource: "agentsessions", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/stop", Resource: "agentsessions", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/restart", Resource: "agentsessions", Verb: "update"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/log", Resource: "agentsessions", Verb: "get", Subresource: "logs"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/message", Resource: "agentsessions", Verb: "update", Subresource: "input"},

	// Config endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/config", Resource: "kubeopencodeconfigs", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/config", Resource: "kubeopencodeconfigs", Verb: "update"},

	// Registry endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/registries", Resource: "registries", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/registries/", Resource: "registries", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/registries/", Resource: "registries", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/registries/{name}", Resource: "registries", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/registries/{name}", Resource: "registries", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/registries/{name}", Resource: "registries", Verb: "delete"},

	// Agent endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/agents", Resource: "agents", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/", Resource: "agents", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/", Resource: "agents", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}", Resource: "agents", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}", Resource: "agents", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}", Resource: "agents", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/suspend", Resource: "agents", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/resume", Resource: "agents", Verb: "update"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/share", Resource: "agents", Verb: "get", Subresource: "share"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/share", Resource: "agents", Verb: "update", Subresource: "share"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/share", Resource: "agents", Verb: "update", Subresource: "share"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/terminal", Resource: "agents", Verb: "create", Subresource: "terminal"},

	// Agent worker proxy endpoints (reads)
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/info", Resource: "agents", Verb: "get", Subresource: "worker/info"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities", Resource: "agents", Verb: "get", Subresource: "worker/capabilities"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/models", Resource: "agents", Verb: "get", Subresource: "worker/models"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/quota", Resource: "agents", Verb: "get", Subresource: "worker/quota"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/projects", Resource: "agents", Verb: "get", Subresource: "worker/projects"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs", Resource: "agents", Verb: "get", Subresource: "worker/jobs"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status", Resource: "agents", Verb: "get", Subresource: "worker/auth"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/status", Resource: "agents", Verb: "get", Subresource: "worker/auth"},

	// Agent worker proxy endpoints (mutations)
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/enable", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/disable", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/gc", Resource: "agents", Verb: "update", Subresource: "worker/maintenance"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/init", Resource: "agents", Verb: "update", Subresource: "worker/maintenance"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair", Resource: "agents", Verb: "update", Subresource: "worker/jobs"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobsets/{id}/end", Resource: "agents", Verb: "update", Subresource: "worker/jobs"},
}

var routeAuthzIndex = func() map[string]AuthzRule {
	idx := make(map[string]AuthzRule, len(RouteAuthzTable))
	for _, r := range RouteAuthzTable {
		idx[r.Method+" "+r.Pattern] = r
	}
	return idx
}()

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
func CheckSubjectAccessReview(ctx context.Context, clientset kubernetes.Interface, namespace, resource, verb, subresource string) (bool, error) {
	userInfo := authmiddleware.GetUserInfo(ctx)
	if userInfo == nil {
		// If auth is disabled or anonymous allowed, allow
		return true, nil
	}

	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			UID:    userInfo.UID,
			Groups: userInfo.Groups,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace:   namespace,
				Verb:        verb,
				Group:       "kubeopencode.io",
				Resource:    resource,
				Subresource: subresource,
			},
		},
	}

	res, err := clientset.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return false, fmt.Errorf("failed to evaluate SubjectAccessReview: %w", err)
	}

	return res.Status.Allowed, nil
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
		if namespace != "" {
			http.Error(w, fmt.Sprintf("Forbidden: missing permission %s on %s (kubeopencode.io) in namespace %s", verb, perm, namespace), http.StatusForbidden)
		} else {
			http.Error(w, fmt.Sprintf("Forbidden: missing permission %s on %s (kubeopencode.io)", verb, perm), http.StatusForbidden)
		}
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
