// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

type ProjectHandler struct {
	ObjectHandler[kubeadpv1alpha1.Project, *kubeadpv1alpha1.Project, types.ProjectResponse]
	clusterDomain  string
	workerClientFn func(context.Context, string, string) (*kubeadp.Client, error)
}

type projectKind struct{}

func (projectKind) KindName() string { return "Project" }
func (projectKind) ErrorTexts() ErrorTexts {
	return ErrorTexts{
		List:   "Failed to list projects",
		Create: "Failed to create project",
		Update: "Failed to update project",
		Delete: "Failed to delete project",
	}
}

func (projectKind) WriteNotFound(w http.ResponseWriter, op, name string, err error) bool {
	if op == "get" && apierrors.IsNotFound(err) {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("Project %q not found", name))
		return true
	}
	if op == "update" || op == "delete" {
		writeK8sError(w, "Project not found", err)
		return true
	}
	return false
}

func (projectKind) NewList() (client.ObjectList, func() []kubeadpv1alpha1.Project) {
	l := &kubeadpv1alpha1.ProjectList{}
	return l, func() []kubeadpv1alpha1.Project { return l.Items }
}

func (projectKind) ToResp(p *kubeadpv1alpha1.Project, _ bool) types.ProjectResponse {
	return projectToResponse(p)
}

func (projectKind) WrapList(items []types.ProjectResponse, _ int, _ *types.Pagination) any {
	return types.ProjectListResponse{Projects: items}
}

func (projectKind) DecodeCreate(w http.ResponseWriter, r *http.Request, ns string) (*kubeadpv1alpha1.Project, bool) {
	var req struct {
		Name string `json:"name"`
		kubeadpv1alpha1.ProjectSpec
		Spec *kubeadpv1alpha1.ProjectSpec `json:"spec,omitempty"`
	}
	if !decodeJSON(w, r, &req, "invalid_request") || !requireName(w, req.Name, "invalid_request") {
		return nil, false
	}
	spec := req.ProjectSpec
	if req.Spec != nil {
		spec = *req.Spec
	}
	return &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: ns},
		Spec:       spec,
	}, true
}

func (projectKind) DecodeUpdate(w http.ResponseWriter, r *http.Request, proj *kubeadpv1alpha1.Project) (func(), bool) {
	var spec kubeadpv1alpha1.ProjectSpec
	if !decodeJSON(w, r, &spec, "invalid_request") {
		return nil, false
	}
	return func() { proj.Spec = spec }, true
}

func (projectKind) BeforeDelete(ctx context.Context, k8s client.Client, w http.ResponseWriter, ns, name string) bool {
	var agents kubeadpv1alpha1.AgentList
	if err := k8s.List(ctx, &agents, client.InNamespace(ns)); err != nil {
		writeK8sError(w, "Failed to check project references", err)
		return false
	}
	var refs []string
	for i := range agents.Items {
		if agentHasProjectName(&agents.Items[i], name) {
			refs = append(refs, "agent/"+agents.Items[i].Name)
		}
	}
	if len(refs) == 0 {
		return true
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":       "project_in_use",
		"message":     fmt.Sprintf("Project %q is still referenced by %v", name, refs),
		"referencing": refs,
	})
	return false
}

func NewProjectHandler(c client.Client, clusterDomain string) *ProjectHandler {
	return &ProjectHandler{
		clusterDomain: clusterDomain,
		ObjectHandler: newObjectHandler(c, projectKind{}),
	}
}

func projectContextsFor(p *kubeadpv1alpha1.Project) []types.ContextItem {
	return assignContextIds(contextsToItems(projectContexts(p)))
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
	resp := types.ProjectResponse{
		Name:          p.Name,
		Namespace:     p.Namespace,
		Generation:    p.Generation,
		DisplayName:   p.Spec.DisplayName,
		Description:   p.Spec.Description,
		Repos:         repos,
		Agents:        append([]string{}, p.Status.Agents...),
		Contexts:      projectContextsFor(p),
		Valid:         meta.IsStatusConditionTrue(p.Status.Conditions, "Valid"),
		Spec:          p.Spec.DeepCopy(),
		Secrets:       append([]kubeadpv1alpha1.ProjectSecretStatus(nil), p.Status.Secrets...),
		HindsightBank: p.Status.HindsightBank,
		Conditions:    conditionsToResponse(p.Status.Conditions),
	}
	if !p.CreationTimestamp.IsZero() {
		t := p.CreationTimestamp.Time
		resp.CreatedAt = &t
	}
	return resp
}

func (h *ProjectHandler) GetContext(w http.ResponseWriter, r *http.Request) {
	ns, _, key := h.key(r)
	k8s := h.getClient(r.Context())
	proj, ok := h.get(w, r, k8s, key, "get")
	if !ok {
		return
	}
	found := findContextByID(projectContextsFor(proj), chi.URLParam(r, "context"))
	if found == nil {
		writeError(w, http.StatusNotFound, "ContextNotFound", "context not found on the project")
		return
	}
	if resp, err := resolveContextContent(r.Context(), k8s, ns, *found); err != nil {
		writeK8sError(w, "Failed to read context content", err)
	} else {
		writeJSON(w, http.StatusOK, resp)
	}
}

func (h *ProjectHandler) Branches(w http.ResponseWriter, r *http.Request) {
	ns, name, key := h.key(r)
	repo := chi.URLParam(r, "repo")
	k8s := h.getClient(r.Context())
	proj, ok := h.get(w, r, k8s, key, "get")
	if !ok {
		return
	}
	found := false
	for _, pr := range proj.Spec.Repos {
		found = found || pr.Name == repo
	}
	if !found {
		writeError(w, http.StatusNotFound, "repo_not_found", fmt.Sprintf("Repository %q not found in project %q", repo, name))
		return
	}
	agent := findReadyProjectAgent(r.Context(), k8s, ns, proj)
	if agent == nil {
		writeError(w, http.StatusConflict, "no_ready_agent", fmt.Sprintf("No ready agent is attached to project %q to list branches for repository %q", name, repo))
		return
	}
	var wc *kubeadp.Client
	var err error
	if h.workerClientFn != nil {
		wc, err = h.workerClientFn(r.Context(), ns, agent.Name)
	} else {
		wc, _, err = (&AgentWorkerHandler{defaultClient: h.defaultClient, clusterDomain: h.clusterDomain}).resolveAgentClient(r.Context(), ns, agent.Name)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, "worker_unavailable", err.Error())
		return
	}
	resp, err := wc.ProjectBranches(r.Context(), controller.WorkerRepository(agent, name, repo))
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	if resp.Branches == nil {
		resp.Branches = []string{}
	}
	writeJSON(w, http.StatusOK, types.ProjectBranchesResponse{Branches: resp.Branches, Default: resp.Default})
}

func findReadyProjectAgent(ctx context.Context, k8s client.Client, ns string, proj *kubeadpv1alpha1.Project) *kubeadpv1alpha1.Agent {
	for _, name := range proj.Status.Agents {
		var ag kubeadpv1alpha1.Agent
		if k8s.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &ag) == nil && ag.Status.Ready && ag.Status.URL != "" {
			return &ag
		}
	}
	var list kubeadpv1alpha1.AgentList
	if k8s.List(ctx, &list, client.InNamespace(ns)) != nil {
		return nil
	}
	for i := range list.Items {
		if ag := &list.Items[i]; ag.Status.Ready && ag.Status.URL != "" {
			for _, ref := range ag.Spec.Projects {
				if ref.Name == proj.Name {
					return ag
				}
			}
		}
	}
	return nil
}
