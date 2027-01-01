// Copyright Contributors to the kubeadp project

package server

// This file is the single source of truth for the server's HTTP surface. The
// `route` table below carries, for every route, its method, its chi pattern,
// the right it requires and the handler that serves it. Everything else is
// derived from it:
//
//   - Registration walks the table (mountRoutes in server.go).
//   - The authorization index (routeAuthzIndex) and the exported
//     RouteAuthzTable are projections of the table's RBAC rows.
//   - The chi.Walk test asserts the present truth for every row.
//
// A route whose right is set is never refused by accident: the authz
// middleware default-refuses any matched route that has no RBAC row, and the
// non-RBAC rows (public / signed-in / own-token) are registered without that
// middleware, so they can never be silently gated.

import (
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/httprate"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cjblackout/kubeadp/internal/server/handlers"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/ui"
)

// rightKind is the kind of access a route requires.
type rightKind uint8

const (
	// kPublic is reachable by anyone, unauthenticated (health, readiness).
	kPublic rightKind = iota
	// kSignedIn requires a signed-in user but no RBAC (metadata endpoints
	// such as /info and /features).
	kSignedIn
	// kOwnToken is authenticated by the handler itself (a kubeadp-mesh token
	// owned by the daemon/run, or an ordinary user). No authz middleware.
	kOwnToken
	// kRBAC requires a kubeadp.io RBAC rule, enforced by the authz middleware
	// (or, for handler-enforced rows marked self, by the handler itself).
	kRBAC
)

// right is the access rule for one route.
type right struct {
	kind rightKind
	res  string // kRBAC: resource
	verb string // kRBAC: verb
	sub  string // kRBAC: subresource
}

func rbac(res, verb, sub string) right { return right{kind: kRBAC, res: res, verb: verb, sub: sub} }

// zone selects the middleware group a route is registered under.
type zone uint8

const (
	// zRoot: root middleware only (no auth). Used for public and own-token routes.
	zRoot zone = iota
	// zAPI: the /api/v1 chain (throttle + auth + impersonation), plus the authz
	// middleware when the route's right is kRBAC and it is not self-enforced.
	zAPI
	// zOwnCreate: the self-authenticating job-create route (throttle, no auth).
	zOwnCreate
	// zShare: the share-link routes (own-token, with their own throttling).
	zShare
)

// route is one HTTP route. h is resolved from the handler set at registration
// time via the accessor, so the same table also yields the static authz rows.
type route struct {
	method  string
	pattern string
	right   right
	zone    zone
	// self marks a kRBAC row whose rule is documented here but enforced by the
	// handler itself (mounted without the authz middleware): GET /roles,
	// GET .../storageclasses, and the A2A directory/audit reads.
	self bool
	h    func(*handlerSet) http.HandlerFunc
}

// handlerSet bundles every handler the route table references, built once.
type handlerSet struct {
	job            *handlers.JobHandler
	jobSession     *handlers.JobSessionHandler
	jobAction      *handlers.JobActionHandler
	cronJob        *handlers.CronJobHandler
	agentTemplate  *handlers.AgentTemplateHandler
	agentSession   *handlers.AgentSessionHandler
	team           *handlers.TeamHandler
	features       *handlers.FeaturesHandler
	references     *handlers.ReferencesHandler
	storageClasses *handlers.StorageClassesHandler
	a2aPolicies    *handlers.A2APoliciesHandler
	a2aCanMessage  *handlers.A2ACanMessageHandler
	config         *handlers.ConfigHandler
	systemLogs     *handlers.SystemLogsHandler
	agent          *handlers.AgentHandler
	agentTerminal  *handlers.AgentTerminalHandler
	agentWorker    *handlers.AgentWorkerHandler
	project        *handlers.ProjectHandler
	access         *handlers.AccessHandler
	roles          *handlers.RolesHandler
	info           *handlers.InfoHandler
	share          *handlers.ShareHandler
	a2aDirectory   *handlers.A2ADirectoryHandler
	a2aAudit       *handlers.A2AAuditHandler
	a2aMessages    *handlers.A2AMessagesHandler
	a2aRead        *handlers.A2AReadHandler
	a2aPolicy      *handlers.A2APolicyHandler
	a2aListReader  client.Reader
	authConfig     authmiddleware.AuthConfig
	apiThrottle    func(http.Handler) http.Handler
	baseURL        string
}

// buildHandlers constructs every handler the route table needs from the
// server's clients and options. a2aListReader falls back to the server's
// clientset-backed reader when the informer cache is absent (tests).
func (s *Server) buildHandlers() *handlerSet {
	hs := &handlerSet{}
	hs.baseURL = s.opts.BaseURL
	hs.authConfig = authmiddleware.AuthConfig{
		Enabled:        s.opts.AuthEnabled,
		AllowAnonymous: s.opts.AuthAllowAnonymous,
	}
	if s.opts.OIDC != nil {
		hs.authConfig.OIDC = s.opts.OIDC
	}

	hs.a2aListReader = s.k8sClient
	if s.cache != nil {
		hs.a2aListReader = s.cache
	}

	if s.opts.APIRateLimit > 0 {
		hs.apiThrottle = chimiddleware.Throttle(s.opts.APIRateLimit)
	}

	hs.job = handlers.NewJobHandlerWithClusterDomain(s.k8sClient, s.clusterDomain)
	hs.job.WithMesh(s.clientset, s.a2aStore, hs.a2aListReader)

	hs.jobSession = handlers.NewJobSessionHandler(s.k8sClient, s.clusterDomain)
	hs.jobAction = handlers.NewJobActionHandler(s.k8sClient, s.clientset, s.clusterDomain)
	hs.cronJob = handlers.NewCronJobHandler(s.k8sClient)
	hs.agentTemplate = handlers.NewAgentTemplateHandler(s.k8sClient)
	hs.agentSession = handlers.NewAgentSessionHandler(s.k8sClient, s.clientset, s.clusterDomain)
	hs.team = handlers.NewTeamHandler(s.k8sClient)
	hs.features = handlers.NewFeaturesHandler(s.k8sClient)
	hs.references = handlers.NewReferencesHandler(s.k8sClient)
	hs.storageClasses = handlers.NewStorageClassesHandler(s.clientset)
	hs.a2aPolicies = handlers.NewA2APoliciesHandler(s.k8sClient, s.opts.AuthEnabled)
	hs.a2aCanMessage = handlers.NewA2ACanMessageHandler(hs.a2aListReader, s.a2aStore)
	hs.config = handlers.NewConfigHandler(s.k8sClient)
	hs.systemLogs = handlers.NewSystemLogsHandler(s.k8sClient, s.clientset, os.Getenv("POD_NAMESPACE"), os.Getenv("POD_NAME"))
	hs.agent = handlers.NewAgentHandlerWithClientset(s.k8sClient, s.clientset)
	hs.agentTerminal = handlers.NewAgentTerminalHandler(s.k8sClient, s.clientset, s.restConfig)
	hs.agentWorker = handlers.NewAgentWorkerHandler(s.k8sClient, s.clusterDomain)
	hs.project = handlers.NewProjectHandler(s.k8sClient, s.clusterDomain)
	hs.access = handlers.NewAccessHandler(s.k8sClient, s.clientset, s.accessGrantAny, s.accessGrantRoles)
	hs.roles = handlers.NewRolesHandler(s.k8sClient, s.clientset, s.controllerServiceAccount, os.Getenv("POD_NAMESPACE"))
	hs.info = handlers.NewInfoHandler(s.k8sClient, AuthMode(s.opts))
	hs.share = handlers.NewShareHandler(s.k8sClient, s.clientset, s.restConfig)

	hs.a2aDirectory = handlers.NewA2ADirectoryHandler(s.k8sClient, s.clientset, s.clusterDomain, hs.authConfig)
	hs.a2aDirectory = hs.a2aDirectory.WithListReader(hs.a2aListReader)
	hs.a2aAudit = handlers.NewA2AAuditHandler(s.k8sClient, s.clientset, hs.authConfig)
	hs.a2aMessages = handlers.NewA2AMessagesHandler(hs.a2aListReader, s.k8sClient, s.clusterDomain, s.a2aStore, hs.a2aAudit)
	hs.a2aRead = handlers.NewA2AReadHandler(hs.a2aListReader, s.k8sClient, s.clusterDomain, s.a2aStore, hs.a2aAudit)
	hs.a2aPolicy = handlers.NewA2APolicyHandler(hs.a2aListReader, s.k8sClient, s.clientset, hs.authConfig, s.a2aStore)

	return hs
}

// routes is the single source of truth for the server's HTTP surface.
var routes = []route{
	// A2A mesh control plane, mounted outside the /api/v1 auth chain: daemons
	// present a kubeadp-mesh token the handler authenticates itself. The RBAC
	// rows document the user/dashboard contract; the handler enforces it.
	{http.MethodGet, "/api/v1/a2a/v1/directory", rbac("agents", "list", ""), zRoot, true, func(h *handlerSet) http.HandlerFunc { return h.a2aDirectory.GetDirectory }},
	{http.MethodPost, "/api/v1/a2a/v1/audit", right{kind: kOwnToken}, zRoot, false, func(h *handlerSet) http.HandlerFunc { return h.a2aAudit.PostAudit }},
	{http.MethodGet, "/api/v1/a2a/v1/audit", rbac("agents", "get", "a2a/audit"), zRoot, true, func(h *handlerSet) http.HandlerFunc { return h.a2aAudit.GetAudit }},
	{http.MethodPost, "/api/v1/a2a/v1/messages", right{kind: kOwnToken}, zRoot, false, func(h *handlerSet) http.HandlerFunc { return h.a2aMessages.PostMessage }},
	{http.MethodPost, "/api/v1/a2a/v1/read", right{kind: kOwnToken}, zRoot, false, func(h *handlerSet) http.HandlerFunc { return h.a2aRead.PostRead }},
	{http.MethodGet, "/api/v1/a2a/v1/policy", right{kind: kOwnToken}, zRoot, false, func(h *handlerSet) http.HandlerFunc { return h.a2aPolicy.GetPolicy }},

	// Self-authenticating job creation, served by the top-level route (both the
	// historical trailing-slash and the plain form). The handler authorizes
	// runs and users itself; the jobs/create row documents the contract.
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/", rbac("jobs", "create", ""), zOwnCreate, false, nil},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs", right{kind: kOwnToken}, zOwnCreate, false, nil},

	// /api/v1: metadata and all object endpoints.
	{http.MethodGet, "/api/v1/info", right{kind: kSignedIn}, zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.info.GetInfo }},
	{http.MethodGet, "/api/v1/features", right{kind: kSignedIn}, zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.features.Get }},
	{http.MethodGet, "/api/v1/namespaces", rbac("jobs", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.info.ListNamespaces }},

	// Jobs (all namespaces + namespace-scoped).
	{http.MethodGet, "/api/v1/jobs", rbac("jobs", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.job.ListAll }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/", rbac("jobs", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.job.List }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/name-preview", rbac("jobs", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return handlers.HandleNamePreview }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}", rbac("jobs", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.job.Get }},
	{http.MethodPatch, "/api/v1/namespaces/{namespace}/jobs/{name}", rbac("jobs", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.job.PatchDisplayName }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/jobs/{name}/access", rbac("jobs", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.job.UpdateAccess }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/jobs/{name}", rbac("jobs", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.job.Delete }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/stop", rbac("jobs", "update", "stop"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.job.Stop }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/logs", rbac("jobs", "get", "logs"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.job.GetLogs }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/session", rbac("jobs", "get", "session"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobSession.GetSession }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/session/messages", rbac("jobs", "get", "session"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobSession.GetSessionMessages }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/retry", rbac("jobs", "update", "retry"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Retry }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/kill", rbac("jobs", "update", "kill"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Kill }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/commit", rbac("jobs", "update", "commit"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Commit }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/discard", rbac("jobs", "update", "discard"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Discard }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/clean", rbac("jobs", "update", "clean"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Clean }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/review", rbac("jobs", "update", "review"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Review }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/message", rbac("jobs", "update", "message"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Message }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/interrupt", rbac("jobs", "update", "interrupt"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Interrupt }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/pause", rbac("jobs", "update", "pause"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Pause }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/resume", rbac("jobs", "update", "resume"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Resume }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/unrevert", rbac("jobs", "update", "unrevert"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Unrevert }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/compact", rbac("jobs", "update", "compact"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Compact }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/fork", rbac("jobs", "update", "fork"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Fork }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/revert", rbac("jobs", "update", "revert"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Revert }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/jobs/{name}/quota-override", rbac("jobs", "update", "quota-override"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.QuotaOverride }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/quota-override/right", rbac("jobs", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.QuotaOverrideRight }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/export", rbac("jobs", "get", "export"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Export }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/diff", rbac("jobs", "get", "diff"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Diff }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/files", rbac("jobs", "get", "files"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Files }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/cat", rbac("jobs", "get", "files"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Cat }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/job-log", rbac("jobs", "get", "logs"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Log }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/report", rbac("jobs", "get", "logs"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Report }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/events", rbac("jobs", "get", "events"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Events }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/todo", rbac("jobs", "get", "todo"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Todo }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/permissions", rbac("jobs", "get", "permissions"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.jobAction.Permissions }},

	// CronJobs.
	{http.MethodGet, "/api/v1/cronjobs", rbac("cronjobs", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.ListAll }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/cronjobs/", rbac("cronjobs", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.List }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/cronjobs/", rbac("cronjobs", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.Create }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/cronjobs/{name}", rbac("cronjobs", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.Get }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/cronjobs/{name}", rbac("cronjobs", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.Update }},
	{http.MethodPatch, "/api/v1/namespaces/{namespace}/cronjobs/{name}", rbac("cronjobs", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.Patch }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/cronjobs/{name}", rbac("cronjobs", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.Delete }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/cronjobs/{name}/suspend", rbac("cronjobs", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.Suspend }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/cronjobs/{name}/resume", rbac("cronjobs", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.Resume }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/cronjobs/{name}/trigger", rbac("cronjobs", "create", "trigger"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.Trigger }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/cronjobs/{name}/history", rbac("cronjobs", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.cronJob.History }},

	// AgentTemplates.
	{http.MethodGet, "/api/v1/agenttemplates", rbac("agenttemplates", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentTemplate.ListAll }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agenttemplates/", rbac("agenttemplates", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentTemplate.List }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agenttemplates/", rbac("agenttemplates", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentTemplate.Create }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agenttemplates/{name}", rbac("agenttemplates", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentTemplate.Get }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/agenttemplates/{name}", rbac("agenttemplates", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentTemplate.Update }},
	{http.MethodPatch, "/api/v1/namespaces/{namespace}/agenttemplates/{name}", rbac("agenttemplates", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentTemplate.Patch }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/agenttemplates/{name}", rbac("agenttemplates", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentTemplate.Delete }},

	// AgentSessions.
	{http.MethodGet, "/api/v1/agentsessions", rbac("agentsessions", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.ListAll }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agentsessions/", rbac("agentsessions", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.List }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agentsessions/", rbac("agentsessions", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Create }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agentsessions/name-preview", rbac("agentsessions", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return handlers.HandleNamePreview }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agentsessions/{name}", rbac("agentsessions", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Get }},
	{http.MethodPatch, "/api/v1/namespaces/{namespace}/agentsessions/{name}", rbac("agentsessions", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Patch }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/agentsessions/{name}/access", rbac("agentsessions", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.UpdateAccess }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/agentsessions/{name}", rbac("agentsessions", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Delete }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agentsessions/{name}/start", rbac("agentsessions", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Start }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agentsessions/{name}/stop", rbac("agentsessions", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Stop }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agentsessions/{name}/restart", rbac("agentsessions", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Restart }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agentsessions/{name}/log", rbac("agentsessions", "get", "logs"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Log }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agentsessions/{name}/files", rbac("agentsessions", "get", "files"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Files }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agentsessions/{name}/cat", rbac("agentsessions", "get", "files"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Cat }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agentsessions/{name}/message", rbac("agentsessions", "update", "input"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.Message }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agentsessions/{name}/terminal", rbac("agentsessions", "get", "terminal"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.ServeSessionTerminal }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agentsessions/{name}/share", rbac("agentsessions", "get", "share"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.GetShare }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agentsessions/{name}/share", rbac("agentsessions", "update", "share"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.UpdateShare }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/agentsessions/{name}/share", rbac("agentsessions", "update", "share"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentSession.DeleteShare }},

	// Teams (reads computed from Agents; writes on the teams resource).
	{http.MethodGet, "/api/v1/namespaces/{namespace}/teams/", rbac("agents", "list", "teams"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.team.List }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/teams", rbac("teams", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.team.Create }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/teams/{group}", rbac("agents", "get", "teams"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.team.Get }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/teams/{group}", rbac("teams", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.team.Update }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/teams/{group}", rbac("teams", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.team.Delete }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move", rbac("teams", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.team.MoveMember }},

	// A2APolicies.
	{http.MethodGet, "/api/v1/namespaces/{namespace}/a2apolicies/", rbac("a2apolicies", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.a2aPolicies.List }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/a2apolicies", rbac("a2apolicies", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.a2aPolicies.Create }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/a2apolicies/{name}", rbac("a2apolicies", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.a2aPolicies.Get }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/a2apolicies/{name}", rbac("a2apolicies", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.a2aPolicies.Update }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/a2apolicies/{name}", rbac("a2apolicies", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.a2aPolicies.Delete }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/a2a/can-message", rbac("a2apolicies", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.a2aCanMessage.Get }},

	// Config (cluster-scoped singleton).
	{http.MethodGet, "/api/v1/config", rbac("kubeadpconfigs", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.config.Get }},
	{http.MethodPut, "/api/v1/config", rbac("kubeadpconfigs", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.config.Update }},
	{http.MethodPatch, "/api/v1/config", rbac("kubeadpconfigs", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.config.Patch }},

	// System control-plane logs.
	{http.MethodGet, "/api/v1/system/logs", rbac("kubeadpconfigs", "get", "logs"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.systemLogs.ListSources }},
	{http.MethodGet, "/api/v1/system/logs/{pod}", rbac("kubeadpconfigs", "get", "logs"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.systemLogs.GetPodLogs }},

	// Agents and their subresources.
	{http.MethodGet, "/api/v1/agents", rbac("agents", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.ListAll }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/", rbac("agents", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.List }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/", rbac("agents", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.Create }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}", rbac("agents", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.Get }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/agents/{name}", rbac("agents", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.Update }},
	{http.MethodPatch, "/api/v1/namespaces/{namespace}/agents/{name}", rbac("agents", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.Patch }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/agents/{name}", rbac("agents", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.Delete }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/suspend", rbac("agents", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.Suspend }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/resume", rbac("agents", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.Resume }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/update-now", rbac("agents", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.UpdateNow }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/pods", rbac("agents", "get", "pods"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.ListPods }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs", rbac("agents", "get", "pods/log"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agent.GetPodLogs }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/terminal", rbac("agents", "create", "terminal"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentTerminal.ServeTerminal }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/quota", rbac("agents", "get", "quota"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.QuotaV2 }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/quota/refresh", rbac("agents", "update", "quota"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.QuotaRefresh }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/info", rbac("agents", "get", "worker/info"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.Info }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities", rbac("agents", "get", "worker/capabilities"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.Capabilities }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/models", rbac("agents", "get", "worker/models"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.Models }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/quota", rbac("agents", "get", "worker/quota"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.Quota }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/projects", rbac("agents", "get", "worker/projects"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.Projects }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs", rbac("agents", "get", "worker/jobs"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.Jobs }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs", rbac("agents", "update", "worker/jobs"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.StartWorkerJob }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status", rbac("agents", "get", "worker/auth"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.AuthStatus }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods", rbac("agents", "get", "worker/auth"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.AuthMethods }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start", rbac("agents", "update", "worker/auth"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.AuthStart }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code", rbac("agents", "update", "worker/auth"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.AuthCode }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel", rbac("agents", "update", "worker/auth"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.AuthCancel }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials", rbac("agents", "update", "worker/auth"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.AuthSetCredentials }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}", rbac("agents", "update", "worker/auth"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.AuthDeleteCredentials }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/gc", rbac("agents", "update", "worker/maintenance"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.GC }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/init", rbac("agents", "update", "worker/maintenance"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.Init }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair", rbac("agents", "update", "worker/jobs"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.agentWorker.RepairJobs }},

	// Projects.
	{http.MethodGet, "/api/v1/namespaces/{namespace}/projects", rbac("projects", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.project.List }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/projects", rbac("projects", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.project.Create }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/projects/{name}", rbac("projects", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.project.Get }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/projects/{name}/contexts/{context}", rbac("projects", "get", "contexts"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.project.GetContext }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/projects/{name}", rbac("projects", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.project.Update }},
	{http.MethodPatch, "/api/v1/namespaces/{namespace}/projects/{name}", rbac("projects", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.project.Patch }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/projects/{name}", rbac("projects", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.project.Delete }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches", rbac("projects", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.project.Branches }},

	// Access roles and discovery.
	{http.MethodGet, "/api/v1/namespaces/{namespace}/access/roles", rbac("access", "list", "roles"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.access.GetRoles }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/access/discovery", rbac("access", "list", "discovery"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.access.GetDiscovery }},

	// Schema, references, storage classes.
	{http.MethodGet, "/api/v1/schemas/{kind}", rbac("agents", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.features.Schema }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/references/{kind}", rbac("agents", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.references.List }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/references/{kind}/{name}/keys", rbac("agents", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.references.Keys }},
	// Storage classes are read with the server's client only after the handler
	// checks that the caller may create or update agents in the namespace.
	{http.MethodGet, "/api/v1/namespaces/{namespace}/storageclasses", rbac("agents", "create", ""), zAPI, true, func(h *handlerSet) http.HandlerFunc { return h.storageClasses.List }},

	// Roles and ClusterRoles. ListAllRoles runs per-namespace/cluster
	// SubjectAccessReviews itself and is mounted without the authz middleware
	// so namespace-limited callers can list their own namespaces.
	{http.MethodGet, "/api/v1/roles", rbac("roles", "list", ""), zAPI, true, func(h *handlerSet) http.HandlerFunc { return h.roles.ListAllRoles }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/roles/", rbac("roles", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.ListRoles }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/roles/", rbac("roles", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.CreateRole }},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/roles/{name}", rbac("roles", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.GetRole }},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/roles/{name}", rbac("roles", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.UpdateRole }},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/roles/{name}", rbac("roles", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.DeleteRole }},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/roles/{name}/available", rbac("roles", "update", "available"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.SetRoleAvailable }},
	{http.MethodGet, "/api/v1/clusterroles", rbac("clusterroles", "list", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.ListClusterRoles }},
	{http.MethodPost, "/api/v1/clusterroles", rbac("clusterroles", "create", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.CreateClusterRole }},
	{http.MethodGet, "/api/v1/clusterroles/{name}", rbac("clusterroles", "get", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.GetClusterRole }},
	{http.MethodPut, "/api/v1/clusterroles/{name}", rbac("clusterroles", "update", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.UpdateClusterRole }},
	{http.MethodDelete, "/api/v1/clusterroles/{name}", rbac("clusterroles", "delete", ""), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.DeleteClusterRole }},
	{http.MethodPost, "/api/v1/clusterroles/{name}/available", rbac("clusterroles", "update", "available"), zAPI, false, func(h *handlerSet) http.HandlerFunc { return h.roles.SetClusterRoleAvailable }},

	// Share links (own token in the path; public to the bearer of the token).
	{http.MethodGet, "/s/{token}/", right{kind: kPublic}, zShare, false, func(h *handlerSet) http.HandlerFunc { return ui.ShareHandler(h.baseURL) }},
	{http.MethodGet, "/s/{token}/info", right{kind: kPublic}, zShare, false, func(h *handlerSet) http.HandlerFunc { return h.share.ServeShareInfo }},
	{http.MethodGet, "/s/{token}/terminal", right{kind: kPublic}, zShare, false, func(h *handlerSet) http.HandlerFunc { return h.share.ServeShareTerminal }},
}

// authzRules projects the RBAC rows of the route table into AuthzRule values:
// the authorization index and the exported RouteAuthzTable both come from here.
func authzRules() []AuthzRule {
	var out []AuthzRule
	for _, rt := range routes {
		if rt.right.kind != kRBAC {
			continue
		}
		out = append(out, AuthzRule{Method: rt.method, Pattern: rt.pattern, Resource: rt.right.res, Verb: rt.right.verb, Subresource: rt.right.sub})
	}
	return out
}

// RouteAuthzTable is the projection of the route table for callers and tests
// that inspect the RBAC rules.
var RouteAuthzTable = func() []AuthzRule {
	return authzRules()
}()

var routeAuthzIndex = func() map[string]AuthzRule {
	idx := make(map[string]AuthzRule, len(RouteAuthzTable))
	for _, r := range RouteAuthzTable {
		idx[r.Method+" "+r.Pattern] = r
	}
	return idx
}()

// isNamespaceCollectionRoot reports whether pattern is the namespace-scoped
// collection root of a kind, with or without a trailing slash: a chi subrouter
// answers both /projects and /projects/, a flat Method answers only one, so
// these roots are mounted in both forms below.
func isNamespaceCollectionRoot(pattern string) bool {
	rest, ok := strings.CutPrefix(pattern, "/api/v1/namespaces/{namespace}/")
	if !ok {
		return false
	}
	rest = strings.TrimSuffix(rest, "/")
	return rest != "" && !strings.Contains(rest, "/")
}

// collectionAlias returns the opposite trailing-slash form of a namespace
// collection root, so both /res and /res/ are served under the same right.
func collectionAlias(pattern string) (string, bool) {
	if !isNamespaceCollectionRoot(pattern) {
		return "", false
	}
	if strings.HasSuffix(pattern, "/") {
		return strings.TrimSuffix(pattern, "/"), true
	}
	return pattern + "/", true
}

// RegisterRouteMounts mounts every route in the table, grouped by zone so each
// zone's middleware is built once and shared within it: the /api/v1 chain
// (throttle + Auth + impersonation) applies to the whole subtree, so an
// unknown path below it is refused rather than served the console HTML; the
// share links share one throttle and one per-IP rate limit for the whole
// group; and a namespace collection root is mounted in both trailing-slash
// forms under the same RBAC right. Called by setupRoutes.
func (s *Server) registerRoutes(r *chi.Mux, hs *handlerSet) {
	apiThrottle := hs.apiThrottle
	authConfig := hs.authConfig

	// Top-level zones first (A2A mesh and the self-authenticating job-create
	// routes). They share the /api/v1 prefix but sit outside the auth chain;
	// chi tries their static/param edges before the /api/v1 catch-all.
	for _, rt := range routes {
		switch rt.zone {
		case zRoot:
			r.Method(rt.method, rt.pattern, rt.h(hs))
		case zOwnCreate:
			h := http.Handler(s.runAwareJobCreate(hs.job, authConfig))
			if apiThrottle != nil {
				h = apiThrottle(h)
			}
			r.Method(rt.method, rt.pattern, h)
		}
	}

	// Share links: one throttle and one per-IP limit shared across the whole
	// group, so a token scan is limited as one budget, not three.
	r.Route("/s/{token}", func(sr chi.Router) {
		sr.Use(chimiddleware.Throttle(20))
		sr.Use(httprate.LimitByIP(shareRequestsPerMinute, time.Minute))
		for _, rt := range routes {
			if rt.zone != zShare {
				continue
			}
			sr.Method(rt.method, strings.TrimPrefix(rt.pattern, "/s/{token}"), rt.h(hs))
		}
	})

	// The /api/v1 chain, mounted once. Auth is built once for the whole
	// subtree, so a path in no row is still 401 anonymous / 404 signed in;
	// the authz middleware wraps only the kRBAC rows that are not self.
	r.Route("/api/v1", func(api chi.Router) {
		if apiThrottle != nil {
			api.Use(apiThrottle)
		}
		api.Use(authmiddleware.Auth(s.clientset, authConfig))
		api.Use(s.impersonationMiddleware)

		mounted := map[string]bool{}
		for _, rt := range routes {
			if rt.zone != zAPI {
				continue
			}
			rel := strings.TrimPrefix(rt.pattern, "/api/v1")
			var h http.Handler = rt.h(hs)
			if !rt.self && rt.right.kind == kRBAC {
				h = s.authzMiddleware(h)
			}
			mountAPI := func(rel string) {
				if mounted[rt.method+" "+rel] {
					return
				}
				api.Method(rt.method, rel, h)
				mounted[rt.method+" "+rel] = true
			}
			mountAPI(rel)
			if alias, ok := collectionAlias(rt.pattern); ok {
				mountAPI(strings.TrimPrefix(alias, "/api/v1"))
			}
		}
	})
}
