// Copyright Contributors to the kubeadp project

// Package handlers implements HTTP handlers for the kubeadp server.
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// writeJSON writes a JSON response
func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

// writeError writes an error response
func writeError(w http.ResponseWriter, status int, err string, message string) {
	writeJSON(w, status, types.ErrorResponse{
		Error:   err,
		Message: message,
		Code:    status,
	})
}

// writeProjectError writes a 400 response with a machine-readable project code
// ("project_required", "project_not_attached", "repository_required" or
// "repository_unknown") so clients can branch on the cause without parsing the
// message.
func writeProjectError(w http.ResponseWriter, code, message string) {
	writeJSON(w, http.StatusBadRequest, types.ErrorResponse{
		Error:   "InvalidProject",
		Message: message,
		Code:    code,
	})
}

// agentHasProjectName reports whether the Agent names the given Project.
// It mirrors the controller's agentHasProject so a handler can validate a
// requested Project against the Agent's attached Projects.
func agentHasProjectName(agent *kubeadpv1alpha1.Agent, project string) bool {
	for _, p := range agent.Spec.Projects {
		if p.Name == project {
			return true
		}
	}
	return false
}

// agentProjectNames returns the names of the Projects an Agent is attached to,
// sorted, for error messages that name the attached Projects.
func agentProjectNames(agent *kubeadpv1alpha1.Agent) []string {
	names := make([]string, 0, len(agent.Spec.Projects))
	for _, p := range agent.Spec.Projects {
		names = append(names, p.Name)
	}
	sort.Strings(names)
	return names
}

// projectRepoNames returns the names of a Project's repositories, comma joined
// and quoted, or "(none)".
func projectRepoNames(p *kubeadpv1alpha1.Project) string {
	names := make([]string, 0, len(p.Spec.Repos))
	for _, r := range p.Spec.Repos {
		names = append(names, fmt.Sprintf("%q", r.Name))
	}
	if len(names) == 0 {
		return "(none)"
	}
	return strings.Join(names, ", ")
}

// resolveRequestedProject validates the Project (and optional repository) a
// request names against the Agent it must be attached to. It writes the error
// response and returns false when the request is invalid, true otherwise. A
// missing agent that the caller may name is not yet an error (the controller
// fails such a Job later); only an attached Project is enforced when the Agent
// is known.
//
// The response codes are:
//   - project_required: no project was named.
//   - project_not_attached: the Project is not one of the Agent's Projects
//     (the attached Projects are named in the message).
//   - repository_required: the Project has several repositories and none was
//     named (they are listed).
//   - repository_unknown: the named repository is not a repository of the
//     Project, also when it equals the Project name but the Project has
//     repositories (today that is accepted and the Job fails later).
func resolveRequestedProject(ctx context.Context, c client.Client, w http.ResponseWriter, agent *kubeadpv1alpha1.Agent, namespace, project, repository string) bool {
	if project == "" {
		writeProjectError(w, "project_required", "project is required: the work runs in a Project the Agent is attached to")
		return false
	}
	if agent != nil && agent.Name != "" && !agentHasProjectName(agent, project) {
		projects := agentProjectNames(agent)
		if len(projects) == 0 {
			writeProjectError(w, "project_not_attached", "project "+project+" is not attached to agent "+agent.Name)
			return false
		}
		writeProjectError(w, "project_not_attached", fmt.Sprintf("project %s is not attached to agent %s; attached projects: %s", project, agent.Name, strings.Join(projects, ", ")))
		return false
	}

	var p kubeadpv1alpha1.Project
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: project}, &p); err != nil {
		if !apierrors.IsNotFound(err) {
			writeK8sError(w, "Failed to get project", err)
			return false
		}
		// No Project record yet: nothing to validate a repository against. An
		// empty project that carries no repositories is still valid.
		if repository == "" {
			return true
		}
		writeError(w, http.StatusBadRequest, "Invalid project", "project "+project+" does not exist")
		return false
	}

	if repository != "" {
		for _, r := range p.Spec.Repos {
			if r.Name == repository {
				return true
			}
		}
		// The Project's own name is the repository only for a Project without
		// repositories; a Project that has repositories must name one of them.
		if repository == p.Name && len(p.Spec.Repos) == 0 {
			return true
		}
		writeProjectError(w, "repository_unknown", fmt.Sprintf("repository %s is not one of the repositories of project %s", repository, p.Name))
		return false
	}

	// No repository named: the Project must not need one.
	if len(p.Spec.Repos) > 1 {
		writeProjectError(w, "repository_required", fmt.Sprintf("project %s has several repositories (%s); name one", p.Name, projectRepoNames(&p)))
		return false
	}
	return true
}

// writeK8sError maps Kubernetes API status errors to the appropriate HTTP status
// code instead of returning 500 for every failure, and strips "<nil>: " noise.
func writeK8sError(w http.ResponseWriter, title string, err error) {
	status := http.StatusInternalServerError
	switch {
	case apierrors.IsInvalid(err):
		status = http.StatusUnprocessableEntity
	case apierrors.IsAlreadyExists(err), apierrors.IsConflict(err):
		status = http.StatusConflict
	case apierrors.IsNotFound(err):
		status = http.StatusNotFound
	case apierrors.IsBadRequest(err):
		status = http.StatusBadRequest
	case apierrors.IsForbidden(err):
		status = http.StatusForbidden
	case apierrors.IsTooManyRequests(err):
		status = http.StatusTooManyRequests
	}
	msg := strings.ReplaceAll(err.Error(), "<nil>: ", "")
	writeError(w, status, title, msg)
}

// writeWorkerError reports a kubeadp-agent worker failure. A 4xx answer from
// the worker is the caller's problem (nothing to export, unknown job, bad
// input) and is passed through; a 503 (not_ready) is retryable and is also
// passed through so clients can distinguish "worker not ready yet" from a real
// failure; anything else is a bad gateway.
func writeWorkerError(w http.ResponseWriter, err error) {
	var apiErr *kubeadp.APIError
	if errors.As(err, &apiErr) && ((apiErr.Status >= 400 && apiErr.Status < 500) || apiErr.Status == http.StatusNotImplemented || apiErr.Status == http.StatusServiceUnavailable) {
		// A rate limit answer from the worker carries Retry-After; pass it through so
		// clients (e.g. the explicit quota/refresh probe) know when to retry.
		if apiErr.RetryAfter != "" {
			w.Header().Set("Retry-After", apiErr.RetryAfter)
		}
		if apiErr.Code != "" {
			// Surface the worker's machine-readable error code (e.g.
			// "unsupported") instead of the numeric HTTP status so clients can
			// branch on it without parsing the message.
			writeJSON(w, apiErr.Status, types.ErrorResponse{
				Error:   "WorkerError",
				Message: err.Error(),
				Code:    apiErr.Code,
			})
			return
		}
		writeError(w, apiErr.Status, "WorkerError", err.Error())
		return
	}
	writeError(w, http.StatusBadGateway, "WorkerError", err.Error())
}

// clientFromContext returns the impersonated client from context or falls back to the default.
func clientFromContext(ctx context.Context, defaultClient client.Client) client.Client {
	if c, ok := ctx.Value(ClientContextKey{}).(client.Client); ok && c != nil {
		return c
	}
	return defaultClient
}

// clientsetFromContext returns the impersonated clientset from context or falls back to the default.
func clientsetFromContext(ctx context.Context, defaultClientset kubernetes.Interface) kubernetes.Interface {
	if cs, ok := ctx.Value(ClientsetContextKey{}).(kubernetes.Interface); ok && cs != nil {
		return cs
	}
	return defaultClientset
}

// allowLoopbackWorkers lets validateServerURL accept loopback hosts. It is false
// in production and is switched on only by the handler tests, which run the
// worker as a local fake.
var allowLoopbackWorkers bool

// validateServerURL ensures the URL points to an in-cluster Kubernetes service.
// This prevents SSRF if the Agent status is tampered with (e.g., via direct
// status patch or a compromised controller).
func validateServerURL(rawURL string, clusterDomain string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" {
		return fmt.Errorf("URL scheme must be http, got %q", u.Scheme)
	}
	host := u.Hostname()
	if allowLoopbackWorkers && (host == "127.0.0.1" || host == "localhost") {
		return nil
	}
	if !strings.HasSuffix(host, ".svc."+clusterDomain) {
		return fmt.Errorf("URL host must be a cluster-local service, got %q", host)
	}
	if u.User != nil {
		return fmt.Errorf("URL must not contain userinfo")
	}
	return nil
}

// writeResourceOutput writes a Kubernetes resource as JSON or YAML depending on the output query parameter
func writeResourceOutput(w http.ResponseWriter, r *http.Request, statusCode int, obj client.Object, jsonResponse interface{}) {
	output := r.URL.Query().Get("output")
	if output == "yaml" {
		// managedFields is server bookkeeping and makes the YAML unusable for editing.
		obj.SetManagedFields(nil)
		data, err := json.Marshal(obj)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Failed to marshal resource", err.Error())
			return
		}
		yamlData, err := yaml.JSONToYAML(data)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Failed to convert to YAML", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/x-yaml")
		w.WriteHeader(statusCode)
		_, _ = w.Write(yamlData)
		return
	}
	writeJSON(w, statusCode, jsonResponse)
}

// credentialsToInfo converts CRD credentials to API response format (without exposing secrets).
func credentialsToInfo(creds []kubeadpv1alpha1.Credential) []types.CredentialInfo {
	if len(creds) == 0 {
		return nil
	}
	result := make([]types.CredentialInfo, 0, len(creds))
	for _, cred := range creds {
		info := types.CredentialInfo{
			Name:      cred.Name,
			SecretRef: cred.SecretRef.Name,
		}
		if cred.MountPath != nil {
			info.MountPath = *cred.MountPath
		}
		if cred.Env != nil {
			info.Env = *cred.Env
		}
		result = append(result, info)
	}
	return result
}

// contextsToItems converts CRD context items to API response format.
func contextsToItems(ctxs []kubeadpv1alpha1.ContextItem) []types.ContextItem {
	if len(ctxs) == 0 {
		return nil
	}
	result := make([]types.ContextItem, 0, len(ctxs))
	for _, ctx := range ctxs {
		item := types.ContextItem{
			Name:        ctx.Name,
			Description: ctx.Description,
			Type:        string(ctx.Type),
			MountPath:   ctx.MountPath,
		}
		if ctx.Git != nil && ctx.Git.Sync != nil {
			item.Sync = &types.GitSyncConfig{
				Enabled: ctx.Git.Sync.Enabled,
				Policy:  string(ctx.Git.Sync.Policy),
			}
			if ctx.Git.Sync.Interval.Duration > 0 {
				item.Sync.Interval = ctx.Git.Sync.Interval.Duration.String()
			}
		}
		result = append(result, item)
	}
	return result
}

// skillsToInfo converts CRD skill sources to API response format.
func skillsToInfo(skills []kubeadpv1alpha1.SkillSource) []types.SkillInfo {
	if len(skills) == 0 {
		return nil
	}
	result := make([]types.SkillInfo, 0, len(skills))
	for _, s := range skills {
		info := types.SkillInfo{Name: s.Name}
		if s.Git != nil {
			info.Git = &types.GitSkillInfo{
				Repository: s.Git.Repository,
				Ref:        s.Git.Ref,
				Path:       s.Git.Path,
				Names:      s.Git.Names,
			}
		}
		result = append(result, info)
	}
	return result
}

// conditionsToResponse converts CRD conditions to API response format.
func conditionsToResponse(conds []metav1.Condition) []types.Condition {
	if len(conds) == 0 {
		return nil
	}
	result := make([]types.Condition, 0, len(conds))
	for _, c := range conds {
		result = append(result, types.Condition{
			Type:    c.Type,
			Status:  string(c.Status),
			Reason:  c.Reason,
			Message: c.Message,
		})
	}
	return result
}

// roleOrNil returns a pointer to the role, or nil when it is unset.
func roleOrNil(r kubeadpv1alpha1.AgentRole) *kubeadpv1alpha1.AgentRole {
	if r == "" {
		return nil
	}
	return &r
}
