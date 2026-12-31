// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"sort"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// Version is set at build time
var Version = "dev"

// InfoHandler handles info-related HTTP requests
type InfoHandler struct {
	defaultClient client.Client
	authMode      string
}

// NewInfoHandler creates a new InfoHandler
func NewInfoHandler(c client.Client, authMode string) *InfoHandler {
	return &InfoHandler{defaultClient: c, authMode: authMode}
}

// GetInfo returns server information
func (h *InfoHandler) GetInfo(w http.ResponseWriter, r *http.Request) {
	var user string
	if u := authmiddleware.GetUserInfo(r.Context()); u != nil {
		user = u.Username
	}
	writeJSON(w, http.StatusOK, types.ServerInfo{
		Version: Version,
		Auth: types.ServerAuthInfo{
			Mode: h.authMode,
			User: user,
		},
	})
}

// ListNamespaces returns the namespace names for the namespace picker. The route is authorized per
// capability (listing jobs); the names are listed with the server's own identity, because the callers
// of this API (RBAC example roles) are not granted access to core Namespaces.
func (h *InfoHandler) ListNamespaces(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var nsList corev1.NamespaceList
	if err := h.defaultClient.List(ctx, &nsList); err != nil {
		status := http.StatusInternalServerError
		if apierrors.IsForbidden(err) {
			status = http.StatusForbidden
		}
		writeError(w, status, "Failed to list namespaces", err.Error())
		return
	}

	namespaces := make([]string, 0, len(nsList.Items))
	for _, ns := range nsList.Items {
		namespaces = append(namespaces, ns.Name)
	}

	// Sort namespaces alphabetically
	sort.Strings(namespaces)

	writeJSON(w, http.StatusOK, types.NamespaceList{
		Namespaces: namespaces,
	})
}
