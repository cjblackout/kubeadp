// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"
	"sort"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// AgentTemplateHandler handles agent template-related HTTP requests
type AgentTemplateHandler struct {
	defaultClient client.Client
}

// NewAgentTemplateHandler creates a new AgentTemplateHandler
func NewAgentTemplateHandler(c client.Client) *AgentTemplateHandler {
	return &AgentTemplateHandler{defaultClient: c}
}

func (h *AgentTemplateHandler) getClient(ctx context.Context) client.Client {
	return clientFromContext(ctx, h.defaultClient)
}

// ListAll returns all agent templates across all namespaces with filtering and pagination
func (h *AgentTemplateHandler) ListAll(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	filterOpts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}

	var tmplList kubeadpv1alpha1.AgentTemplateList
	listOpts := BuildListOptions("", filterOpts)

	if err := k8sClient.List(ctx, &tmplList, listOpts...); err != nil {
		writeK8sError(w, "Failed to list agent templates", err)
		return
	}

	// Filter by name (in-memory)
	var filteredItems []kubeadpv1alpha1.AgentTemplate
	for _, tmpl := range tmplList.Items {
		if MatchesNameFilter(tmpl.Name, filterOpts.Name) {
			filteredItems = append(filteredItems, tmpl)
		}
	}

	// Sort by CreationTimestamp
	sort.Slice(filteredItems, func(i, j int) bool {
		if filterOpts.SortOrder == "asc" {
			return filteredItems[i].CreationTimestamp.Before(&filteredItems[j].CreationTimestamp)
		}
		return filteredItems[j].CreationTimestamp.Before(&filteredItems[i].CreationTimestamp)
	})

	totalCount := len(filteredItems)

	// Apply pagination bounds
	start := min(filterOpts.Offset, totalCount)
	end := min(start+filterOpts.Limit, totalCount)

	paginatedItems := filteredItems[start:end]
	hasMore := end < totalCount

	// Count referencing agents for each template
	agentCounts := h.countReferencingAgents(ctx, k8sClient, paginatedItems)

	response := types.AgentTemplateListResponse{
		Templates: make([]types.AgentTemplateResponse, 0, len(paginatedItems)),
		Total:     totalCount,
		Pagination: &types.Pagination{
			Limit:      filterOpts.Limit,
			Offset:     filterOpts.Offset,
			TotalCount: totalCount,
			HasMore:    hasMore,
		},
	}

	for i, tmpl := range paginatedItems {
		resp := templateToResponse(&tmpl)
		resp.AgentCount = agentCounts[i]
		response.Templates = append(response.Templates, resp)
	}

	writeJSON(w, http.StatusOK, response)
}

// List returns all agent templates in a namespace with filtering and pagination
func (h *AgentTemplateHandler) List(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	filterOpts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}

	var tmplList kubeadpv1alpha1.AgentTemplateList
	listOpts := BuildListOptions(namespace, filterOpts)

	if err := k8sClient.List(ctx, &tmplList, listOpts...); err != nil {
		writeK8sError(w, "Failed to list agent templates", err)
		return
	}

	// Filter by name (in-memory)
	var filteredItems []kubeadpv1alpha1.AgentTemplate
	for _, tmpl := range tmplList.Items {
		if MatchesNameFilter(tmpl.Name, filterOpts.Name) {
			filteredItems = append(filteredItems, tmpl)
		}
	}

	// Sort by CreationTimestamp
	sort.Slice(filteredItems, func(i, j int) bool {
		if filterOpts.SortOrder == "asc" {
			return filteredItems[i].CreationTimestamp.Before(&filteredItems[j].CreationTimestamp)
		}
		return filteredItems[j].CreationTimestamp.Before(&filteredItems[i].CreationTimestamp)
	})

	totalCount := len(filteredItems)

	// Apply pagination bounds
	start := min(filterOpts.Offset, totalCount)
	end := min(start+filterOpts.Limit, totalCount)

	paginatedItems := filteredItems[start:end]
	hasMore := end < totalCount

	// Count referencing agents for each template
	agentCounts := h.countReferencingAgents(ctx, k8sClient, paginatedItems)

	response := types.AgentTemplateListResponse{
		Templates: make([]types.AgentTemplateResponse, 0, len(paginatedItems)),
		Total:     totalCount,
		Pagination: &types.Pagination{
			Limit:      filterOpts.Limit,
			Offset:     filterOpts.Offset,
			TotalCount: totalCount,
			HasMore:    hasMore,
		},
	}

	for i, tmpl := range paginatedItems {
		resp := templateToResponse(&tmpl)
		resp.AgentCount = agentCounts[i]
		response.Templates = append(response.Templates, resp)
	}

	writeJSON(w, http.StatusOK, response)
}

// Get returns a specific agent template with referencing agents
func (h *AgentTemplateHandler) Get(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var tmpl kubeadpv1alpha1.AgentTemplate
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &tmpl); err != nil {
		writeK8sError(w, "Failed to get AgentTemplate", err)
		return
	}

	resp := templateToResponse(&tmpl)
	resp.Spec = &tmpl.Spec

	// Count referencing agents
	var agentList kubeadpv1alpha1.AgentList
	if err := k8sClient.List(ctx, &agentList,
		client.InNamespace(namespace),
		client.MatchingLabels{controller.LabelAgentTemplate: name},
	); err == nil {
		resp.AgentCount = len(agentList.Items)
	}

	writeResourceOutput(w, r, http.StatusOK, &tmpl, resp)
}

// templateContexts returns an agent template's contexts with stable ids. It is
// the single rule shared by the listed contexts and the content endpoint.
func templateContexts(tmpl *kubeadpv1alpha1.AgentTemplate) []types.ContextItem {
	return assignContextIds(contextsToItems(tmpl.Spec.Contexts))
}

// GetContext returns the content of a single context of an Agent Template,
// addressed by the context's stable id. A Text context returns its text, a
// ConfigMap context returns its files (one key, or all), and a Git, Skill or
// URL context returns its redacted source. The ConfigMap is read as the caller,
// so a caller without rights gets a 403.
func (h *AgentTemplateHandler) GetContext(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	id := chi.URLParam(r, "context")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var tmpl kubeadpv1alpha1.AgentTemplate
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &tmpl); err != nil {
		writeK8sError(w, "Failed to get AgentTemplate", err)
		return
	}

	found := findContextByID(templateContexts(&tmpl), id)
	if found == nil {
		writeError(w, http.StatusNotFound, "ContextNotFound", "context not found on the agent template")
		return
	}

	resp, err := resolveContextContent(ctx, k8sClient, namespace, *found)
	if err != nil {
		writeK8sError(w, "Failed to read context content", err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// Create creates a new agent template
func (h *AgentTemplateHandler) Create(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	tmpl := &kubeadpv1alpha1.AgentTemplate{}
	if !decodeManifest(w, r, tmpl) {
		return
	}
	if tmpl.Name == "" {
		writeError(w, http.StatusBadRequest, "metadata.name is required", "")
		return
	}
	tmpl.Namespace = namespace

	if err := k8sClient.Create(ctx, tmpl); err != nil {
		if apierrors.IsAlreadyExists(err) {
			writeError(w, http.StatusConflict, "AgentTemplate already exists", err.Error())
			return
		}
		writeK8sError(w, "Failed to create agent template", err)
		return
	}

	writeJSON(w, http.StatusCreated, templateToResponse(tmpl))
}

// Delete deletes an agent template
func (h *AgentTemplateHandler) Delete(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var tmpl kubeadpv1alpha1.AgentTemplate
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &tmpl); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "AgentTemplate not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get agent template", err)
		return
	}

	if err := k8sClient.Delete(ctx, &tmpl); err != nil {
		writeK8sError(w, "Failed to delete agent template", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Patch changes the fields of the Agent Template spec that the request names.
func (h *AgentTemplateHandler) Patch(w http.ResponseWriter, r *http.Request) {
	tmpl, ok := patchSpec[kubeadpv1alpha1.AgentTemplate](w, r, h.getClient(r.Context()), "agent template")
	if !ok {
		return
	}
	resp := templateToResponse(tmpl)
	resp.Spec = &tmpl.Spec
	writeJSON(w, http.StatusOK, resp)
}

// Update replaces the Agent Template spec from a manifest.
func (h *AgentTemplateHandler) Update(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var submitted kubeadpv1alpha1.AgentTemplate
	if !decodeManifest(w, r, &submitted) {
		return
	}

	var existing kubeadpv1alpha1.AgentTemplate
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &existing); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "AgentTemplate not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get agent template", err)
		return
	}

	existing.Spec = submitted.Spec
	if err := k8sClient.Update(ctx, &existing); err != nil {
		writeK8sError(w, "Failed to update agent template", err)
		return
	}

	writeResourceOutput(w, r, http.StatusOK, &existing, templateToResponse(&existing))
}

// templateToResponse converts an AgentTemplate CRD to an API response
func templateToResponse(tmpl *kubeadpv1alpha1.AgentTemplate) types.AgentTemplateResponse {
	return types.AgentTemplateResponse{
		Name:             tmpl.Name,
		Namespace:        tmpl.Namespace,
		AgentImage:       tmpl.Spec.AgentImage,
		KubeadpImage:     tmpl.Spec.KubeadpImage,
		WorkspaceDir:     tmpl.Spec.WorkspaceDir,
		ContextsCount:    len(tmpl.Spec.Contexts),
		CredentialsCount: len(tmpl.Spec.Credentials),
		SkillsCount:      len(tmpl.Spec.Skills),
		PluginsCount:     len(tmpl.Spec.Plugins),
		Plugins:          pluginsToInfo(tmpl.Spec.Plugins),
		MCPServers:       tmpl.Spec.MCPServers,
		Config:           rawExtensionToMap(tmpl.Spec.Config),
		CreatedAt:        tmpl.CreationTimestamp.Time,
		Labels:           tmpl.Labels,
		Conditions:       conditionsToResponse(tmpl.Status.Conditions),
		Credentials:      credentialsToInfo(tmpl.Spec.Credentials),
		Contexts:         templateContexts(tmpl),
		Skills:           skillsToInfo(tmpl.Spec.Skills),
		Engine:           tmpl.Spec.Engine,
		Role:             roleOrNil(tmpl.Spec.Role),
		Worker:           tmpl.Spec.Worker,
		Generation:       tmpl.Generation,
		TeamRef:          tmpl.Spec.TeamRef,
		ProjectRef:       tmpl.Spec.ProjectRef,
		PodSpec:          tmpl.Spec.PodSpec,
		UpdatePolicy:     updatePolicyToInfo(tmpl.Spec.UpdatePolicy),
	}
}

// updatePolicyToInfo converts an UpdatePolicy spec into its API representation
// (nil when the policy is not configured).
func updatePolicyToInfo(policy *kubeadpv1alpha1.UpdatePolicy) *types.UpdatePolicyInfo {
	if policy == nil {
		return nil
	}
	info := &types.UpdatePolicyInfo{}
	if policy.MaxWait != nil {
		info.MaxWait = policy.MaxWait.Duration.String()
	}
	return info
}

// countReferencingAgents counts agents referencing each template using a single
// list call per unique namespace (instead of one call per template).
func (h *AgentTemplateHandler) countReferencingAgents(ctx context.Context, k8sClient client.Client, templates []kubeadpv1alpha1.AgentTemplate) []int {
	counts := make([]int, len(templates))
	if len(templates) == 0 {
		return counts
	}

	// Collect unique namespaces from templates
	namespaces := make(map[string]bool)
	for _, tmpl := range templates {
		namespaces[tmpl.Namespace] = true
	}

	// Single agent list per namespace, build count map
	countMap := make(map[string]map[string]int) // namespace -> templateName -> count
	for ns := range namespaces {
		var agentList kubeadpv1alpha1.AgentList
		if err := k8sClient.List(ctx, &agentList, client.InNamespace(ns)); err != nil {
			continue
		}
		nsMap := make(map[string]int)
		for _, agent := range agentList.Items {
			if tmplName, ok := agent.Labels[controller.LabelAgentTemplate]; ok {
				nsMap[tmplName]++
			}
		}
		countMap[ns] = nsMap
	}

	// Map counts back to template order
	for i, tmpl := range templates {
		if nsMap, ok := countMap[tmpl.Namespace]; ok {
			counts[i] = nsMap[tmpl.Name]
		}
	}
	return counts
}
