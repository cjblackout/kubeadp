// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

type ConfigHandler struct {
	ObjectHandler[kubeadpv1alpha1.KubeadpConfig, *kubeadpv1alpha1.KubeadpConfig, *types.ConfigResponse]
}

type configKind struct{}

func (configKind) KindName() string        { return "Config" }
func (configKind) UseResourceOutput() bool { return true }
func (configKind) ErrorTexts() ErrorTexts {
	return ErrorTexts{
		Get:    "Failed to get the configuration",
		Update: "Failed to update the configuration",
	}
}

func (configKind) ObjectKey(_ *http.Request) (string, string, client.ObjectKey) {
	return "", "cluster", client.ObjectKey{Name: "cluster"}
}

func (configKind) WriteNotFound(w http.ResponseWriter, op, _ string, err error) bool {
	if op == "update" && apierrors.IsNotFound(err) {
		writeError(w, http.StatusNotFound, "Config not found", "Create a KubeadpConfig named 'cluster' first")
		return true
	}
	return false
}

func (configKind) ToResp(cfg *kubeadpv1alpha1.KubeadpConfig, _ bool) *types.ConfigResponse {
	resp := &types.ConfigResponse{
		Name:           cfg.Name,
		CreatedAt:      cfg.CreationTimestamp.Time,
		Labels:         cfg.Labels,
		WorkerDefaults: cfg.Spec.WorkerDefaults,
		JobDefaults:    cfg.Spec.JobDefaults,
		Generation:     cfg.Generation,
		RawSpec:        &cfg.Spec,
	}
	if si := cfg.Spec.SystemImage; si != nil {
		resp.SystemImage = &types.SystemImageConfig{
			Image:           si.Image,
			ImagePullPolicy: string(si.ImagePullPolicy),
		}
	}
	if cl := cfg.Spec.Cleanup; cl != nil {
		resp.Cleanup = &types.CleanupConfig{
			TTLSecondsAfterFinished: cl.TTLSecondsAfterFinished,
			MaxRetainedJobs:         cl.MaxRetainedJobs,
		}
	}
	if px := cfg.Spec.Proxy; px != nil {
		resp.Proxy = &types.ProxyConfigInfo{
			HttpProxy:  px.HttpProxy,
			HttpsProxy: px.HttpsProxy,
			NoProxy:    px.NoProxy,
		}
	}
	return resp
}

func (configKind) DecodeUpdate(w http.ResponseWriter, r *http.Request, existing *kubeadpv1alpha1.KubeadpConfig) (func(), bool) {
	var submitted kubeadpv1alpha1.KubeadpConfig
	if !decodeBody(w, r, &submitted, false) {
		return nil, false
	}
	return func() { existing.Spec = submitted.Spec }, true
}

func NewConfigHandler(c client.Client) *ConfigHandler {
	return &ConfigHandler{newObjectHandler(c, configKind{})}
}
