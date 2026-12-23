// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// ProjectHandler handles Project REST endpoints.
type ProjectHandler struct {
	defaultClient client.Client
	clusterDomain string
	// workerClientFn allows tests to inject a fake worker client.
	workerClientFn func(ctx context.Context, namespace, agentName string) (*kubeadp.Client, error)
}

// NewProjectHandler creates a new ProjectHandler.
func NewProjectHandler(c client.Client, clusterDomain string) *ProjectHandler {
	return &ProjectHandler{
		defaultClient: c,
		clusterDomain: clusterDomain,
	}
}

func (h *ProjectHandler) resolveWorkerClient(ctx context.Context, namespace, agentName string) (*kubeadp.Client, error) {
	if h.workerClientFn != nil {
		return h.workerClientFn(ctx, namespace, agentName)
	}
	aw := &AgentWorkerHandler{
		defaultClient: h.defaultClient,
		clusterDomain: h.clusterDomain,
	}
	wc, _, err := aw.resolveAgentClient(ctx, namespace, agentName)
	return wc, err
}

func projectToResponse(p *kubeadpv1alpha1.Project) types.ProjectResponse {
	repos := make([]types.ProjectRepoResponse, 0, len(p.Spec.Repos))
	for _, r := range p.Spec.Repos {
		repos = append(repos, types.ProjectRepoResponse{
			Name:          r.Name,
			URL:           redactAddress(r.Git.Repository),
			DefaultBranch: r.Git.Ref,
		})
	}
	agents := make([]string, len(p.Status.Agents))
	copy(agents, p.Status.Agents)

	var secrets []kubeadpv1alpha1.ProjectSecretStatus
	if len(p.Status.Secrets) > 0 {
		secrets = make([]kubeadpv1alpha1.ProjectSecretStatus, len(p.Status.Secrets))
		copy(secrets, p.Status.Secrets)
	}

	var conditions []types.Condition
	if len(p.Status.Conditions) > 0 {
		conditions = make([]types.Condition, 0, len(p.Status.Conditions))
		for _, c := range p.Status.Conditions {
			conditions = append(conditions, types.Condition{
				Type:    c.Type,
				Status:  string(c.Status),
				Reason:  c.Reason,
				Message: c.Message,
			})
		}
	}

	resp := types.ProjectResponse{
		Name:          p.Name,
		Namespace:     p.Namespace,
		Generation:    p.Generation,
		DisplayName:   p.Spec.DisplayName,
		Description:   p.Spec.Description,
		Repos:         repos,
		Agents:        agents,
		Contexts:      projectContextsFor(p),
		Valid:         meta.IsStatusConditionTrue(p.Status.Conditions, "Valid"),
		Spec:          p.Spec.DeepCopy(),
		Secrets:       secrets,
		HindsightBank: p.Status.HindsightBank,
		Conditions:    conditions,
	}
	if !p.CreationTimestamp.IsZero() {
		t := p.CreationTimestamp.Time
		resp.CreatedAt = &t
	}
	return resp
}

// projectContextsFor returns the unified contexts of a project (its Git
// repositories, its contexts and its skills) with stable ids. It is the single
// rule shared by the listed contexts and the content endpoint.
func projectContextsFor(p *kubeadpv1alpha1.Project) []types.ContextItem {
	return assignContextIds(contextsToItems(projectContexts(p)))
}

// GetContext handles GET /api/v1/namespaces/{namespace}/projects/{name}/contexts/{context}.
// It returns the content of one of the project's unified contexts, addressed by
// its stable id: a Text context returns its text, a ConfigMap context returns its
// files, and a Git or Skill context returns its redacted source. The ConfigMap is
// read as the caller, so a caller without rights gets a 403.
func (h *ProjectHandler) GetContext(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	id := chi.URLParam(r, "context")
	k8sClient := clientFromContext(r.Context(), h.defaultClient)

	var proj kubeadpv1alpha1.Project
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &proj); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("Project %q not found", name))
			return
		}
		writeK8sError(w, "Failed to get Project", err)
		return
	}

	found := findContextByID(projectContextsFor(&proj), id)
	if found == nil {
		writeError(w, http.StatusNotFound, "ContextNotFound", "context not found on the project")
		return
	}

	resp, err := resolveContextContent(r.Context(), k8sClient, ns, *found)
	if err != nil {
		writeK8sError(w, "Failed to read context content", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// List handles GET /api/v1/namespaces/{namespace}/projects.
func (h *ProjectHandler) List(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	k8sClient := clientFromContext(r.Context(), h.defaultClient)

	var list kubeadpv1alpha1.ProjectList
	if err := k8sClient.List(r.Context(), &list, client.InNamespace(ns)); err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}

	projects := make([]types.ProjectResponse, 0, len(list.Items))
	for i := range list.Items {
		projects = append(projects, projectToResponse(&list.Items[i]))
	}

	writeJSON(w, http.StatusOK, types.ProjectListResponse{Projects: projects})
}

// Get handles GET /api/v1/namespaces/{namespace}/projects/{name}.
func (h *ProjectHandler) Get(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := clientFromContext(r.Context(), h.defaultClient)

	var proj kubeadpv1alpha1.Project
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &proj); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("Project %q not found", name))
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error())
		return
	}

	writeJSON(w, http.StatusOK, projectToResponse(&proj))
}

// Branches handles GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches.
func (h *ProjectHandler) Branches(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	repo := chi.URLParam(r, "repo")
	k8sClient := clientFromContext(r.Context(), h.defaultClient)

	var proj kubeadpv1alpha1.Project
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &proj); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("Project %q not found", name))
			return
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error())
		return
	}

	repoFound := false
	for _, pr := range proj.Spec.Repos {
		if pr.Name == repo {
			repoFound = true
			break
		}
	}
	if !repoFound {
		writeError(w, http.StatusNotFound, "repo_not_found", fmt.Sprintf("Repository %q not found in project %q", repo, name))
		return
	}

	agentName := h.findReadyWorkerAgent(r.Context(), k8sClient, ns, &proj)
	if agentName == "" {
		writeError(
			w,
			http.StatusConflict,
			"no_ready_agent",
			fmt.Sprintf("No ready agent is attached to project %q to list branches for repository %q", name, repo),
		)
		return
	}

	wc, err := h.resolveWorkerClient(r.Context(), ns, agentName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "worker_unavailable", err.Error())
		return
	}

	resp, err := wc.ProjectBranches(r.Context(), repo)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	branches := resp.Branches
	if branches == nil {
		branches = []string{}
	}
	writeJSON(w, http.StatusOK, types.ProjectBranchesResponse{
		Branches: branches,
		Default:  resp.Default,
	})
}

func (h *ProjectHandler) findReadyWorkerAgent(ctx context.Context, k8sClient client.Client, ns string, proj *kubeadpv1alpha1.Project) string {
	for _, candidate := range proj.Status.Agents {
		var agent kubeadpv1alpha1.Agent
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: candidate}, &agent); err != nil {
			continue
		}
		if isReadyWorkerAgent(&agent) {
			return agent.Name
		}
	}

	var list kubeadpv1alpha1.AgentList
	if err := k8sClient.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return ""
	}
	for i := range list.Items {
		agent := &list.Items[i]
		if !isReadyWorkerAgent(agent) {
			continue
		}
		for _, ref := range agent.Spec.Projects {
			if ref.Name == proj.Name {
				return agent.Name
			}
		}
	}
	return ""
}

func isReadyWorkerAgent(agent *kubeadpv1alpha1.Agent) bool {
	if agent.Spec.Role == kubeadpv1alpha1.AgentRoleOrchestrator {
		return false
	}
	return agent.Status.Ready && agent.Status.URL != ""
}

// Create handles POST /api/v1/namespaces/{namespace}/projects.
func (h *ProjectHandler) Create(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	var req struct {
		Name            string                                  `json:"name"`
		DisplayName     string                                  `json:"displayName,omitempty"`
		Description     string                                  `json:"description,omitempty"`
		Repos           []kubeadpv1alpha1.ProjectRepo           `json:"repos,omitempty"`
		Contexts        []kubeadpv1alpha1.ContextItem           `json:"contexts,omitempty"`
		Skills          []kubeadpv1alpha1.SkillSource           `json:"skills,omitempty"`
		Plugins         []kubeadpv1alpha1.PluginSpec            `json:"plugins,omitempty"`
		Credentials     []kubeadpv1alpha1.Credential            `json:"credentials,omitempty"`
		ExternalSecrets []kubeadpv1alpha1.ProjectExternalSecret `json:"externalSecrets,omitempty"`
		Hindsight       *kubeadpv1alpha1.ProjectHindsight       `json:"hindsight,omitempty"`
		Spec            *kubeadpv1alpha1.ProjectSpec            `json:"spec,omitempty"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "name is required")
		return
	}
	spec := kubeadpv1alpha1.ProjectSpec{
		DisplayName:     req.DisplayName,
		Description:     req.Description,
		Repos:           req.Repos,
		Contexts:        req.Contexts,
		Skills:          req.Skills,
		Plugins:         req.Plugins,
		Credentials:     req.Credentials,
		ExternalSecrets: req.ExternalSecrets,
		Hindsight:       req.Hindsight,
	}
	if req.Spec != nil {
		spec = *req.Spec
		if req.DisplayName != "" {
			spec.DisplayName = req.DisplayName
		}
		if req.Description != "" {
			spec.Description = req.Description
		}
		if len(req.Repos) > 0 {
			spec.Repos = req.Repos
		}
		if len(req.Contexts) > 0 {
			spec.Contexts = req.Contexts
		}
		if len(req.Skills) > 0 {
			spec.Skills = req.Skills
		}
		if len(req.Plugins) > 0 {
			spec.Plugins = req.Plugins
		}
		if len(req.Credentials) > 0 {
			spec.Credentials = req.Credentials
		}
		if len(req.ExternalSecrets) > 0 {
			spec.ExternalSecrets = req.ExternalSecrets
		}
		if req.Hindsight != nil {
			spec.Hindsight = req.Hindsight
		}
	}
	proj := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name:      req.Name,
			Namespace: ns,
		},
		Spec: spec,
	}
	k8sClient := clientFromContext(r.Context(), h.defaultClient)
	if err := k8sClient.Create(r.Context(), proj); err != nil {
		writeK8sError(w, "Failed to create project", err)
		return
	}
	writeJSON(w, http.StatusCreated, projectToResponse(proj))
}

// Update handles PUT /api/v1/namespaces/{namespace}/projects/{name}.
func (h *ProjectHandler) Update(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	var spec kubeadpv1alpha1.ProjectSpec
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	k8sClient := clientFromContext(r.Context(), h.defaultClient)
	var proj kubeadpv1alpha1.Project
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &proj); err != nil {
		writeK8sError(w, "Project not found", err)
		return
	}
	proj.Spec = spec
	if err := k8sClient.Update(r.Context(), &proj); err != nil {
		writeK8sError(w, "Failed to update project", err)
		return
	}
	writeJSON(w, http.StatusOK, projectToResponse(&proj))
}

// Patch handles PATCH /api/v1/namespaces/{namespace}/projects/{name}. It changes
// the fields of the Project spec that the request names and leaves the rest as is.
func (h *ProjectHandler) Patch(w http.ResponseWriter, r *http.Request) {
	proj, ok := patchSpec[kubeadpv1alpha1.Project](w, r, clientFromContext(r.Context(), h.defaultClient), "Project")
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, projectToResponse(proj))
}

// Delete handles DELETE /api/v1/namespaces/{namespace}/projects/{name}.
// Deletion is blocked while any Agent or Team references the Project.
func (h *ProjectHandler) Delete(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := clientFromContext(r.Context(), h.defaultClient)
	ctx := r.Context()

	var referencing []string
	var agents kubeadpv1alpha1.AgentList
	if err := k8sClient.List(ctx, &agents, client.InNamespace(ns)); err != nil {
		writeK8sError(w, "Failed to check project references", err)
		return
	}
	for i := range agents.Items {
		for _, ref := range agents.Items[i].Spec.Projects {
			if ref.Name == name {
				referencing = append(referencing, "agent/"+agents.Items[i].Name)
				break
			}
		}
	}
	var teams kubeadpv1alpha1.TeamList
	if err := k8sClient.List(ctx, &teams, client.InNamespace(ns)); err != nil {
		writeK8sError(w, "Failed to check project references", err)
		return
	}
	for i := range teams.Items {
		if teams.Items[i].Spec.Defaults != nil {
			for _, p := range teams.Items[i].Spec.Defaults.Projects {
				if p == name {
					referencing = append(referencing, "team/"+teams.Items[i].Name)
					break
				}
			}
		}
	}
	if len(referencing) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":       "project_in_use",
			"message":     fmt.Sprintf("Project %q is still referenced by %v", name, referencing),
			"referencing": referencing,
		})
		return
	}

	var proj kubeadpv1alpha1.Project
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &proj); err != nil {
		writeK8sError(w, "Project not found", err)
		return
	}
	if err := k8sClient.Delete(ctx, &proj); err != nil {
		writeK8sError(w, "Failed to delete project", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
