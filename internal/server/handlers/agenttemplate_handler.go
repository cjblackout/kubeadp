// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
	h.listTemplates(w, r, "")
}

// List returns all agent templates in a namespace with filtering and pagination
func (h *AgentTemplateHandler) List(w http.ResponseWriter, r *http.Request) {
	h.listTemplates(w, r, chi.URLParam(r, "namespace"))
}

func (h *AgentTemplateHandler) listTemplates(w http.ResponseWriter, r *http.Request, namespace string) {
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	filterOpts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}

	var tmplList kubeadpv1alpha1.AgentTemplateList
	if err := k8sClient.List(ctx, &tmplList, BuildListOptions(namespace, filterOpts)...); err != nil {
		writeK8sError(w, "Failed to list agent templates", err)
		return
	}

	page := filterSortPaginate(tmplList.Items, filterOpts, func(t *kubeadpv1alpha1.AgentTemplate) (string, metav1.Time) {
		return t.Name, t.CreationTimestamp
	}, nil)

	agentCounts := h.countReferencingAgents(ctx, k8sClient, page.Items)
	response := types.AgentTemplateListResponse{
		Templates:  make([]types.AgentTemplateResponse, 0, len(page.Items)),
		Total:      page.Total,
		Pagination: page.Pagination,
	}
	for i, tmpl := range page.Items {
		resp := templateToResponse(&tmpl)
		resp.AgentCount = agentCounts[i]
		response.Templates = append(response.Templates, resp)
	}
	writeJSON(w, http.StatusOK, response)
}

// Get returns a specific agent template with referencing agents
func (h *AgentTemplateHandler) Get(w http.ResponseWriter, r *http.Request) {
	var tmpl kubeadpv1alpha1.AgentTemplate
	getK8sObject(w, r, h.defaultClient, "AgentTemplate", &tmpl, func(ctx context.Context, k8s client.Client) any {
		resp := templateToResponse(&tmpl)
		resp.Spec = &tmpl.Spec
		var agentList kubeadpv1alpha1.AgentList
		if err := k8s.List(ctx, &agentList,
			client.InNamespace(tmpl.Namespace),
			client.MatchingLabels{controller.LabelAgentTemplate: tmpl.Name},
		); err == nil {
			resp.AgentCount = len(agentList.Items)
		}
		return resp
	})
}

// Create creates a new agent template
func (h *AgentTemplateHandler) Create(w http.ResponseWriter, r *http.Request) {
	tmpl := &kubeadpv1alpha1.AgentTemplate{}
	createManifestObject(w, r, h.defaultClient, "AgentTemplate", "agent template", tmpl, func() any {
		return templateToResponse(tmpl)
	})
}

// Delete deletes an agent template
func (h *AgentTemplateHandler) Delete(w http.ResponseWriter, r *http.Request) {
	var tmpl kubeadpv1alpha1.AgentTemplate
	deleteK8sObject(w, r, h.defaultClient, "agent template", &tmpl, nil)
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
	var submitted, existing kubeadpv1alpha1.AgentTemplate
	key := client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}
	updateManifestObject(w, r, h.defaultClient, "AgentTemplate", "agent template", key, "", &submitted, &existing,
		func() { existing.Spec = submitted.Spec },
		func() any { return templateToResponse(&existing) },
	)
}

// templateToResponse converts an AgentTemplate CRD to an API response
func templateToResponse(tmpl *kubeadpv1alpha1.AgentTemplate) types.AgentTemplateResponse {
	return types.AgentTemplateResponse{
		Name:             tmpl.Name,
		Namespace:        tmpl.Namespace,
		KubeadpImage:     tmpl.Spec.KubeadpImage,
		WorkspaceDir:     tmpl.Spec.WorkspaceDir,
		CredentialsCount: len(tmpl.Spec.Credentials),
		PluginsCount:     len(tmpl.Spec.Plugins),
		Plugins:          pluginsToInfo(tmpl.Spec.Plugins),
		Config:           rawExtensionToMap(tmpl.Spec.Config),
		CreatedAt:        tmpl.CreationTimestamp.Time,
		Labels:           tmpl.Labels,
		Conditions:       conditionsToResponse(tmpl.Status.Conditions),
		Credentials:      credentialsToInfo(tmpl.Spec.Credentials),
		Engine:           tmpl.Spec.Engine,
		Hosts:            tmpl.Spec.Hosts,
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
