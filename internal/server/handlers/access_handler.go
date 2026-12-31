// Copyright Contributors to the kubeadp project

package handlers

import (
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

var (
	errGenerationConflict = errors.New("generation conflict")
	errJobFinished        = errors.New("job is finished")
)

// normalizeAccessSpec collapses an empty AccessSpec to nil so clearing all
// entries removes spec.access from the Kubernetes object.
func normalizeAccessSpec(spec *kubeadpv1alpha1.AccessSpec) *kubeadpv1alpha1.AccessSpec {
	if spec == nil || (!spec.HasRoles() && !spec.HasRules()) {
		return nil
	}
	return spec
}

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
	if err := h.k8sClient.List(r.Context(), &roleList, client.InNamespace(namespace), client.MatchingLabels{RoleLabelKey: RoleLabelValue}); err != nil {
		writeK8sError(w, "Failed to list roles", err)
		return
	}
	for i := range roleList.Items {
		role := &roleList.Items[i]
		if !hasRoleLabel(role) {
			continue
		}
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
	if err := h.k8sClient.List(r.Context(), &crList, client.MatchingLabels{RoleLabelKey: RoleLabelValue}); err != nil {
		writeK8sError(w, "Failed to list cluster roles", err)
		return
	}
	for i := range crList.Items {
		cr := &crList.Items[i]
		if !hasRoleLabel(cr) {
			continue
		}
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

	resp := types.AccessRolesResponse{
		Roles:                  toPublic(entries),
		OperatorGrantAny:       h.grantAny,
		CanEscalateRole:        h.callerMayEscalate(r, "roles", namespace),
		CanEscalateClusterRole: h.callerMayEscalate(r, "clusterroles", ""),
	}
	if res := r.URL.Query().Get("resource"); res != "" {
		switch res {
		case "agentsessions", "jobs", "cronjobs":
			allowed := h.callerMayUpdate(r, res, namespace, r.URL.Query().Get("name"))
			resp.CanUpdate = &allowed
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// GetDiscovery handles GET /api/v1/namespaces/{namespace}/access/discovery.
// It returns API groups, resources and verbs discovered from the cluster so
// the console can suggest values when authoring own permission rules.
func (h *AccessHandler) GetDiscovery(w http.ResponseWriter, r *http.Request) {
	_, lists, err := h.clientset.Discovery().ServerGroupsAndResources()
	if err != nil && len(lists) == 0 {
		writeK8sError(w, "Failed to discover cluster resources", err)
		return
	}

	groupMap := make(map[string]map[string]types.AccessAPIResource)
	for _, list := range lists {
		if list == nil {
			continue
		}
		gv, parseErr := schema.ParseGroupVersion(list.GroupVersion)
		if parseErr != nil {
			continue
		}
		resMap, ok := groupMap[gv.Group]
		if !ok {
			resMap = make(map[string]types.AccessAPIResource)
			groupMap[gv.Group] = resMap
		}
		for _, res := range list.APIResources {
			if existing, exists := resMap[res.Name]; exists {
				// Merge verbs when a resource appears in multiple versions.
				seen := make(map[string]struct{}, len(existing.Verbs))
				for _, v := range existing.Verbs {
					seen[v] = struct{}{}
				}
				for _, v := range res.Verbs {
					if _, ok := seen[v]; !ok {
						existing.Verbs = append(existing.Verbs, v)
						seen[v] = struct{}{}
					}
				}
				sort.Strings(existing.Verbs)
				resMap[res.Name] = existing
				continue
			}
			verbs := make([]string, len(res.Verbs))
			copy(verbs, res.Verbs)
			sort.Strings(verbs)
			resMap[res.Name] = types.AccessAPIResource{
				Name:       res.Name,
				Namespaced: res.Namespaced,
				Verbs:      verbs,
			}
		}
	}

	groupNames := make([]string, 0, len(groupMap))
	for g := range groupMap {
		groupNames = append(groupNames, g)
	}
	sort.Strings(groupNames)

	groups := make([]types.AccessAPIGroup, 0, len(groupNames))
	for _, g := range groupNames {
		resMap := groupMap[g]
		resNames := make([]string, 0, len(resMap))
		for n := range resMap {
			resNames = append(resNames, n)
		}
		sort.Strings(resNames)
		resources := make([]types.AccessAPIResource, 0, len(resNames))
		for _, n := range resNames {
			resources = append(resources, resMap[n])
		}
		groups = append(groups, types.AccessAPIGroup{
			Name:      g,
			Resources: resources,
		})
	}

	writeJSON(w, http.StatusOK, types.AccessDiscoveryResponse{Groups: groups})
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
	return h.callerSAR(r, rbacv1.GroupName, resource, namespace, name, "bind")
}

// callerMayEscalate reports whether the current caller holds the escalate verb
// on roles (in namespace) or clusterroles (cluster-wide).
func (h *AccessHandler) callerMayEscalate(r *http.Request, resource, namespace string) bool {
	return h.callerSAR(r, rbacv1.GroupName, resource, namespace, "", "escalate")
}

// callerMayUpdate reports whether the current caller may update the named
// kubeadp.io object in namespace.
func (h *AccessHandler) callerMayUpdate(r *http.Request, resource, namespace, name string) bool {
	return h.callerSAR(r, "kubeadp.io", resource, namespace, name, "update")
}

func (h *AccessHandler) callerSAR(r *http.Request, group, resource, namespace, name, verb string) bool {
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
				Verb:      verb,
				Group:     group,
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
