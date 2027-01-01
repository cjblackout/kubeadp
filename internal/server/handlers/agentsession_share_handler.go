// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// GetShare returns the share token and configuration for an AgentSession.
// GET /namespaces/{namespace}/agentsessions/{name}/share
func (h *AgentSessionHandler) GetShare(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &session); err != nil {
		writeK8sError(w, "Failed to get AgentSession", err)
		return
	}

	resp := types.ShareTokenResponse{
		Enabled:  session.Spec.Share != nil && session.Spec.Share.Enabled,
		ReadOnly: session.Spec.Share.IsReadOnly(),
	}

	if session.Spec.Share != nil {
		resp.AllowedIPs = session.Spec.Share.AllowedIPs
		if session.Spec.Share.ExpiresAt != nil {
			t := session.Spec.Share.ExpiresAt.Time
			resp.ExpiresAt = &t
		}
	}

	if resp.Enabled && session.Status.Share != nil {
		resp.Active = session.Status.Share.Active
	}

	if session.Status.Share != nil && session.Status.Share.SecretName != "" {
		var secret corev1.Secret
		if err := h.defaultClient.Get(ctx, client.ObjectKey{
			Namespace: namespace,
			Name:      session.Status.Share.SecretName,
		}, &secret); err == nil {
			if token, ok := secret.Data[controller.ShareTokenKey]; ok {
				resp.Token = string(token)
				resp.Path = fmt.Sprintf("/s/%s", string(token))
			}
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// UpdateShare enables or updates the share configuration for an AgentSession.
// POST /namespaces/{namespace}/agentsessions/{name}/share
func (h *AgentSessionHandler) UpdateShare(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	// Authorized via agentsessions/share subresource by authzMiddleware.
	k8sClient := h.defaultClient

	var req types.UpdateShareRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &session); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "AgentSession not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get AgentSession", err)
		return
	}

	for _, entry := range req.AllowedIPs {
		if _, _, err := net.ParseCIDR(entry); err != nil && net.ParseIP(entry) == nil {
			writeError(w, http.StatusBadRequest, "Invalid allowedIPs entry", fmt.Sprintf("%q is not a valid IP address or CIDR", entry))
			return
		}
	}

	readOnly := true
	if req.ReadOnly != nil {
		readOnly = *req.ReadOnly
	}
	shareConfig := &kubeadpv1alpha1.ShareConfig{
		Enabled:    req.Enabled,
		AllowedIPs: req.AllowedIPs,
		ReadOnly:   &readOnly,
	}

	// Without allowedIPs an enabled link keeps its list, so that another change
	// does not open it to every address; an empty list removes it.
	if req.AllowedIPs == nil && session.Spec.Share != nil && session.Spec.Share.Enabled {
		shareConfig.AllowedIPs = session.Spec.Share.AllowedIPs
	}

	// Without expiresIn an enabled link keeps its expiry, so that changing
	// another setting does not move it; "0" removes the expiry.
	switch req.ExpiresIn {
	case "":
		if session.Spec.Share != nil && session.Spec.Share.Enabled {
			shareConfig.ExpiresAt = session.Spec.Share.ExpiresAt
		}
	case "0":
	default:
		d, err := time.ParseDuration(req.ExpiresIn)
		if err != nil || d <= 0 {
			writeError(w, http.StatusBadRequest, "Invalid expiresIn format", "expected a positive Go duration (e.g. 1h, 24h), or 0 for no expiry")
			return
		}
		expiresAt := metav1.NewTime(time.Now().Add(d))
		shareConfig.ExpiresAt = &expiresAt
	}

	if err := updateField(ctx, k8sClient, &session, func() { session.Spec.Share = shareConfig }); err != nil {
		writeK8sError(w, "Failed to update AgentSession share config", err)
		return
	}

	writeJSON(w, http.StatusOK, h.toResponse(&session))
}

// DeleteShare disables the share link for an AgentSession.
// DELETE /namespaces/{namespace}/agentsessions/{name}/share
func (h *AgentSessionHandler) DeleteShare(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	// Authorized via agentsessions/share subresource by authzMiddleware.
	k8sClient := h.defaultClient

	var session kubeadpv1alpha1.AgentSession
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &session); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "AgentSession not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get AgentSession", err)
		return
	}

	if err := updateField(ctx, k8sClient, &session, func() { session.Spec.Share = nil }); err != nil {
		writeK8sError(w, "Failed to disable share", err)
		return
	}

	writeJSON(w, http.StatusOK, h.toResponse(&session))
}
