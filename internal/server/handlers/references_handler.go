// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"sort"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// referenceKinds are the resources a form can refer to by name.
var referenceKinds = map[string]struct {
	list          schema.GroupVersionKind
	clusterScoped bool
}{
	"secrets":                {list: schema.GroupVersionKind{Version: "v1", Kind: "SecretList"}},
	"configmaps":             {list: schema.GroupVersionKind{Version: "v1", Kind: "ConfigMapList"}},
	"persistentvolumeclaims": {list: schema.GroupVersionKind{Version: "v1", Kind: "PersistentVolumeClaimList"}},
	"runtimeclasses":         {list: schema.GroupVersionKind{Group: "node.k8s.io", Version: "v1", Kind: "RuntimeClassList"}, clusterScoped: true},
}

// ReferencesHandler lists the names of the resources that forms offer as choices.
type ReferencesHandler struct {
	defaultClient client.Client
}

// NewReferencesHandler creates a new ReferencesHandler.
func NewReferencesHandler(c client.Client) *ReferencesHandler {
	return &ReferencesHandler{defaultClient: c}
}

// List handles GET /api/v1/namespaces/{namespace}/references/{kind}. It asks for
// metadata only, so the content of a Secret never reaches the server.
func (h *ReferencesHandler) List(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	ref, ok := referenceKinds[kind]
	if !ok {
		writeError(w, http.StatusBadRequest, "Unsupported reference kind", kind)
		return
	}

	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(ref.list)
	var opts []client.ListOption
	if !ref.clusterScoped {
		opts = append(opts, client.InNamespace(chi.URLParam(r, "namespace")))
	}
	if err := clientFromContext(r.Context(), h.defaultClient).List(r.Context(), list, opts...); err != nil {
		writeK8sError(w, "Failed to list references", err)
		return
	}

	names := make([]string, 0, len(list.Items))
	for i := range list.Items {
		names = append(names, list.Items[i].Name)
	}
	sort.Strings(names)
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind, "items": names})
}
