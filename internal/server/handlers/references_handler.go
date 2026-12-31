// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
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
	"csidrivers":             {list: schema.GroupVersionKind{Group: "storage.k8s.io", Version: "v1", Kind: "CSIDriverList"}, clusterScoped: true},
	"secretstores":           {list: schema.GroupVersionKind{Group: "external-secrets.io", Version: "v1", Kind: "SecretStoreList"}},
	"clustersecretstores":    {list: schema.GroupVersionKind{Group: "external-secrets.io", Version: "v1", Kind: "ClusterSecretStoreList"}, clusterScoped: true},
}

// ReferencesHandler lists the names of the resources that forms offer as choices.
type ReferencesHandler struct {
	defaultClient client.Client
}

// NewReferencesHandler creates a new ReferencesHandler.
func NewReferencesHandler(c client.Client) *ReferencesHandler {
	return &ReferencesHandler{defaultClient: c}
}

// isInternalObject reports whether a Secret or ConfigMap belongs to the
// operator, to Helm or to Kubernetes itself. Forms do not offer these, for
// example the API token of another agent. A Secret that a project gets from an
// external store belongs to its ExternalSecret and is offered.
func isInternalObject(obj *metav1.PartialObjectMetadata) bool {
	for _, owner := range obj.OwnerReferences {
		if strings.HasPrefix(owner.APIVersion, kubeadpv1alpha1.GroupVersion.Group+"/") {
			return true
		}
		if owner.Kind == "ExternalSecret" {
			return false
		}
	}
	return strings.HasPrefix(obj.Labels["app.kubernetes.io/managed-by"], "kubeadp") ||
		obj.Labels["owner"] == "helm" ||
		obj.Name == "kube-root-ca.crt"
}

// List handles GET /api/v1/namespaces/{namespace}/references/{kind}. It asks for
// metadata only, so the content of a Secret never reaches the server. Namespaced objects are
// listed as the caller. The names of cluster-scoped objects, which a user of one
// namespace cannot list, are read by the server. A kind that the cluster does
// not have, such as a store of the External Secrets Operator, has no names.
func (h *ReferencesHandler) List(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	ref, ok := referenceKinds[kind]
	if !ok {
		writeError(w, http.StatusBadRequest, "Unsupported reference kind", kind)
		return
	}

	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(ref.list)
	c := h.defaultClient
	var opts []client.ListOption
	if !ref.clusterScoped {
		c = clientFromContext(r.Context(), h.defaultClient)
		opts = append(opts, client.InNamespace(chi.URLParam(r, "namespace")))
	}
	if err := c.List(r.Context(), list, opts...); err != nil && !meta.IsNoMatchError(err) {
		writeK8sError(w, "Failed to list references", err)
		return
	}

	names := make([]string, 0, len(list.Items))
	for i := range list.Items {
		if (kind == "secrets" || kind == "configmaps") && isInternalObject(&list.Items[i]) {
			continue
		}
		names = append(names, list.Items[i].Name)
	}
	sort.Strings(names)
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind, "items": names})
}

// Keys handles GET /api/v1/namespaces/{namespace}/references/{kind}/{name}/keys.
// The object is read as the caller and only the names of its keys are returned.
func (h *ReferencesHandler) Keys(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kind")
	c := clientFromContext(r.Context(), h.defaultClient)
	at := client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}

	keys := []string{}
	var err error
	switch kind {
	case "secrets":
		var secret corev1.Secret
		err = c.Get(r.Context(), at, &secret)
		for key := range secret.Data {
			keys = append(keys, key)
		}
	case "configmaps":
		var configMap corev1.ConfigMap
		err = c.Get(r.Context(), at, &configMap)
		for key := range configMap.Data {
			keys = append(keys, key)
		}
		for key := range configMap.BinaryData {
			keys = append(keys, key)
		}
	default:
		writeError(w, http.StatusBadRequest, "Unsupported reference kind", kind)
		return
	}
	if err != nil {
		writeK8sError(w, "Failed to read the keys", err)
		return
	}
	sort.Strings(keys)
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind, "name": at.Name, "items": keys})
}
