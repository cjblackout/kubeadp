// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// A2APoliciesHandler handles CRUD HTTP requests for A2APolicy resources.
type A2APoliciesHandler struct {
	defaultClient client.Client
	authEnabled   bool
}

// NewA2APoliciesHandler creates a new A2APoliciesHandler. Editing (create,
// update, delete) an A2APolicy requires a real authenticated user identity: the
// policies gate agent-to-agent access, so they can never be edited through an
// unauthenticated (auth disabled) server. Reads stay available.
func NewA2APoliciesHandler(c client.Client, authEnabled bool) *A2APoliciesHandler {
	return &A2APoliciesHandler{defaultClient: c, authEnabled: authEnabled}
}

func (h *A2APoliciesHandler) getClient(r *http.Request) client.Client {
	return clientFromContext(r.Context(), h.defaultClient)
}

// refuseEdit answers 403 with a clear message when the server runs without
// authentication, telling the caller why editing A2A policies is impossible.
func (h *A2APoliciesHandler) refuseEdit(w http.ResponseWriter) bool {
	if h.authEnabled {
		return false
	}
	http.Error(w, "Editing A2A policies is disabled: the server runs with authentication switched off", http.StatusForbidden)
	return true
}

// A2APolicyItem is the JSON representation of an A2APolicy resource.
type A2APolicyItem struct {
	Name               string                        `json:"name"`
	Namespace          string                        `json:"namespace"`
	Labels             map[string]string             `json:"labels,omitempty"`
	Spec               kubeadpv1alpha1.A2APolicySpec `json:"spec"`
	Ready              bool                          `json:"ready"`
	Generation         int64                         `json:"generation,omitempty"`
	ObservedGeneration int64                         `json:"observedGeneration,omitempty"`
	BundleRevision     int64                         `json:"bundleRevision,omitempty"`
	Error              string                        `json:"error,omitempty"`
	CreatedAt          string                        `json:"createdAt,omitempty"`
	// OwnerKind and OwnerName name the owning object of an operator-managed
	// policy (a Team, an AgentSession or a Job), from the owner references.
	OwnerKind string `json:"ownerKind,omitempty"`
	OwnerName string `json:"ownerName,omitempty"`
}

// A2APolicyListResponse is returned by List.
type A2APolicyListResponse struct {
	Items []A2APolicyItem `json:"items"`
	Total int             `json:"total"`
}

// A2APolicyCreateRequest is the body for Create.
type A2APolicyCreateRequest struct {
	Name   string                        `json:"name"`
	Labels map[string]string             `json:"labels,omitempty"`
	Spec   kubeadpv1alpha1.A2APolicySpec `json:"spec"`
}

// A2APolicyUpdateRequest is the body for Update.
type A2APolicyUpdateRequest struct {
	// Generation, when set, must match the resource's current generation; a
	// mismatch is refused with 409 so a concurrent edit is not overwritten.
	Generation int64                         `json:"generation,omitempty"`
	Labels     map[string]string             `json:"labels,omitempty"`
	Spec       kubeadpv1alpha1.A2APolicySpec `json:"spec"`
}

func toA2APolicyItem(p kubeadpv1alpha1.A2APolicy) A2APolicyItem {
	ready := false
	for _, cond := range p.Status.Conditions {
		if cond.Type == "Ready" {
			ready = cond.Status == metav1.ConditionTrue
			break
		}
	}
	var createdAt string
	if !p.CreationTimestamp.IsZero() {
		createdAt = p.CreationTimestamp.Time.UTC().Format(time.RFC3339)
	}
	return A2APolicyItem{
		Name:               p.Name,
		Namespace:          p.Namespace,
		Labels:             p.Labels,
		Spec:               p.Spec,
		Ready:              ready,
		Generation:         p.Generation,
		ObservedGeneration: p.Status.ObservedGeneration,
		BundleRevision:     p.Status.BundleRevision,
		Error:              p.Status.Error,
		CreatedAt:          createdAt,
		OwnerKind:          ownerKind(p),
		OwnerName:          ownerName(p),
	}
}

// ownerKind returns the kind of the first owner reference (the object the
// policy was created for), or the team label for team policies without an
// owner reference.
func ownerKind(p kubeadpv1alpha1.A2APolicy) string {
	for _, ref := range p.OwnerReferences {
		return ref.Kind
	}
	return ""
}

// ownerName returns the name of the first owner reference.
func ownerName(p kubeadpv1alpha1.A2APolicy) string {
	for _, ref := range p.OwnerReferences {
		return ref.Name
	}
	return ""
}

// List returns all A2APolicy resources in the namespace.
func (h *A2APoliciesHandler) List(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	k8sClient := h.getClient(r)

	var list kubeadpv1alpha1.A2APolicyList
	if err := k8sClient.List(r.Context(), &list, client.InNamespace(namespace)); err != nil {
		writeK8sError(w, "Failed to list A2APolicies", err)
		return
	}

	sort.Slice(list.Items, func(i, j int) bool {
		return list.Items[i].Name < list.Items[j].Name
	})

	items := make([]A2APolicyItem, 0, len(list.Items))
	for _, p := range list.Items {
		items = append(items, toA2APolicyItem(p))
	}

	writeJSON(w, http.StatusOK, A2APolicyListResponse{
		Items: items,
		Total: len(items),
	})
}

// Get returns a single A2APolicy by name.
func (h *A2APoliciesHandler) Get(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := h.getClient(r)

	var policy kubeadpv1alpha1.A2APolicy
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &policy); err != nil {
		writeK8sError(w, "Failed to get A2APolicy", err)
		return
	}

	writeJSON(w, http.StatusOK, toA2APolicyItem(policy))
}

// Create creates a new A2APolicy in the namespace.
func (h *A2APoliciesHandler) Create(w http.ResponseWriter, r *http.Request) {
	if h.refuseEdit(w) {
		return
	}
	namespace := chi.URLParam(r, "namespace")
	k8sClient := h.getClient(r)

	var req A2APolicyCreateRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "Invalid request", "name is required")
		return
	}

	policy := &kubeadpv1alpha1.A2APolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      req.Name,
			Namespace: namespace,
			Labels:    req.Labels,
		},
		Spec: req.Spec,
	}
	if err := k8sClient.Create(r.Context(), policy); err != nil {
		writeK8sError(w, "Failed to create A2APolicy", err)
		return
	}

	writeJSON(w, http.StatusCreated, toA2APolicyItem(*policy))
}

// Update updates an existing A2APolicy.
func (h *A2APoliciesHandler) Update(w http.ResponseWriter, r *http.Request) {
	if h.refuseEdit(w) {
		return
	}
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := h.getClient(r)

	var req A2APolicyUpdateRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	var policy kubeadpv1alpha1.A2APolicy
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &policy); err != nil {
		writeK8sError(w, "Failed to get A2APolicy", err)
		return
	}

	if req.Generation > 0 && req.Generation != policy.Generation {
		writeError(w, http.StatusConflict, "Conflict", "The A2APolicy was modified by another user. Reload the page and repeat the change.")
		return
	}

	if err := updateSpec(r.Context(), k8sClient, &policy, func() {
		if req.Labels != nil {
			policy.Labels = req.Labels
		}
		policy.Spec = req.Spec
	}); err != nil {
		writeK8sError(w, "Failed to update A2APolicy", err)
		return
	}

	writeJSON(w, http.StatusOK, toA2APolicyItem(policy))
}

// Delete deletes an A2APolicy by name.
func (h *A2APoliciesHandler) Delete(w http.ResponseWriter, r *http.Request) {
	if h.refuseEdit(w) {
		return
	}
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := h.getClient(r)

	var policy kubeadpv1alpha1.A2APolicy
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &policy); err != nil {
		writeK8sError(w, "Failed to get A2APolicy", err)
		return
	}

	if err := k8sClient.Delete(r.Context(), &policy); err != nil {
		writeK8sError(w, "Failed to delete A2APolicy", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
