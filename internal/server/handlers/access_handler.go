// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// accessRoleEntry is one grantable role reported to the caller.
type accessRoleEntry struct {
	Kind      string              `json:"kind"`
	Name      string              `json:"name"`
	Namespace string              `json:"namespace,omitempty"`
	Rules     []rbacv1.PolicyRule `json:"rules,omitempty"`
}

// AccessHandler lists the roles the caller may grant to a run.
type AccessHandler struct {
	k8sClient  client.Client
	clientset  kubernetes.Interface
	grantAny   bool
	grantRoles []string
}

// NewAccessHandler creates an AccessHandler with the operator's grant policy.
func NewAccessHandler(k8sClient client.Client, clientset kubernetes.Interface, grantAny bool, grantRoles []string) *AccessHandler {
	return &AccessHandler{k8sClient: k8sClient, clientset: clientset, grantAny: grantAny, grantRoles: grantRoles}
}

// GetRoles handles GET /api/v1/namespaces/{namespace}/access/roles. It returns
// the roles the operator may grant and the caller may bind, together with their
// rules so that a console can show what each allows.
func (h *AccessHandler) GetRoles(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")

	var entries []accessRoleEntry

	var roleList rbacv1.RoleList
	if err := h.k8sClient.List(r.Context(), &roleList, client.InNamespace(namespace)); err != nil {
		http.Error(w, "failed to list roles: "+err.Error(), http.StatusInternalServerError)
		return
	}
	for i := range roleList.Items {
		role := &roleList.Items[i]
		if !h.operatorMayGrant("Role", namespace, role.Name) {
			continue
		}
		if ok := h.callerMayBind(r, "roles", namespace, role.Name); !ok {
			continue
		}
		entries = append(entries, accessRoleEntry{
			Kind:      "Role",
			Name:      role.Name,
			Namespace: namespace,
			Rules:     role.Rules,
		})
	}

	var crList rbacv1.ClusterRoleList
	if err := h.k8sClient.List(r.Context(), &crList); err != nil {
		http.Error(w, "failed to list cluster roles: "+err.Error(), http.StatusInternalServerError)
		return
	}
	for i := range crList.Items {
		cr := &crList.Items[i]
		if !h.operatorMayGrant("ClusterRole", "", cr.Name) {
			continue
		}
		// A ClusterRole can be granted cluster-wide. Require the caller to be
		// able to bind it there.
		if ok := h.callerMayBind(r, "clusterroles", "", cr.Name); !ok {
			continue
		}
		entries = append(entries, accessRoleEntry{
			Kind:  "ClusterRole",
			Name:  cr.Name,
			Rules: cr.Rules,
		})
	}

	writeJSON(w, http.StatusOK, types.AccessRolesResponse{Roles: toPublic(entries)})
}

// operatorMayGrant reports whether the operator may bind the given role given
// the configured grant policy: plain names match ClusterRoles only, and
// "namespace/name" entries match Roles in that namespace only.
func (h *AccessHandler) operatorMayGrant(kind, namespace, name string) bool {
	if h.grantAny {
		return true
	}
	for _, r := range h.grantRoles {
		if kind == "ClusterRole" {
			if !strings.Contains(r, "/") && r == name {
				return true
			}
		} else if kind == "Role" {
			if namespace != "" && r == namespace+"/"+name {
				return true
			}
		}
	}
	return false
}

// callerMayBind reports whether the current caller may bind the named role
// (kind resource: roles or clusterroles) in the given namespace (empty means
// cluster-wide), via a SubjectAccessReview on the bind verb with the exact
// resource name.
func (h *AccessHandler) callerMayBind(r *http.Request, resource, namespace, name string) bool {
	userInfo := authmiddleware.GetUserInfo(r.Context())
	if userInfo == nil {
		// Auth disabled: nothing to check against.
		return true
	}
	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			UID:    userInfo.UID,
			Groups: userInfo.Groups,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace: namespace,
				Verb:      "bind",
				Group:     rbacv1.GroupName,
				Resource:  resource,
				Name:      name,
			},
		},
	}
	resp, err := h.clientset.AuthorizationV1().SubjectAccessReviews().Create(r.Context(), sar, metav1.CreateOptions{})
	if err != nil {
		return false
	}
	return resp.Status.Allowed
}

func toPublic(entries []accessRoleEntry) []types.AccessRole {
	out := make([]types.AccessRole, 0, len(entries))
	for _, e := range entries {
		out = append(out, types.AccessRole{
			Kind:      e.Kind,
			Name:      e.Name,
			Namespace: e.Namespace,
			Rules:     e.Rules,
		})
	}
	return out
}
