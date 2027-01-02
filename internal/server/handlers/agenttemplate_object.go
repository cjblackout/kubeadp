// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

type AgentTemplateHandler struct {
	ObjectHandler[kubeadpv1alpha1.AgentTemplate, *kubeadpv1alpha1.AgentTemplate, types.AgentTemplateResponse]
}

type agentTemplateKind struct{}

func (agentTemplateKind) KindName() string        { return "AgentTemplate" }
func (agentTemplateKind) PatchKind() string       { return "agent template" }
func (agentTemplateKind) FilterAndPaginate() bool { return true }
func (agentTemplateKind) UseResourceOutput() bool { return true }
func (agentTemplateKind) ErrorTexts() ErrorTexts {
	return ErrorTexts{
		List:        "Failed to list agent templates",
		Create:      "Failed to create agent template",
		Update:      "Failed to update agent template",
		Delete:      "Failed to delete agent template",
		ExistsTitle: "AgentTemplate already exists",
	}
}

func (agentTemplateKind) WriteNotFound(w http.ResponseWriter, op, _ string, err error) bool {
	if op != "get" && apierrors.IsNotFound(err) {
		writeError(w, http.StatusNotFound, "AgentTemplate not found", err.Error())
		return true
	}
	return false
}

func (agentTemplateKind) NewList() (client.ObjectList, func() []kubeadpv1alpha1.AgentTemplate) {
	l := &kubeadpv1alpha1.AgentTemplateList{}
	return l, func() []kubeadpv1alpha1.AgentTemplate { return l.Items }
}

func (agentTemplateKind) ToResp(t *kubeadpv1alpha1.AgentTemplate, withSpec bool) types.AgentTemplateResponse {
	r := types.AgentTemplateResponse{
		Name:             t.Name,
		Namespace:        t.Namespace,
		KubeadpImage:     t.Spec.KubeadpImage,
		WorkspaceDir:     t.Spec.WorkspaceDir,
		CredentialsCount: len(t.Spec.Credentials),
		PluginsCount:     len(t.Spec.Plugins),
		Plugins:          pluginsToInfo(t.Spec.Plugins),
		Config:           rawExtensionToMap(t.Spec.Config),
		CreatedAt:        t.CreationTimestamp.Time,
		Labels:           t.Labels,
		Conditions:       conditionsToResponse(t.Status.Conditions),
		Credentials:      credentialsToInfo(t.Spec.Credentials),
		Engine:           t.Spec.Engine,
		Hosts:            t.Spec.Hosts,
		Worker:           t.Spec.Worker,
		Generation:       t.Generation,
		TeamRef:          t.Spec.TeamRef,
		ProjectRef:       t.Spec.ProjectRef,
		PodSpec:          t.Spec.PodSpec,
		UpdatePolicy:     updatePolicyToInfo(t.Spec.UpdatePolicy),
	}
	if withSpec {
		r.Spec = &t.Spec
	}
	return r
}

func (agentTemplateKind) WrapList(items []types.AgentTemplateResponse, total int, p *types.Pagination) any {
	return types.AgentTemplateListResponse{Templates: items, Total: total, Pagination: p}
}

func (agentTemplateKind) EnrichList(ctx context.Context, k8s client.Client, _ string, tmpls []kubeadpv1alpha1.AgentTemplate, out []types.AgentTemplateResponse) {
	for i, n := range countReferencingAgents(ctx, k8s, tmpls) {
		out[i].AgentCount = n
	}
}

func (agentTemplateKind) EnrichGet(ctx context.Context, k8s client.Client, t *kubeadpv1alpha1.AgentTemplate, resp *types.AgentTemplateResponse) {
	resp.AgentCount = countReferencingAgents(ctx, k8s, []kubeadpv1alpha1.AgentTemplate{*t})[0]
}

func NewAgentTemplateHandler(c client.Client) *AgentTemplateHandler {
	return &AgentTemplateHandler{newObjectHandler(c, agentTemplateKind{})}
}

func countReferencingAgents(ctx context.Context, k8s client.Client, templates []kubeadpv1alpha1.AgentTemplate) []int {
	counts := make([]int, len(templates))
	byNS := map[string]map[string]int{}
	for _, t := range templates {
		if _, ok := byNS[t.Namespace]; ok {
			continue
		}
		m := map[string]int{}
		var list kubeadpv1alpha1.AgentList
		if k8s.List(ctx, &list, client.InNamespace(t.Namespace)) == nil {
			for _, ag := range list.Items {
				if n, ok := ag.Labels[controller.LabelAgentTemplate]; ok {
					m[n]++
				}
			}
		}
		byNS[t.Namespace] = m
	}
	for i, t := range templates {
		counts[i] = byNS[t.Namespace][t.Name]
	}
	return counts
}
