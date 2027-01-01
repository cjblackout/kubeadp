// Copyright Contributors to the kubeadp project

package server

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/cjblackout/kubeadp/internal/logging"
	"github.com/cjblackout/kubeadp/internal/server/handlers"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// runAwareJobCreate serves job creation: a request bearing a kubeadp-mesh run
// token is elevated to that run's identity and served directly, while an
// ordinary user goes through the impersonation + RBAC path. It backs the
// top-level job-create route in the route table (zone zOwnCreate).
func (s *Server) runAwareJobCreate(jobHandler *handlers.JobHandler, authConfig authmiddleware.AuthConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := handlers.ExtractBearerToken(r.Header.Get("Authorization"))
		if token != "" {
			run, status, err := jobHandler.ResolveMeshRun(r.Context(), token)
			if err != nil {
				logging.RequestFail(r, logging.LevelError, "authenticate the token of a run",
					"authenticate the token of a run", err, logging.Int("status", http.StatusInternalServerError), logging.Action("gave-up"))
				http.Error(w, "Failed to authenticate mesh token", http.StatusInternalServerError)
				return
			}
			if status == http.StatusForbidden {
				http.Error(w, "Forbidden: this token cannot start jobs", http.StatusForbidden)
				return
			}
			if run != nil {
				if ns := chi.URLParam(r, "namespace"); ns != run.Namespace {
					http.Error(w, "Forbidden: a run can only start jobs in its own namespace", http.StatusForbidden)
					return
				}
				groups := []string{
					"system:serviceaccounts",
					"system:serviceaccounts:" + run.Namespace,
					"system:authenticated",
				}
				impersonatedClient, impersonatedClientset, err := s.buildImpersonatedClients(run.Subject(), "", groups)
				if err != nil {
					logging.RequestFail(r, logging.LevelError, "build the client of the run:"+run.Subject(),
						"create the impersonated client", err, logging.Int("status", http.StatusInternalServerError), logging.Action("gave-up"), logging.Str("user", run.Subject()))
					http.Error(w, "Failed to create client", http.StatusInternalServerError)
					return
				}
				ctx := r.Context()
				ctx = context.WithValue(ctx, handlers.ClientContextKey{}, impersonatedClient)
				ctx = context.WithValue(ctx, handlers.ClientsetContextKey{}, impersonatedClientset)
				ctx = handlers.WithMeshRun(ctx, run)
				jobHandler.Create(w, r.WithContext(ctx))
				return
			}
		}
		user := authmiddleware.Auth(s.clientset, authConfig)(s.impersonationMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !RequireSubjectAccess(w, r, s.clientset, chi.URLParam(r, "namespace"), "jobs", "create", "") {
				return
			}
			jobHandler.Create(w, r)
		})))
		user.ServeHTTP(w, r)
	}
}
