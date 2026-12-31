// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"

	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// ConfigHandler handles config-related HTTP requests
type ConfigHandler struct {
	defaultClient client.Client
}

// NewConfigHandler creates a new ConfigHandler
func NewConfigHandler(c client.Client) *ConfigHandler {
	return &ConfigHandler{defaultClient: c}
}

func (h *ConfigHandler) getClient(ctx context.Context) client.Client {
	return clientFromContext(ctx, h.defaultClient)
}

// Get returns the KubeadpConfig singleton
func (h *ConfigHandler) Get(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var config kubeadpv1alpha1.KubeadpConfig
	if err := k8sClient.Get(ctx, client.ObjectKey{Name: "cluster"}, &config); err != nil {
		writeK8sError(w, "Failed to get the configuration", err)
		return
	}

	resp := configToResponse(&config)
	writeResourceOutput(w, r, http.StatusOK, &config, resp)
}

// Update replaces the KubeadpConfig spec from a YAML body.
func (h *ConfigHandler) Update(w http.ResponseWriter, r *http.Request) {
	var submitted, existing kubeadpv1alpha1.KubeadpConfig
	updateManifestObject(w, r, h.defaultClient, "Config", "the configuration", client.ObjectKey{Name: "cluster"},
		"Create a KubeadpConfig named 'cluster' first", &submitted, &existing,
		func() { existing.Spec = submitted.Spec },
		func() any { return configToResponse(&existing) },
	)
}

// Patch changes the fields of the KubeadpConfig spec that the request names.
func (h *ConfigHandler) Patch(w http.ResponseWriter, r *http.Request) {
	key := client.ObjectKey{Name: "cluster"}
	config, ok := applySpecPatch[kubeadpv1alpha1.KubeadpConfig](w, r, h.getClient(r.Context()), "Config", key, nil)
	if !ok {
		return
	}
	writeResourceOutput(w, r, http.StatusOK, config, configToResponse(config))
}

func configToResponse(config *kubeadpv1alpha1.KubeadpConfig) *types.ConfigResponse {
	resp := &types.ConfigResponse{
		Name:      config.Name,
		CreatedAt: config.CreationTimestamp.Time,
		Labels:    config.Labels,
	}

	if config.Spec.SystemImage != nil {
		resp.SystemImage = &types.SystemImageConfig{
			Image:           config.Spec.SystemImage.Image,
			ImagePullPolicy: string(config.Spec.SystemImage.ImagePullPolicy),
		}
	}

	resp.Cleanup = config.Spec.Cleanup
	resp.Proxy = config.Spec.Proxy
	resp.WorkerDefaults = config.Spec.WorkerDefaults
	resp.JobDefaults = config.Spec.JobDefaults
	resp.Generation = config.Generation
	resp.RawSpec = &config.Spec

	return resp
}
