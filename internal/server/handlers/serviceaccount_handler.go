// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// ServiceAccountHandler handles ServiceAccount REST endpoints.
type ServiceAccountHandler struct {
	defaultClient client.Client
}

// NewServiceAccountHandler creates a new ServiceAccountHandler.
func NewServiceAccountHandler(c client.Client) *ServiceAccountHandler {
	return &ServiceAccountHandler{defaultClient: c}
}

func (h *ServiceAccountHandler) collectReferences(ctx context.Context, k8sClient client.Client, ns string) (map[string][]string, map[string][]string, error) {
	agentRefs := make(map[string][]string)
	tmplRefs := make(map[string][]string)

	var agents kubeadpv1alpha1.AgentList
	if err := k8sClient.List(ctx, &agents, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	for i := range agents.Items {
		sa := agents.Items[i].Spec.ServiceAccountName
		if sa != "" {
			agentRefs[sa] = append(agentRefs[sa], agents.Items[i].Name)
		}
	}

	var templates kubeadpv1alpha1.AgentTemplateList
	if err := k8sClient.List(ctx, &templates, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	for i := range templates.Items {
		sa := templates.Items[i].Spec.ServiceAccountName
		if sa != "" {
			tmplRefs[sa] = append(tmplRefs[sa], templates.Items[i].Name)
		}
	}

	return agentRefs, tmplRefs, nil
}

func serviceAccountToResponse(sa *corev1.ServiceAccount, agents, templates []string) types.ServiceAccountResponse {
	if agents == nil {
		agents = []string{}
	}
	if templates == nil {
		templates = []string{}
	}
	return types.ServiceAccountResponse{
		Name:                  sa.Name,
		CreationTimestamp:     sa.CreationTimestamp.Time,
		Labels:                sa.Labels,
		ImagePullSecretsCount: len(sa.ImagePullSecrets),
		Agents:                agents,
		AgentTemplates:        templates,
	}
}

// List handles GET /api/v1/namespaces/{namespace}/serviceaccounts.
func (h *ServiceAccountHandler) List(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := clientFromContext(ctx, h.defaultClient)

	var saList corev1.ServiceAccountList
	if err := k8sClient.List(ctx, &saList, client.InNamespace(ns)); err != nil {
		writeK8sError(w, "Failed to list service accounts", err)
		return
	}

	agentRefs, tmplRefs, err := h.collectReferences(ctx, k8sClient, ns)
	if err != nil {
		writeK8sError(w, "Failed to list referencing agents or templates", err)
		return
	}

	items := make([]types.ServiceAccountResponse, 0, len(saList.Items))
	for i := range saList.Items {
		sa := &saList.Items[i]
		items = append(items, serviceAccountToResponse(sa, agentRefs[sa.Name], tmplRefs[sa.Name]))
	}

	writeJSON(w, http.StatusOK, types.ServiceAccountListResponse{ServiceAccounts: items})
}

// Create handles POST /api/v1/namespaces/{namespace}/serviceaccounts.
func (h *ServiceAccountHandler) Create(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := clientFromContext(ctx, h.defaultClient)

	var req types.CreateServiceAccountRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	if errs := validation.IsDNS1123Label(req.Name); len(errs) > 0 {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("Invalid service account name %q: %s", req.Name, strings.Join(errs, "; ")), "")
		return
	}

	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      req.Name,
			Namespace: ns,
			Labels:    req.Labels,
		},
	}

	if err := k8sClient.Create(ctx, sa); err != nil {
		if apierrors.IsAlreadyExists(err) {
			writeError(w, http.StatusConflict, "ServiceAccount already exists", err.Error())
			return
		}
		writeK8sError(w, "Failed to create service account", err)
		return
	}

	writeJSON(w, http.StatusCreated, serviceAccountToResponse(sa, nil, nil))
}

// Get handles GET /api/v1/namespaces/{namespace}/serviceaccounts/{name}.
func (h *ServiceAccountHandler) Get(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := clientFromContext(ctx, h.defaultClient)

	var sa corev1.ServiceAccount
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &sa); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "ServiceAccount not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get service account", err)
		return
	}

	agentRefs, tmplRefs, err := h.collectReferences(ctx, k8sClient, ns)
	if err != nil {
		writeK8sError(w, "Failed to list referencing agents or templates", err)
		return
	}

	writeJSON(w, http.StatusOK, serviceAccountToResponse(&sa, agentRefs[name], tmplRefs[name]))
}

// Delete handles DELETE /api/v1/namespaces/{namespace}/serviceaccounts/{name}.
func (h *ServiceAccountHandler) Delete(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := clientFromContext(ctx, h.defaultClient)

	var sa corev1.ServiceAccount
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &sa); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "ServiceAccount not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to get service account", err)
		return
	}

	agentRefs, tmplRefs, err := h.collectReferences(ctx, k8sClient, ns)
	if err != nil {
		writeK8sError(w, "Failed to check service account references", err)
		return
	}

	if len(agentRefs[name]) > 0 || len(tmplRefs[name]) > 0 {
		writeError(
			w,
			http.StatusConflict,
			"ServiceAccount is in use",
			fmt.Sprintf("ServiceAccount %q is still referenced by agents %v and templates %v", name, agentRefs[name], tmplRefs[name]),
		)
		return
	}

	if err := k8sClient.Delete(ctx, &sa); err != nil {
		writeK8sError(w, "Failed to delete service account", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
