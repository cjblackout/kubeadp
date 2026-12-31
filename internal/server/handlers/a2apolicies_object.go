// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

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
	OwnerKind          string                        `json:"ownerKind,omitempty"`
	OwnerName          string                        `json:"ownerName,omitempty"`
}

type A2APolicyListResponse struct {
	Items []A2APolicyItem `json:"items"`
	Total int             `json:"total"`
}

type A2APolicyCreateRequest struct {
	Name   string                        `json:"name"`
	Labels map[string]string             `json:"labels,omitempty"`
	Spec   kubeadpv1alpha1.A2APolicySpec `json:"spec"`
}

type A2APolicyUpdateRequest struct {
	Generation int64                         `json:"generation,omitempty"`
	Labels     map[string]string             `json:"labels,omitempty"`
	Spec       kubeadpv1alpha1.A2APolicySpec `json:"spec"`
}

type A2APoliciesHandler struct {
	ObjectHandler[kubeadpv1alpha1.A2APolicy, *kubeadpv1alpha1.A2APolicy, A2APolicyItem]
}

type a2aPolicyKind struct {
	authEnabled bool
}

func (a2aPolicyKind) KindName() string { return "A2APolicy" }
func (a2aPolicyKind) SortByName() bool { return true }
func (a2aPolicyKind) ErrorTexts() ErrorTexts {
	return ErrorTexts{List: "Failed to list A2APolicies"}
}

func (k a2aPolicyKind) RefuseEdit(w http.ResponseWriter) bool {
	if !k.authEnabled {
		http.Error(w, "Editing A2A policies is disabled: the server runs with authentication switched off", http.StatusForbidden)
	}
	return !k.authEnabled
}

func (a2aPolicyKind) NewList() (client.ObjectList, func() []kubeadpv1alpha1.A2APolicy) {
	l := &kubeadpv1alpha1.A2APolicyList{}
	return l, func() []kubeadpv1alpha1.A2APolicy { return l.Items }
}

func (a2aPolicyKind) ToResp(p *kubeadpv1alpha1.A2APolicy, _ bool) A2APolicyItem {
	return toA2APolicyItem(*p)
}

func (a2aPolicyKind) WrapList(items []A2APolicyItem, total int, _ *types.Pagination) any {
	return A2APolicyListResponse{Items: items, Total: total}
}

func (a2aPolicyKind) DecodeCreate(w http.ResponseWriter, r *http.Request, ns string) (*kubeadpv1alpha1.A2APolicy, bool) {
	var req A2APolicyCreateRequest
	if !decodeJSON(w, r, &req, "Invalid request body") || !requireName(w, req.Name, "Invalid request") {
		return nil, false
	}
	return &kubeadpv1alpha1.A2APolicy{
		ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: ns, Labels: req.Labels},
		Spec:       req.Spec,
	}, true
}

func (a2aPolicyKind) DecodeUpdate(w http.ResponseWriter, r *http.Request, p *kubeadpv1alpha1.A2APolicy) (func(), bool) {
	var req A2APolicyUpdateRequest
	if !decodeJSON(w, r, &req, "Invalid request body") || checkConflict(w, req.Generation, p.Generation, "A2APolicy") {
		return nil, false
	}
	return func() {
		if req.Labels != nil {
			p.Labels = req.Labels
		}
		p.Spec = req.Spec
	}, true
}

// NewA2APoliciesHandler refuses edits when authentication is switched off.
func NewA2APoliciesHandler(c client.Client, authEnabled bool) *A2APoliciesHandler {
	return &A2APoliciesHandler{newObjectHandler(c, a2aPolicyKind{authEnabled: authEnabled})}
}

func toA2APolicyItem(p kubeadpv1alpha1.A2APolicy) A2APolicyItem {
	var createdAt, ownerKind, ownerName string
	if !p.CreationTimestamp.IsZero() {
		createdAt = p.CreationTimestamp.Time.UTC().Format(time.RFC3339)
	}
	if len(p.OwnerReferences) > 0 {
		ownerKind = p.OwnerReferences[0].Kind
		ownerName = p.OwnerReferences[0].Name
	}
	return A2APolicyItem{
		Name:               p.Name,
		Namespace:          p.Namespace,
		Labels:             p.Labels,
		Spec:               p.Spec,
		Ready:              meta.IsStatusConditionTrue(p.Status.Conditions, "Ready"),
		Generation:         p.Generation,
		ObservedGeneration: p.Status.ObservedGeneration,
		BundleRevision:     p.Status.BundleRevision,
		Error:              p.Status.Error,
		CreatedAt:          createdAt,
		OwnerKind:          ownerKind,
		OwnerName:          ownerName,
	}
}
