// Copyright Contributors to the kubeadp project

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/cjblackout/kubeadp/internal/logging"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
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
// resource, verb, and subresource in the kubeadp.io group.
var RouteAuthzTable = []AuthzRule{
	// Info endpoints. /api/v1/info and /api/v1/features are NOT listed here: they
	// are authenticated-only metadata endpoints (the auth middleware still 401s
	// unauthenticated callers) and must not require cluster-scoped RBAC from a
	// namespaced user.
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces", Resource: "jobs", Verb: "list"},

	// Job endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/jobs", Resource: "jobs", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/", Resource: "jobs", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/", Resource: "jobs", Verb: "create"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/name-preview", Resource: "jobs", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}", Resource: "jobs", Verb: "get"},
	{Method: http.MethodPatch, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}", Resource: "jobs", Verb: "update"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/access", Resource: "jobs", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}", Resource: "jobs", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/stop", Resource: "jobs", Verb: "update", Subresource: "stop"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/logs", Resource: "jobs", Verb: "get", Subresource: "logs"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/session", Resource: "jobs", Verb: "get", Subresource: "session"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/session/messages", Resource: "jobs", Verb: "get", Subresource: "session"},

	// Job actions
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/retry", Resource: "jobs", Verb: "update", Subresource: "retry"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/kill", Resource: "jobs", Verb: "update", Subresource: "kill"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/commit", Resource: "jobs", Verb: "update", Subresource: "commit"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/discard", Resource: "jobs", Verb: "update", Subresource: "discard"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/clean", Resource: "jobs", Verb: "update", Subresource: "clean"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/review", Resource: "jobs", Verb: "update", Subresource: "review"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/message", Resource: "jobs", Verb: "update", Subresource: "message"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/interrupt", Resource: "jobs", Verb: "update", Subresource: "interrupt"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/pause", Resource: "jobs", Verb: "update", Subresource: "pause"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/resume", Resource: "jobs", Verb: "update", Subresource: "resume"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/unrevert", Resource: "jobs", Verb: "update", Subresource: "unrevert"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/compact", Resource: "jobs", Verb: "update", Subresource: "compact"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/fork", Resource: "jobs", Verb: "update", Subresource: "fork"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/revert", Resource: "jobs", Verb: "update", Subresource: "revert"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/quota-override", Resource: "jobs", Verb: "update", Subresource: "quota-override"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/quota-override/right", Resource: "jobs", Verb: "get", Subresource: ""},

	// Job inspections
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/export", Resource: "jobs", Verb: "get", Subresource: "export"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/diff", Resource: "jobs", Verb: "get", Subresource: "diff"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/files", Resource: "jobs", Verb: "get", Subresource: "files"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/cat", Resource: "jobs", Verb: "get", Subresource: "files"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/job-log", Resource: "jobs", Verb: "get", Subresource: "logs"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/report", Resource: "jobs", Verb: "get", Subresource: "logs"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/events", Resource: "jobs", Verb: "get", Subresource: "events"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/todo", Resource: "jobs", Verb: "get", Subresource: "todo"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/jobs/{name}/permissions", Resource: "jobs", Verb: "get", Subresource: "permissions"},

	// CronJob endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/cronjobs", Resource: "cronjobs", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/", Resource: "cronjobs", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/", Resource: "cronjobs", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/{name}", Resource: "cronjobs", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/{name}", Resource: "cronjobs", Verb: "update"},
	{Method: http.MethodPatch, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/{name}", Resource: "cronjobs", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/{name}", Resource: "cronjobs", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/{name}/suspend", Resource: "cronjobs", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/{name}/resume", Resource: "cronjobs", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/{name}/trigger", Resource: "cronjobs", Verb: "create", Subresource: "trigger"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/cronjobs/{name}/history", Resource: "cronjobs", Verb: "get"},

	// AgentTemplate endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/agenttemplates", Resource: "agenttemplates", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/", Resource: "agenttemplates", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/", Resource: "agenttemplates", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/{name}", Resource: "agenttemplates", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/{name}", Resource: "agenttemplates", Verb: "update"},
	{Method: http.MethodPatch, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/{name}", Resource: "agenttemplates", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/agenttemplates/{name}", Resource: "agenttemplates", Verb: "delete"},

	// AgentSession endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/agentsessions", Resource: "agentsessions", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/", Resource: "agentsessions", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/", Resource: "agentsessions", Verb: "create"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/name-preview", Resource: "agentsessions", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}", Resource: "agentsessions", Verb: "get"},
	{Method: http.MethodPatch, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}", Resource: "agentsessions", Verb: "update"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/access", Resource: "agentsessions", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}", Resource: "agentsessions", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/start", Resource: "agentsessions", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/stop", Resource: "agentsessions", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/restart", Resource: "agentsessions", Verb: "update"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/log", Resource: "agentsessions", Verb: "get", Subresource: "logs"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/files", Resource: "agentsessions", Verb: "get", Subresource: "files"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/cat", Resource: "agentsessions", Verb: "get", Subresource: "files"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/message", Resource: "agentsessions", Verb: "update", Subresource: "input"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/terminal", Resource: "agentsessions", Verb: "get", Subresource: "terminal"},

	// Team endpoints (computed from Agents, AgentSessions and Jobs)
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/teams/", Resource: "agents", Verb: "list", Subresource: "teams"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/teams/{group}", Resource: "agents", Verb: "get", Subresource: "teams"},

	// Config endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/config", Resource: "kubeadpconfigs", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/config", Resource: "kubeadpconfigs", Verb: "update"},
	{Method: http.MethodPatch, Pattern: "/api/v1/config", Resource: "kubeadpconfigs", Verb: "update"},

	// System control-plane log endpoints (cluster-scoped; administrators only)
	{Method: http.MethodGet, Pattern: "/api/v1/system/logs", Resource: "kubeadpconfigs", Verb: "get", Subresource: "logs"},
	{Method: http.MethodGet, Pattern: "/api/v1/system/logs/{pod}", Resource: "kubeadpconfigs", Verb: "get", Subresource: "logs"},

	// Agent endpoints
	{Method: http.MethodGet, Pattern: "/api/v1/agents", Resource: "agents", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/", Resource: "agents", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/", Resource: "agents", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}", Resource: "agents", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}", Resource: "agents", Verb: "update"},
	{Method: http.MethodPatch, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}", Resource: "agents", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}", Resource: "agents", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/suspend", Resource: "agents", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/resume", Resource: "agents", Verb: "update"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/update-now", Resource: "agents", Verb: "update"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/share", Resource: "agentsessions", Verb: "get", Subresource: "share"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/share", Resource: "agentsessions", Verb: "update", Subresource: "share"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/agentsessions/{name}/share", Resource: "agentsessions", Verb: "update", Subresource: "share"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/terminal", Resource: "agents", Verb: "create", Subresource: "terminal"},

	// Agent provider quota v2 endpoints (subresource quota)
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/quota", Resource: "agents", Verb: "get", Subresource: "quota"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/quota/refresh", Resource: "agents", Verb: "update", Subresource: "quota"},

	// Agent worker proxy endpoints (reads)
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/info", Resource: "agents", Verb: "get", Subresource: "worker/info"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities", Resource: "agents", Verb: "get", Subresource: "worker/capabilities"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/models", Resource: "agents", Verb: "get", Subresource: "worker/models"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/quota", Resource: "agents", Verb: "get", Subresource: "worker/quota"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/projects", Resource: "agents", Verb: "get", Subresource: "worker/projects"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/pods", Resource: "agents", Verb: "get", Subresource: "pods"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs", Resource: "agents", Verb: "get", Subresource: "pods/log"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs", Resource: "agents", Verb: "get", Subresource: "worker/jobs"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs", Resource: "agents", Verb: "update", Subresource: "worker/jobs"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status", Resource: "agents", Verb: "get", Subresource: "worker/auth"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods", Resource: "agents", Verb: "get", Subresource: "worker/auth"},

	// Agent worker proxy endpoints (mutations)
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}", Resource: "agents", Verb: "update", Subresource: "worker/auth"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/gc", Resource: "agents", Verb: "update", Subresource: "worker/maintenance"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/init", Resource: "agents", Verb: "update", Subresource: "worker/maintenance"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair", Resource: "agents", Verb: "update", Subresource: "worker/jobs"},

	// Projects
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/projects", Resource: "projects", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/projects", Resource: "projects", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/projects/{name}", Resource: "projects", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/projects/{name}", Resource: "projects", Verb: "update"},
	{Method: http.MethodPatch, Pattern: "/api/v1/namespaces/{namespace}/projects/{name}", Resource: "projects", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/projects/{name}", Resource: "projects", Verb: "delete"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches", Resource: "projects", Verb: "get"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/projects/{name}/contexts/{context}", Resource: "projects", Verb: "get", Subresource: "contexts"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/teams", Resource: "teams", Verb: "create"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/teams/{group}", Resource: "teams", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/teams/{group}", Resource: "teams", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move", Resource: "teams", Verb: "update"},
	{Method: http.MethodGet, Pattern: "/api/v1/schemas/{kind}", Resource: "agents", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/references/{kind}", Resource: "agents", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/references/{kind}/{name}/keys", Resource: "agents", Verb: "list"},
	// StorageClasses are read with the server's client only after the handler
	// checks that the caller may create or update agents in the namespace.
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/storageclasses", Resource: "agents", Verb: "create"},

	// A2A mesh control plane. The directory is mounted outside the authz
	// middleware so daemons can present kubeadp-mesh tokens; this entry
	// documents the user/dashboard RBAC contract enforced by the handler itself
	// (agents "list").
	{Method: http.MethodGet, Pattern: "/api/v1/a2a/v1/directory", Resource: "agents", Verb: "list"},

	// A2A mesh control plane: the audit sink. The POST route is
	// mesh-token only (authenticated by the handler itself, like the
	// directory) and deliberately has no table entry. The GET route is the
	// user/dashboard read path; the handler enforces the same RBAC itself
	// (agents "get" on the "a2a/audit" subresource, cluster-wide or
	// per namespace) because it is mounted outside the authz middleware.
	{Method: http.MethodGet, Pattern: "/api/v1/a2a/v1/audit", Resource: "agents", Verb: "get", Subresource: "a2a/audit"},

	// A2A mesh control plane: messages and job worktree reads. Both POST
	// routes are mesh-token only (authenticated by the handlers themselves,
	// like the directory) and deliberately have no table entry: the server is
	// the central authority that applies the A2A policy and audits every row.

	// A2APolicies
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/a2apolicies/", Resource: "a2apolicies", Verb: "list"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/a2apolicies/{name}", Resource: "a2apolicies", Verb: "get"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/a2apolicies", Resource: "a2apolicies", Verb: "create"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/a2apolicies/{name}", Resource: "a2apolicies", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/a2apolicies/{name}", Resource: "a2apolicies", Verb: "delete"},
	// The console question "Can A message B?": reading a policy decision
	// requires the same permission as reading the policies themselves.
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/a2a/can-message", Resource: "a2apolicies", Verb: "get"},

	// Access
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/access/roles", Resource: "access", Verb: "list", Subresource: "roles"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/access/discovery", Resource: "access", Verb: "list", Subresource: "discovery"},

	// Roles and ClusterRoles (rbac.authorization.k8s.io). Reads and writes run
	// as the caller through the impersonated client, so no permission here can
	// let the server act on roles itself: the kubeadp.io rule only gates the
	// endpoint and the Kubernetes API authorizes the actual object access.
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/roles/", Resource: "roles", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/roles/", Resource: "roles", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/namespaces/{namespace}/roles/{name}", Resource: "roles", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/namespaces/{namespace}/roles/{name}", Resource: "roles", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/namespaces/{namespace}/roles/{name}", Resource: "roles", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/namespaces/{namespace}/roles/{name}/available", Resource: "roles", Verb: "update", Subresource: "available"},
	{Method: http.MethodGet, Pattern: "/api/v1/clusterroles", Resource: "clusterroles", Verb: "list"},
	{Method: http.MethodPost, Pattern: "/api/v1/clusterroles", Resource: "clusterroles", Verb: "create"},
	{Method: http.MethodGet, Pattern: "/api/v1/clusterroles/{name}", Resource: "clusterroles", Verb: "get"},
	{Method: http.MethodPut, Pattern: "/api/v1/clusterroles/{name}", Resource: "clusterroles", Verb: "update"},
	{Method: http.MethodDelete, Pattern: "/api/v1/clusterroles/{name}", Resource: "clusterroles", Verb: "delete"},
	{Method: http.MethodPost, Pattern: "/api/v1/clusterroles/{name}/available", Resource: "clusterroles", Verb: "update", Subresource: "available"},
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
				Group:       "kubeadp.io",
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
		var message string
		if namespace != "" {
			message = fmt.Sprintf("Forbidden: missing permission %s on %s (kubeadp.io) in namespace %s", verb, perm, namespace)
		} else {
			message = fmt.Sprintf("Forbidden: missing permission %s on %s (kubeadp.io)", verb, perm)
		}
		// A 4xx refusal is info, not an error: the caller's problem, with the
		// user, the resource and the verb named.
		logging.RequestLog(r, logging.LevelInfo, "refuse the request: the caller is not allowed",
			errors.New(message),
			logging.Object("Request", namespace, perm),
			logging.Str("user", authmiddleware.GetUserInfo(r.Context()).Username),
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

// selfMountedAuthzRoutes lists RouteAuthzTable entries whose handlers are
// mounted outside the /api/v1 authzMiddleware chain because they authenticate
// or authorize callers themselves (mesh tokens or dual-verb checks).
var selfMountedAuthzRoutes = map[string]bool{
	http.MethodPost + " /api/v1/namespaces/{namespace}/jobs/":         true,
	http.MethodGet + " /api/v1/namespaces/{namespace}/storageclasses": true,
	http.MethodGet + " /api/v1/a2a/v1/directory":                      true,
	http.MethodGet + " /api/v1/a2a/v1/audit":                          true,
}

// mountProtectedRoutes registers every RouteAuthzTable entry (except
// selfMountedAuthzRoutes) on the /api/v1 subrouter with s.authzMiddleware.
// It panics if any table entry has no handler or if any handler is not in
// RouteAuthzTable, making a protected route without an AuthzRule impossible.
func (s *Server) mountProtectedRoutes(r chi.Router, routeHandlers map[string]http.HandlerFunc) {
	seen := make(map[string]bool, len(routeHandlers))
	for _, rule := range RouteAuthzTable {
		key := rule.Method + " " + rule.Pattern
		if selfMountedAuthzRoutes[key] {
			continue
		}
		h, ok := routeHandlers[key]
		if !ok {
			panic("server: missing handler for RouteAuthzTable entry: " + key)
		}
		seen[key] = true
		subPath := strings.TrimPrefix(rule.Pattern, "/api/v1")
		r.With(s.authzMiddleware).Method(rule.Method, subPath, h)
		if strings.HasSuffix(subPath, "/") && subPath != "/" {
			r.With(s.authzMiddleware).Method(rule.Method, strings.TrimSuffix(subPath, "/"), h)
		}
	}
	for key := range routeHandlers {
		if !seen[key] {
			panic("server: route registered without RouteAuthzTable entry: " + key)
		}
	}
}
