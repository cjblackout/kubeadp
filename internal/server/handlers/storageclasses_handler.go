// Copyright Contributors to the kubeadp project

package handlers

import (
	"fmt"
	"net/http"
	"sort"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

const (
	defaultStorageClassAnnotation     = "storageclass.kubernetes.io/is-default-class"
	betaDefaultStorageClassAnnotation = "storageclass.beta.kubernetes.io/is-default-class"
)

// StorageClassInfo describes a cluster StorageClass offered in Storage forms.
type StorageClassInfo struct {
	Name        string `json:"name"`
	Provisioner string `json:"provisioner"`
	Default     bool   `json:"default"`
}

// StorageClassesHandler lists cluster StorageClasses using the server's own
// client after verifying that the caller may create or update agents in the
// requested namespace.
type StorageClassesHandler struct {
	clientset kubernetes.Interface
}

// NewStorageClassesHandler creates a new StorageClassesHandler.
func NewStorageClassesHandler(clientset kubernetes.Interface) *StorageClassesHandler {
	return &StorageClassesHandler{clientset: clientset}
}

// List handles GET /api/v1/namespaces/{namespace}/storageclasses.
func (h *StorageClassesHandler) List(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	allowed, err := h.canManageAgents(r, ns)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Authorization check failed", err.Error())
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "Forbidden",
			fmt.Sprintf("missing permission create or update on agents (kubeadp.io) in namespace %s", ns))
		return
	}

	scList, err := h.clientset.StorageV1().StorageClasses().List(r.Context(), metav1.ListOptions{})
	if err != nil {
		writeK8sError(w, "Failed to list storage classes", err)
		return
	}

	items := make([]StorageClassInfo, 0, len(scList.Items))
	for i := range scList.Items {
		sc := &scList.Items[i]
		isDefault := sc.Annotations[defaultStorageClassAnnotation] == "true" ||
			sc.Annotations[betaDefaultStorageClassAnnotation] == "true"
		items = append(items, StorageClassInfo{
			Name:        sc.Name,
			Provisioner: sc.Provisioner,
			Default:     isDefault,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Name < items[j].Name
	})
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *StorageClassesHandler) canManageAgents(r *http.Request, namespace string) (bool, error) {
	userInfo := authmiddleware.GetUserInfo(r.Context())
	if userInfo == nil {
		// Auth disabled or anonymous caller allowed.
		return true, nil
	}
	for _, verb := range []string{"create", "update"} {
		sar := &authzv1.SubjectAccessReview{
			Spec: authzv1.SubjectAccessReviewSpec{
				User:   userInfo.Username,
				UID:    userInfo.UID,
				Groups: userInfo.Groups,
				ResourceAttributes: &authzv1.ResourceAttributes{
					Namespace: namespace,
					Verb:      verb,
					Group:     "kubeadp.io",
					Resource:  "agents",
				},
			},
		}
		res, err := h.clientset.AuthorizationV1().SubjectAccessReviews().Create(r.Context(), sar, metav1.CreateOptions{})
		if err != nil {
			return false, err
		}
		if res.Status.Allowed {
			return true, nil
		}
	}
	return false, nil
}
