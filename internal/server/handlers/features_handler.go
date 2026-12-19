// Copyright Contributors to the kubeadp project

package handlers

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/features"
)

// FeaturesHandler handles feature-flag and CRD schema endpoints.
type FeaturesHandler struct {
	defaultClient client.Client
}

// NewFeaturesHandler creates a new FeaturesHandler.
func NewFeaturesHandler(c client.Client) *FeaturesHandler {
	return &FeaturesHandler{defaultClient: c}
}

// Get handles GET /api/v1/features?namespace=&kind=&name=.
func (h *FeaturesHandler) Get(w http.ResponseWriter, r *http.Request) {
	ns := r.URL.Query().Get("namespace")
	kind := r.URL.Query().Get("kind")
	name := r.URL.Query().Get("name")
	k8sClient := clientFromContext(r.Context(), h.defaultClient)
	ctx := r.Context()

	var input features.ScopeInput
	var cfg kubeadpv1alpha1.KubeadpConfig
	if err := k8sClient.Get(ctx, client.ObjectKey{Name: "cluster"}, &cfg); err == nil {
		input.Config = &cfg
	}

	if ns != "" && name != "" {
		switch kind {
		case "Team":
			var t kubeadpv1alpha1.Team
			if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &t); err == nil {
				input.Team = &t
			}
		case "Agent":
			var ag kubeadpv1alpha1.Agent
			if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &ag); err == nil {
				input.Agent = &ag
				if ag.Spec.TeamRef != nil && ag.Spec.TeamRef.Name != "" {
					var t kubeadpv1alpha1.Team
					if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: ag.Spec.TeamRef.Name}, &t); err == nil {
						input.Team = &t
					}
				}
			}
		case "Job":
			var j kubeadpv1alpha1.Job
			if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &j); err == nil {
				input.Job = &j
			}
		case "AgentSession":
			var s kubeadpv1alpha1.AgentSession
			if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &s); err == nil {
				input.Session = &s
			}
		case "Project":
			var p kubeadpv1alpha1.Project
			if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &p); err == nil {
				input.Project = &p
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"features": features.Compute(input),
	})
}

var knownSchemaKinds = map[string]string{
	"a2apolicy":     "A2APolicy",
	"agent":         "Agent",
	"agentsession":  "AgentSession",
	"agenttemplate": "AgentTemplate",
	"cronjob":       "CronJob",
	"job":           "Job",
	"kubeadpconfig": "KubeadpConfig",
	"project":       "Project",
	"registry":      "Registry",
	"team":          "Team",
}

// Schema handles GET /api/v1/schemas/{kind}.
func (h *FeaturesHandler) Schema(w http.ResponseWriter, r *http.Request) {
	rawKind := chi.URLParam(r, "kind")
	canonical, ok := knownSchemaKinds[strings.ToLower(strings.TrimSpace(rawKind))]
	if !ok {
		writeJSONError(w, http.StatusNotFound, fmt.Sprintf("unknown schema kind %q", rawKind))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"kind": canonical,
	})
}
