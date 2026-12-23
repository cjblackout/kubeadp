// Copyright Contributors to the kubeadp project

package handlers

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ReferencesHandler lists Kubernetes resource names used by dashboard pickers
// (Secrets, ConfigMaps, PersistentVolumeClaims, RuntimeClasses).
type ReferencesHandler struct {
	clientset kubernetes.Interface
}

// NewReferencesHandler creates a new ReferencesHandler.
func NewReferencesHandler(cs kubernetes.Interface) *ReferencesHandler {
	return &ReferencesHandler{clientset: cs}
}

func (h *ReferencesHandler) getClientset(r *http.Request) kubernetes.Interface {
	if cs, ok := r.Context().Value(ClientsetContextKey{}).(kubernetes.Interface); ok && cs != nil {
		return cs
	}
	return h.clientset
}

// List handles GET /api/v1/namespaces/{namespace}/references/{kind}.
// Supported kinds: secrets, configmaps, persistentvolumeclaims, runtimeclasses.
// Calls run with the caller's impersonated clientset when authentication is enabled.
func (h *ReferencesHandler) List(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	kind := strings.ToLower(strings.TrimSpace(chi.URLParam(r, "kind")))
	cs := h.getClientset(r)
	if cs == nil {
		writeError(w, http.StatusServiceUnavailable, "Kubernetes client unavailable", "clientset is not configured")
		return
	}

	ctx := r.Context()
	var names []string
	var err error

	switch kind {
	case "secrets":
		list, listErr := cs.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{})
		err = listErr
		if err == nil {
			names = make([]string, 0, len(list.Items))
			for _, item := range list.Items {
				names = append(names, item.Name)
			}
		}
	case "configmaps":
		list, listErr := cs.CoreV1().ConfigMaps(namespace).List(ctx, metav1.ListOptions{})
		err = listErr
		if err == nil {
			names = make([]string, 0, len(list.Items))
			for _, item := range list.Items {
				names = append(names, item.Name)
			}
		}
	case "persistentvolumeclaims", "pvcs":
		list, listErr := cs.CoreV1().PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{})
		err = listErr
		if err == nil {
			names = make([]string, 0, len(list.Items))
			for _, item := range list.Items {
				names = append(names, item.Name)
			}
		}
	case "runtimeclasses":
		list, listErr := cs.NodeV1().RuntimeClasses().List(ctx, metav1.ListOptions{})
		err = listErr
		if err == nil {
			names = make([]string, 0, len(list.Items))
			for _, item := range list.Items {
				names = append(names, item.Name)
			}
		}
	default:
		writeError(w, http.StatusBadRequest, "Unsupported reference kind", fmt.Sprintf("unknown kind %q; expected secrets, configmaps, persistentvolumeclaims, or runtimeclasses", kind))
		return
	}

	if err != nil {
		if apierrors.IsForbidden(err) {
			writeError(w, http.StatusForbidden, "Forbidden", err.Error())
			return
		}
		writeK8sError(w, "Failed to list references", err)
		return
	}

	sort.Strings(names)
	writeJSON(w, http.StatusOK, map[string]any{
		"kind":  kind,
		"items": names,
	})
}
