// Copyright Contributors to the kubeadp project

package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/cjblackout/kubeadp/internal/server/handlers"
)

// runRoute is one run (job/session) HTTP route: the HTTP method, the matched
// path, and the handler. Every route must have a matching rule in the
// RouteAuthzTable; the authz middleware default-refuses any route without one.
type runRoute struct {
	method  string
	pattern string
	h       http.HandlerFunc
}

// registerRunRoutes mounts the run routes on the given subrouter, wrapping each
// in the authz middleware. RouteAuthzTable remains the single source of the
// per-route rights (a route without a rule is refused).
func registerRunRoutes(r chi.Router, authz func(http.Handler) http.Handler, routes []runRoute) {
	for _, rt := range routes {
		r.With(authz).Method(rt.method, rt.pattern, rt.h)
	}
}

// jobRoutes builds the namespace-scoped job routes.
func jobRoutes(job *handlers.JobHandler, session *handlers.JobSessionHandler, actions *handlers.JobActionHandler) []runRoute {
	return []runRoute{
		{http.MethodGet, "/", job.List},
		{http.MethodPost, "/name-preview", handlers.HandleNamePreview},
		{http.MethodGet, "/{name}", job.Get},
		{http.MethodPatch, "/{name}", job.PatchDisplayName},
		{http.MethodPut, "/{name}/access", job.UpdateAccess},
		{http.MethodDelete, "/{name}", job.Delete},
		{http.MethodPost, "/{name}/stop", job.Stop},
		{http.MethodGet, "/{name}/logs", job.GetLogs},
		{http.MethodGet, "/{name}/session", session.GetSession},
		{http.MethodGet, "/{name}/session/messages", session.GetSessionMessages},
		{http.MethodPost, "/{name}/retry", actions.Retry},
		{http.MethodPost, "/{name}/kill", actions.Kill},
		{http.MethodPost, "/{name}/commit", actions.Commit},
		{http.MethodPost, "/{name}/discard", actions.Discard},
		{http.MethodPost, "/{name}/clean", actions.Clean},
		{http.MethodPost, "/{name}/review", actions.Review},
		{http.MethodPost, "/{name}/message", actions.Message},
		{http.MethodPost, "/{name}/interrupt", actions.Interrupt},
		{http.MethodPost, "/{name}/pause", actions.Pause},
		{http.MethodPost, "/{name}/compact", actions.Compact},
		{http.MethodPost, "/{name}/fork", actions.Fork},
		{http.MethodPost, "/{name}/revert", actions.Revert},
		{http.MethodPost, "/{name}/resume", actions.Resume},
		{http.MethodPost, "/{name}/unrevert", actions.Unrevert},
		{http.MethodPost, "/{name}/quota-override", actions.QuotaOverride},
		{http.MethodGet, "/{name}/quota-override/right", actions.QuotaOverrideRight},
		{http.MethodGet, "/{name}/export", actions.Export},
		{http.MethodGet, "/{name}/diff", actions.Diff},
		{http.MethodGet, "/{name}/files", actions.Files},
		{http.MethodGet, "/{name}/cat", actions.Cat},
		{http.MethodGet, "/{name}/job-log", actions.Log},
		{http.MethodGet, "/{name}/report", actions.Report},
		{http.MethodGet, "/{name}/events", actions.Events},
		{http.MethodGet, "/{name}/todo", actions.Todo},
		{http.MethodGet, "/{name}/permissions", actions.Permissions},
	}
}

// sessionRoutes builds the namespace-scoped agent-session routes.
func sessionRoutes(s *handlers.AgentSessionHandler) []runRoute {
	return []runRoute{
		{http.MethodGet, "/", s.List},
		{http.MethodPost, "/", s.Create},
		{http.MethodPost, "/name-preview", handlers.HandleNamePreview},
		{http.MethodGet, "/{name}", s.Get},
		{http.MethodPatch, "/{name}", s.Patch},
		{http.MethodPut, "/{name}/access", s.UpdateAccess},
		{http.MethodDelete, "/{name}", s.Delete},
		{http.MethodPost, "/{name}/start", s.Start},
		{http.MethodPost, "/{name}/stop", s.Stop},
		{http.MethodPost, "/{name}/restart", s.Restart},
		{http.MethodGet, "/{name}/log", s.Log},
		{http.MethodGet, "/{name}/files", s.Files},
		{http.MethodGet, "/{name}/cat", s.Cat},
		{http.MethodPost, "/{name}/message", s.Message},
		{http.MethodGet, "/{name}/terminal", s.ServeSessionTerminal},
		{http.MethodGet, "/{name}/share", s.GetShare},
		{http.MethodPost, "/{name}/share", s.UpdateShare},
		{http.MethodDelete, "/{name}/share", s.DeleteShare},
	}
}
