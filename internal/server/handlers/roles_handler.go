// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/sync/errgroup"
	authzv1 "k8s.io/api/authorization/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// RolesHandler serves Kubernetes Roles and ClusterRoles (rbac.authorization.k8s.io)
// to the console.
//
// Reads list and fetch only objects labelled kubeadp.io/role=true, using the
// server's own client (never impersonation). Callers need kubeadp.io get/list
// rights on roles/clusterroles, not rbac.authorization.k8s.io read rights. A
// role without the label is answered as NotFound.
//
// Writes (create, update, delete, and Available for Access) run as the caller
// through the impersonated clientset, so Kubernetes refuses any write the
// caller does not hold. Create always sets kubeadp.io/role=true.
//
// "Available for Access" is represented by a kubeadp-managed grant of verb
// "bind" on exactly this role, bound to the operator ServiceAccount:
//   - for a namespaced Role, a Role named kubeadp-grant-<name> plus a
//     RoleBinding in the same namespace (a RoleBinding may name a ServiceAccount
//     of another namespace as its subject, so the cross-namespace operator
//     ServiceAccount is a valid subject);
//   - for a ClusterRole, a ClusterRole named kubeadp-grant-<name> plus a
//     ClusterRoleBinding.
//
// The kubeadp.io/role label only controls console visibility and never grants
// any right. Making a role available requires the caller themself to be able to
// create the grant: Kubernetes refuses a grant the caller does not hold
// (escalation).
//
// Whether the operator may bind a role (AvailableForAccess) is asked of the API
// server with a SubjectAccessReview for the operator ServiceAccount: it is true
// both when a release was created here and when the installation granted the
// operator the bind right (Helm grantableRoles). Only a release created here can
// be switched off from the console (ReleasedHere).
type RolesHandler struct {
	k8sClient             client.Client
	clientset             kubernetes.Interface
	controllerSAName      string
	controllerSANamespace string

	// avalCache short-circuits SubjectAccessReviews for AvailableForAccess. A
	// release or un-release clears the affected entry.
	avalMu    sync.Mutex
	avalCache map[string]avalEntry
}

type avalEntry struct {
	allowed bool
	at      time.Time
}

// NewRolesHandler creates a RolesHandler. controllerSAName/Namespace identify
// the operator ServiceAccount that a release binds, and the subject the
// AvailableForAccess review is asked about.
func NewRolesHandler(k8sClient client.Client, clientset kubernetes.Interface, controllerSAName, controllerSANamespace string) *RolesHandler {
	return &RolesHandler{
		k8sClient:             k8sClient,
		clientset:             clientset,
		controllerSAName:      controllerSAName,
		controllerSANamespace: controllerSANamespace,
		avalCache:             make(map[string]avalEntry),
	}
}

const (
	// RoleLabelKey opts a Kubernetes Role or ClusterRole into the kubeadp
	// console list, get and access picker. It never grants any right by itself.
	RoleLabelKey = "kubeadp.io/role"
	// RoleLabelValue is the required value for RoleLabelKey.
	RoleLabelValue = "true"
	// RoleLabelSelector selects only Roles and ClusterRoles opted into kubeadp.
	RoleLabelSelector = RoleLabelKey + "=" + RoleLabelValue

	// grantClusterRolePrefix / grantClusterRoleBindingPrefix name the objects
	// created for "Available for Access". They are fixed and human-recognisable.
	grantClusterRolePrefix        = "kubeadp-grant-"
	grantClusterRoleBindingPrefix = "kubeadp-grant-bind-"
	// grantManagedByLabel / grantManagedByValue mark kubeadp-managed objects.
	grantManagedByLabel = "app.kubernetes.io/managed-by"
	grantManagedByValue = "kubeadp"
	// grantRoleLabel marks an object as an "Available for Access" grant helper.
	// The role it is for lives in the annotation below; label values cannot
	// contain "/" or exceed 63 characters, so kind/namespace/name go in an
	// annotation.
	grantRoleLabel = "kubeadp.io/role-grant"
	// grantForAnnotation records which role (kind/namespace/name) a grant is for.
	grantForAnnotation = "kubeadp.io/grant-for"

	// grantAvalCacheTTL is how long an AvailableForAccess review result is kept.
	grantAvalCacheTTL = 30 * time.Second
	// grantAvalConcurrency caps how many uncached availability reviews a single
	// list request may issue at the same time.
	grantAvalConcurrency = 10
)

// errOperatorIdentity is returned when the operator ServiceAccount is not
// configured, so availability is unknown rather than a definitive "false".
func errOperatorIdentity() error {
	return fmt.Errorf("the operator ServiceAccount is not configured (set KUBEADP_CONTROLLER_SERVICE_ACCOUNT and POD_NAMESPACE)")
}

// grantObjectName builds the grant object name for a role, keeping long role
// names within the Kubernetes object-name limit and shortening with a hash so
// names stay unique per kind.
func grantObjectName(prefix, kind, roleName string) string {
	full := prefix + roleName
	if len(full) <= 200 {
		return full
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + roleName))
	hash := hex.EncodeToString(sum[:6])
	if len(roleName) > 40 {
		roleName = roleName[len(roleName)-40:]
	}
	return prefix + hash + "-" + roleName
}

func roleResource(kind string) string {
	if kind == "ClusterRole" {
		return "clusterroles"
	}
	return "roles"
}

func bindingResource(kind string) string {
	if kind == "ClusterRole" {
		return "clusterrolebindings"
	}
	return "rolebindings"
}

func hasRoleLabel(obj metav1.Object) bool {
	if obj == nil {
		return false
	}
	return obj.GetLabels()[RoleLabelKey] == RoleLabelValue
}

func isSystemRole(name string, labels map[string]string) bool {
	if strings.HasPrefix(name, "system:") {
		return true
	}
	if labels != nil {
		if _, ok := labels["kubernetes.io/bootstrapping"]; ok {
			return true
		}
	}
	return false
}

// grantKey is the map key identifying the role a grant is for. Namespaces are
// DNS labels that never contain "/", so the joined key is unambiguous.
func grantKey(kind, namespace, name string) string {
	return kind + "/" + namespace + "/" + name
}

func grantLabels() map[string]string {
	return map[string]string{
		grantManagedByLabel: grantManagedByValue,
		grantRoleLabel:      "true",
	}
}

// grantAnnotations records which role a grant helper is for. It is carried in
// an annotation because its value contains "/" and may exceed 63 characters.
func grantAnnotations(kind, namespace, name string) map[string]string {
	return map[string]string{
		grantForAnnotation: grantKey(kind, namespace, name),
	}
}

// grantForValue returns the role a grant helper object is for, if it is one of
// our grant helpers.
func grantForValue(obj metav1.Object) (string, bool) {
	labels := obj.GetLabels()
	if labels == nil || labels[grantManagedByLabel] != grantManagedByValue || labels[grantRoleLabel] != "true" {
		return "", false
	}
	return obj.GetAnnotations()[grantForAnnotation], true
}

// isOurGrantObj reports whether an object at a grant name was created by kubeadp
// for exactly this role. An object without the labels, or for another role, is
// never used or deleted.
func isOurGrantObj(obj metav1.Object, kind, namespace, name string) bool {
	v, ok := grantForValue(obj)
	return ok && v == grantKey(kind, namespace, name)
}

// isGrantObject reports whether an object is one of our role-grant helper
// objects, which are not roles themselves and must be hidden from the list.
// An object is a grant only when it carries our labels AND its name is exactly
// the grant name for the role its annotation names; any other object (even with
// the labels, e.g. a role someone labelled) is listed as a normal role.
func isGrantObject(obj metav1.Object) bool {
	v, ok := grantForValue(obj)
	if !ok || v == "" {
		return false
	}
	kind, _, name := splitGrantKey(v)
	if kind == "" || name == "" {
		return false
	}
	return obj.GetName() == grantObjectName(grantClusterRolePrefix, kind, name)
}

// avalResult is the outcome of one availability review: either an answer or an
// error. On error the console shows "unknown" rather than a wrong "false".
type avalResult struct {
	allowed *bool
	err     error
}

// availableForAccess reports whether the operator may bind a single role, asked
// of the API server with a SubjectAccessReview for the operator ServiceAccount.
// It is true when a release was created here AND when the installation granted
// the bind right.
func (h *RolesHandler) availableForAccess(ctx context.Context, kind, namespace, name string) (bool, error) {
	if h.controllerSAName == "" || h.controllerSANamespace == "" {
		return false, errOperatorIdentity()
	}
	key := grantKey(kind, namespace, name)
	h.avalMu.Lock()
	if e, ok := h.avalCache[key]; ok && time.Since(e.at) < grantAvalCacheTTL {
		h.avalMu.Unlock()
		return e.allowed, nil
	}
	h.avalMu.Unlock()
	return h.avalPoll(ctx, kind, namespace, name)
}

// availabilities resolves the availability of several roles at the same time,
// running at most grantAvalConcurrency uncached reviews concurrently. Cached
// answers are reused; a failed review reports an error for that one role so the
// rest of the list is still answered, never a wrong "false".
func (h *RolesHandler) availabilities(ctx context.Context, keys []string) map[string]avalResult {
	out := make(map[string]avalResult, len(keys))
	if h.controllerSAName == "" || h.controllerSANamespace == "" {
		for _, k := range keys {
			out[k] = avalResult{err: errOperatorIdentity()}
		}
		return out
	}
	var pending []string
	for _, k := range keys {
		h.avalMu.Lock()
		e, ok := h.avalCache[k]
		h.avalMu.Unlock()
		if ok && time.Since(e.at) < grantAvalCacheTTL {
			v := e.allowed
			out[k] = avalResult{allowed: &v}
			continue
		}
		pending = append(pending, k)
	}
	if len(pending) == 0 {
		return out
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(grantAvalConcurrency)
	var mu sync.Mutex
	for _, k := range pending {
		k := k
		g.Go(func() error {
			kind, namespace, name := splitGrantKey(k)
			allowed, err := h.avalPoll(gctx, kind, namespace, name)
			mu.Lock()
			if err != nil {
				out[k] = avalResult{err: err}
			} else {
				v := allowed
				out[k] = avalResult{allowed: &v}
			}
			mu.Unlock()
			return nil
		})
	}
	_ = g.Wait()
	return out
}

func splitGrantKey(k string) (kind, namespace, name string) {
	parts := strings.SplitN(k, "/", 3)
	if len(parts) == 3 {
		return parts[0], parts[1], parts[2]
	}
	return k, "", ""
}

// avalPoll asks the API server whether the operator ServiceAccount may bind the
// role and caches the result. The server's own identity issues the review, so
// the caller does not need any right on SubjectAccessReviews.
func (h *RolesHandler) avalPoll(ctx context.Context, kind, namespace, name string) (bool, error) {
	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace: namespace,
				Verb:      "bind",
				Group:     rbacv1.GroupName,
				Resource:  roleResource(kind),
				Name:      name,
			},
			User:   "system:serviceaccount:" + h.controllerSANamespace + ":" + h.controllerSAName,
			Groups: []string{"system:serviceaccounts", "system:serviceaccounts:" + h.controllerSANamespace, "system:authenticated"},
		},
	}
	resp, err := h.clientset.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return false, err
	}
	// Cache only an "allowed" answer: a "no" is re-asked so that a role the
	// user has just released does not stay hidden behind a stale negative.
	if resp.Status.Allowed {
		h.avalMu.Lock()
		h.avalCache[grantKey(kind, namespace, name)] = avalEntry{allowed: true, at: time.Now()}
		h.avalMu.Unlock()
	}
	return resp.Status.Allowed, nil
}

func (h *RolesHandler) clearAvalCache(kind, namespace, name string) {
	h.avalMu.Lock()
	delete(h.avalCache, grantKey(kind, namespace, name))
	h.avalMu.Unlock()
}

// impersonated returns the per-request clientset that acts as the caller.
func (h *RolesHandler) impersonated(r *http.Request) kubernetes.Interface {
	return clientsetFromContext(r.Context(), h.clientset)
}

func (h *RolesHandler) desiredGrantObj(kind, namespace, name string) metav1.Object {
	rules := []rbacv1.PolicyRule{{
		APIGroups:     []string{rbacv1.GroupName},
		Resources:     []string{roleResource(kind)},
		ResourceNames: []string{name},
		Verbs:         []string{"bind"},
	}}
	labels := grantLabels()
	anns := grantAnnotations(kind, namespace, name)
	gname := grantObjectName(grantClusterRolePrefix, kind, name)
	if kind == "Role" {
		return &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: gname, Namespace: namespace, Labels: labels, Annotations: anns}, Rules: rules}
	}
	return &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: gname, Labels: labels, Annotations: anns}, Rules: rules}
}

func (h *RolesHandler) desiredGrantBinding(kind, namespace, name string) metav1.Object {
	roleName := grantObjectName(grantClusterRolePrefix, kind, name)
	bname := grantObjectName(grantClusterRoleBindingPrefix, kind, name)
	labels := grantLabels()
	anns := grantAnnotations(kind, namespace, name)
	subject := rbacv1.Subject{Kind: "ServiceAccount", Namespace: h.controllerSANamespace, Name: h.controllerSAName}
	ref := rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: roleName}
	if kind == "Role" {
		ref.Kind = "Role"
		return &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: bname, Namespace: namespace, Labels: labels, Annotations: anns},
			RoleRef:    ref,
			Subjects:   []rbacv1.Subject{subject},
		}
	}
	return &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: bname, Labels: labels, Annotations: anns},
		RoleRef:    ref,
		Subjects:   []rbacv1.Subject{subject},
	}
}

func (h *RolesHandler) getGrantObj(ctx context.Context, cs kubernetes.Interface, kind, namespace, name string) (metav1.Object, error) {
	gname := grantObjectName(grantClusterRolePrefix, kind, name)
	if kind == "Role" {
		return cs.RbacV1().Roles(namespace).Get(ctx, gname, metav1.GetOptions{})
	}
	return cs.RbacV1().ClusterRoles().Get(ctx, gname, metav1.GetOptions{})
}

func (h *RolesHandler) getGrantBinding(ctx context.Context, cs kubernetes.Interface, kind, namespace, name string) (metav1.Object, error) {
	bname := grantObjectName(grantClusterRoleBindingPrefix, kind, name)
	if kind == "Role" {
		return cs.RbacV1().RoleBindings(namespace).Get(ctx, bname, metav1.GetOptions{})
	}
	return cs.RbacV1().ClusterRoleBindings().Get(ctx, bname, metav1.GetOptions{})
}

func (h *RolesHandler) createGrantObj(ctx context.Context, cs kubernetes.Interface, kind, namespace string, obj metav1.Object) error {
	if kind == "Role" {
		_, err := cs.RbacV1().Roles(namespace).Create(ctx, obj.(*rbacv1.Role), metav1.CreateOptions{})
		return err
	}
	_, err := cs.RbacV1().ClusterRoles().Create(ctx, obj.(*rbacv1.ClusterRole), metav1.CreateOptions{})
	return err
}

func (h *RolesHandler) createGrantBinding(ctx context.Context, cs kubernetes.Interface, kind, namespace string, obj metav1.Object) error {
	if kind == "Role" {
		_, err := cs.RbacV1().RoleBindings(namespace).Create(ctx, obj.(*rbacv1.RoleBinding), metav1.CreateOptions{})
		return err
	}
	_, err := cs.RbacV1().ClusterRoleBindings().Create(ctx, obj.(*rbacv1.ClusterRoleBinding), metav1.CreateOptions{})
	return err
}

func (h *RolesHandler) deleteGrantObj(ctx context.Context, cs kubernetes.Interface, kind, namespace, name string) error {
	if kind == "Role" {
		return cs.RbacV1().Roles(namespace).Delete(ctx, name, metav1.DeleteOptions{})
	}
	return cs.RbacV1().ClusterRoles().Delete(ctx, name, metav1.DeleteOptions{})
}

func (h *RolesHandler) deleteGrantBinding(ctx context.Context, cs kubernetes.Interface, kind, namespace, name string) error {
	if kind == "Role" {
		return cs.RbacV1().RoleBindings(namespace).Delete(ctx, name, metav1.DeleteOptions{})
	}
	return cs.RbacV1().ClusterRoleBindings().Delete(ctx, name, metav1.DeleteOptions{})
}

// isOurGrant reports whether the grant object for the role exists and is ours.
func (h *RolesHandler) isOurGrant(ctx context.Context, cs kubernetes.Interface, kind, namespace, name string) bool {
	obj, err := h.getGrantObj(ctx, cs, kind, namespace, name)
	if err != nil {
		return false
	}
	return isOurGrantObj(obj, kind, namespace, name)
}

// ensureGrant makes the role available for access: it creates (or repairs) the
// grant role and binding. A foreign object at a grant name is never used or
// deleted; an incomplete object of ours is repaired.
func (h *RolesHandler) ensureGrant(ctx context.Context, cs kubernetes.Interface, kind, namespace, name string) error {
	if h.controllerSAName == "" || h.controllerSANamespace == "" {
		return errOperatorIdentity()
	}
	desired := h.desiredGrantObj(kind, namespace, name)
	existing, err := h.getGrantObj(ctx, cs, kind, namespace, name)
	switch {
	case apierrors.IsNotFound(err):
		if err := h.createGrantObj(ctx, cs, kind, namespace, desired); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if !isOurGrantObj(existing, kind, namespace, name) {
			return apierrors.NewConflict(schema.GroupResource{Group: rbacv1.GroupName, Resource: roleResource(kind)}, existing.GetName(), fmt.Errorf("not managed by kubeadp; refuse to modify it"))
		}
		if err := h.repairGrantObj(ctx, cs, kind, namespace, existing, desired); err != nil {
			return err
		}
	}

	bind := h.desiredGrantBinding(kind, namespace, name)
	eb, err := h.getGrantBinding(ctx, cs, kind, namespace, name)
	switch {
	case apierrors.IsNotFound(err):
		if err := h.createGrantBinding(ctx, cs, kind, namespace, bind); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if !isOurGrantObj(eb, kind, namespace, name) {
			return apierrors.NewConflict(schema.GroupResource{Group: rbacv1.GroupName, Resource: bindingResource(kind)}, eb.GetName(), fmt.Errorf("not managed by kubeadp; refuse to modify it"))
		}
		if err := h.repairGrantBinding(ctx, cs, kind, namespace, eb, bind); err != nil {
			return err
		}
	}
	h.clearAvalCache(kind, namespace, name)
	return nil
}

// removeGrant deletes the grant for the role. A foreign object at a grant name
// is never deleted: when requireOurs is set a foreign object is a conflict; when
// false (deleting the role itself) it is left in place so it does not block the
// deletion.
func (h *RolesHandler) removeGrant(ctx context.Context, cs kubernetes.Interface, kind, namespace, name string, requireOurs bool) error {
	foreign := func(gk metav1.Object) error {
		gr := schema.GroupResource{Group: rbacv1.GroupName, Resource: roleResource(kind)}
		return apierrors.NewConflict(gr, gk.GetName(), fmt.Errorf("an object %q with this name already exists and is not managed by kubeadp", gk.GetName()))
	}
	eb, err := h.getGrantBinding(ctx, cs, kind, namespace, name)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return err
		}
	} else {
		if !isOurGrantObj(eb, kind, namespace, name) {
			if requireOurs {
				return foreign(eb)
			}
		} else if err := h.deleteGrantBinding(ctx, cs, kind, eb.GetNamespace(), eb.GetName()); err != nil {
			return err
		}
	}
	eg, err := h.getGrantObj(ctx, cs, kind, namespace, name)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return err
		}
	} else {
		if !isOurGrantObj(eg, kind, namespace, name) {
			if requireOurs {
				return foreign(eg)
			}
		} else if err := h.deleteGrantObj(ctx, cs, kind, eg.GetNamespace(), eg.GetName()); err != nil {
			return err
		}
	}
	h.clearAvalCache(kind, namespace, name)
	return nil
}

// repairGrantObj brings an existing grant object of ours back to the desired
// rules, labels and annotations.
func (h *RolesHandler) repairGrantObj(ctx context.Context, cs kubernetes.Interface, kind, namespace string, existing, desired metav1.Object) error {
	switch e := existing.(type) {
	case *rbacv1.Role:
		d := desired.(*rbacv1.Role)
		if reflect.DeepEqual(e.Labels, d.Labels) && reflect.DeepEqual(e.Annotations, d.Annotations) && reflect.DeepEqual(e.Rules, d.Rules) {
			return nil
		}
		e.Labels = d.Labels
		e.Annotations = d.Annotations
		e.Rules = d.Rules
		_, err := cs.RbacV1().Roles(namespace).Update(ctx, e, metav1.UpdateOptions{})
		return err
	case *rbacv1.ClusterRole:
		d := desired.(*rbacv1.ClusterRole)
		if reflect.DeepEqual(e.Labels, d.Labels) && reflect.DeepEqual(e.Annotations, d.Annotations) && reflect.DeepEqual(e.Rules, d.Rules) {
			return nil
		}
		e.Labels = d.Labels
		e.Annotations = d.Annotations
		e.Rules = d.Rules
		_, err := cs.RbacV1().ClusterRoles().Update(ctx, e, metav1.UpdateOptions{})
		return err
	}
	return fmt.Errorf("unexpected grant object type %T", existing)
}

// repairGrantBinding brings an existing grant binding of ours back to the
// desired subjects, labels and annotations, recreating it when the immutable
// roleRef differs.
func (h *RolesHandler) repairGrantBinding(ctx context.Context, cs kubernetes.Interface, kind, namespace string, existing, desired metav1.Object) error {
	switch e := existing.(type) {
	case *rbacv1.RoleBinding:
		d := desired.(*rbacv1.RoleBinding)
		if reflect.DeepEqual(e.Labels, d.Labels) && reflect.DeepEqual(e.Annotations, d.Annotations) && reflect.DeepEqual(e.Subjects, d.Subjects) && e.RoleRef == d.RoleRef {
			return nil
		}
		if e.RoleRef != d.RoleRef {
			if err := cs.RbacV1().RoleBindings(e.Namespace).Delete(ctx, e.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
			_, err := cs.RbacV1().RoleBindings(e.Namespace).Create(ctx, d, metav1.CreateOptions{})
			return err
		}
		e.Labels = d.Labels
		e.Annotations = d.Annotations
		e.Subjects = d.Subjects
		_, err := cs.RbacV1().RoleBindings(e.Namespace).Update(ctx, e, metav1.UpdateOptions{})
		return err
	case *rbacv1.ClusterRoleBinding:
		d := desired.(*rbacv1.ClusterRoleBinding)
		if reflect.DeepEqual(e.Labels, d.Labels) && reflect.DeepEqual(e.Annotations, d.Annotations) && reflect.DeepEqual(e.Subjects, d.Subjects) && e.RoleRef == d.RoleRef {
			return nil
		}
		if e.RoleRef != d.RoleRef {
			if err := cs.RbacV1().ClusterRoleBindings().Delete(ctx, e.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
			_, err := cs.RbacV1().ClusterRoleBindings().Create(ctx, d, metav1.CreateOptions{})
			return err
		}
		e.Labels = d.Labels
		e.Annotations = d.Annotations
		e.Subjects = d.Subjects
		_, err := cs.RbacV1().ClusterRoleBindings().Update(ctx, e, metav1.UpdateOptions{})
		return err
	}
	return fmt.Errorf("unexpected grant binding type %T", existing)
}

// applyAvailable reflects the requested AvailableForAccess state after a create
// or update write and returns the release error, if any. The role write already
// happened; a failure here means the role was saved but the release did not.
// Turning availability off removes the release; a foreign object at a grant name
// is a conflict because the user explicitly asked to un-release.
func (h *RolesHandler) applyAvailable(ctx context.Context, cs kubernetes.Interface, kind, namespace, name string, want bool) error {
	if !want {
		return h.removeGrant(ctx, cs, kind, namespace, name, true)
	}
	return h.ensureGrant(ctx, cs, kind, namespace, name)
}

// roleUsers is the per-request set of jobs, sessions and cronjobs whose access
// spec may bind roles. It is assembled once per request so a list does not
// enumerate them once per role.
type roleUsers struct {
	jobs       []kubeadpv1alpha1.Job
	sessions   []kubeadpv1alpha1.AgentSession
	cronjobs   []kubeadpv1alpha1.CronJob
	incomplete bool
}

// userLists lists the kubeadp objects that can carry an access spec as the
// caller, scoped to the given namespace (the namespace of the request; for
// cluster roles the console sends the namespace it wants Used By to cover, which
// may be empty for a cluster-wide view). Incomplete is true when the caller may
// not list one of the kinds, in which case UsedBy may miss objects the caller
// cannot see.
// usedByNamespace resolves the namespace Used By should cover. For a Role it is
// the request namespace; for a ClusterRole it is the ?namespace query parameter
// the console sends (the API server itself requires none for cluster roles).
func usedByNamespace(r *http.Request, kind, namespace string) string {
	if kind == "ClusterRole" {
		return r.URL.Query().Get("namespace")
	}
	return namespace
}

func (h *RolesHandler) userLists(r *http.Request, namespace string) roleUsers {
	var ru roleUsers
	kc := clientFromContext(r.Context(), h.k8sClient)
	opts := &client.ListOptions{}
	if namespace != "" {
		opts.Namespace = namespace
	}
	var jobs kubeadpv1alpha1.JobList
	if err := kc.List(r.Context(), &jobs, opts); err != nil {
		ru.incomplete = true
	} else {
		ru.jobs = jobs.Items
	}
	var sessions kubeadpv1alpha1.AgentSessionList
	if err := kc.List(r.Context(), &sessions, opts); err != nil {
		ru.incomplete = true
	} else {
		ru.sessions = sessions.Items
	}
	var cronjobs kubeadpv1alpha1.CronJobList
	if err := kc.List(r.Context(), &cronjobs, opts); err != nil {
		ru.incomplete = true
	} else {
		ru.cronjobs = cronjobs.Items
	}
	return ru
}

func (ru roleUsers) usedBy(kind, namespace, name string) []types.RoleUser {
	var out []types.RoleUser
	for i := range ru.jobs {
		if accessUsesRole(ru.jobs[i].Spec.Access, kind, namespace, name, ru.jobs[i].Namespace) {
			out = append(out, types.RoleUser{Kind: "job", Name: ru.jobs[i].Name, Namespace: ru.jobs[i].Namespace})
		}
	}
	for i := range ru.sessions {
		if accessUsesRole(ru.sessions[i].Spec.Access, kind, namespace, name, ru.sessions[i].Namespace) {
			out = append(out, types.RoleUser{Kind: "session", Name: ru.sessions[i].Name, Namespace: ru.sessions[i].Namespace})
		}
	}
	for i := range ru.cronjobs {
		if accessUsesRole(ru.cronjobs[i].Spec.JobTemplate.Spec.Access, kind, namespace, name, ru.cronjobs[i].Namespace) {
			out = append(out, types.RoleUser{Kind: "cronjob", Name: ru.cronjobs[i].Name, Namespace: ru.cronjobs[i].Namespace})
		}
	}
	return out
}

// accessUsesRole reports whether an access spec names this role. For a Role
// entry without an explicit namespace (objNS) the namespace of the object that
// carries the access spec is implied, matching how the controller resolves it.
func accessUsesRole(access *kubeadpv1alpha1.AccessSpec, kind, namespace, name, objNS string) bool {
	if access == nil {
		return false
	}
	for _, role := range access.Roles {
		if kind == "ClusterRole" {
			if role.Kind == kubeadpv1alpha1.AccessRoleKindClusterRole && role.Name == name {
				return true
			}
		} else if role.Kind == kubeadpv1alpha1.AccessRoleKindRole && role.Name == name {
			effNS := role.Namespace
			if effNS == "" {
				effNS = objNS
			}
			if effNS == namespace {
				return true
			}
		}
	}
	return false
}

func (h *RolesHandler) toItem(ctx context.Context, kind, namespace, scope string, obj metav1.Object, rules []rbacv1.PolicyRule, raw json.RawMessage, ru roleUsers, avail avalResult, releasedHere bool) types.RoleItem {
	name := obj.GetName()
	return types.RoleItem{
		Kind:               kind,
		Name:               name,
		Namespace:          obj.GetNamespace(),
		Scope:              scope,
		System:             isSystemRole(name, obj.GetLabels()),
		Rules:              rules,
		AvailableForAccess: avail.allowed,
		AvailableError:     errString(avail.err),
		ReleasedHere:       releasedHere,
		UsedBy:             ru.usedBy(kind, namespace, name),
		UsedByIncomplete:   ru.incomplete,
		CreationTimestamp:  obj.GetCreationTimestamp(),
		ResourceVersion:    obj.GetResourceVersion(),
		Object:             raw,
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// pendingRole is a role collected for a list, resolved in bulk.
type pendingRole struct {
	kind, namespace, name, scope string
	obj                          metav1.Object
	rules                        []rbacv1.PolicyRule
	raw                          json.RawMessage
}

// roleListItems resolves availability and ReleasedHere for a set of roles. The
// grantFor set is built once from the grants already present in the listed
// objects (before they are filtered out) so ReleasedHere does not fetch one
// grant per role.
func (h *RolesHandler) roleListItems(ctx context.Context, ru roleUsers, roles []pendingRole, grantFor map[string]bool) []types.RoleItem {
	var keys []string
	for _, p := range roles {
		keys = append(keys, grantKey(p.kind, p.namespace, p.name))
	}
	avails := h.availabilities(ctx, keys)
	items := make([]types.RoleItem, 0, len(roles))
	for _, p := range roles {
		items = append(items, h.toItem(ctx, p.kind, p.namespace, p.scope, p.obj, p.rules, p.raw, ru, avails[grantKey(p.kind, p.namespace, p.name)], grantFor[grantKey(p.kind, p.namespace, p.name)]))
	}
	return items
}

// callerCanList evaluates a SubjectAccessReview for the caller on kubeadp.io.
// When authentication is disabled (no UserInfo in context), every check allows.
func (h *RolesHandler) callerCanList(ctx context.Context, resource, namespace string) (bool, error) {
	userInfo := authmiddleware.GetUserInfo(ctx)
	if userInfo == nil {
		return true, nil
	}
	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			UID:    userInfo.UID,
			Groups: userInfo.Groups,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace: namespace,
				Verb:      "list",
				Group:     "kubeadp.io",
				Resource:  resource,
			},
		},
	}
	res, err := h.clientset.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return false, fmt.Errorf("failed to evaluate SubjectAccessReview: %w", err)
	}
	return res.Status.Allowed, nil
}

// grantForSet returns the set of role keys that have a kubeadp-managed grant
// helper object. It uses the server's client and selects only grant helpers
// (kubeadp.io/role-grant=true), never touching kubeadp.io/role.
func (h *RolesHandler) grantForSet(ctx context.Context, kind, namespace string) (map[string]bool, error) {
	grantFor := map[string]bool{}
	opts := metav1.ListOptions{LabelSelector: grantRoleLabel + "=true"}
	if kind == "Role" {
		list, err := h.clientset.RbacV1().Roles(namespace).List(ctx, opts)
		if err != nil {
			return nil, err
		}
		for i := range list.Items {
			role := &list.Items[i]
			if isGrantObject(role) {
				if v, ok := grantForValue(role); ok {
					grantFor[v] = true
				}
			}
		}
		return grantFor, nil
	}
	list, err := h.clientset.RbacV1().ClusterRoles().List(ctx, opts)
	if err != nil {
		return nil, err
	}
	for i := range list.Items {
		cr := &list.Items[i]
		if isGrantObject(cr) {
			if v, ok := grantForValue(cr); ok {
				grantFor[v] = true
			}
		}
	}
	return grantFor, nil
}

// ListAllRoles handles GET /api/v1/roles. It lists Roles and ClusterRoles
// labelled kubeadp.io/role=true across all namespaces the caller may see (or
// the single ?namespace= requested) using the server's own account and a label
// selector. Read access is checked via kubeadp.io SubjectAccessReview.
func (h *RolesHandler) ListAllRoles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	reqNS := r.URL.Query().Get("namespace")

	canClusterRoles, err := h.callerCanList(ctx, "clusterroles", "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}
	canAllRoles, err := h.callerCanList(ctx, "roles", "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}

	opts := metav1.ListOptions{LabelSelector: RoleLabelSelector}
	grantFor := map[string]bool{}
	var roles []pendingRole
	anyAllowed := canAllRoles || canClusterRoles

	if reqNS != "" {
		canNS := canAllRoles
		if !canNS {
			canNS, err = h.callerCanList(ctx, "roles", reqNS)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "InternalError", err.Error())
				return
			}
		}
		if !canNS && !canClusterRoles {
			writeError(w, http.StatusForbidden, "Forbidden", "Forbidden: missing permission list on roles (kubeadp.io) in namespace "+reqNS)
			return
		}
		if canNS {
			list, err := h.clientset.RbacV1().Roles(reqNS).List(ctx, opts)
			if err != nil {
				writeK8sError(w, "Failed to list roles", err)
				return
			}
			gf, err := h.grantForSet(ctx, "Role", reqNS)
			if err != nil {
				writeK8sError(w, "Failed to list role grants", err)
				return
			}
			for k, v := range gf {
				grantFor[k] = v
			}
			for i := range list.Items {
				role := &list.Items[i]
				if !hasRoleLabel(role) || isGrantObject(role) {
					continue
				}
				raw, _ := json.Marshal(role)
				roles = append(roles, pendingRole{kind: "Role", namespace: role.Namespace, name: role.Name, scope: "namespace", obj: role, rules: role.Rules, raw: raw})
			}
		}
	} else {
		list, err := h.clientset.RbacV1().Roles(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			writeK8sError(w, "Failed to list roles", err)
			return
		}
		allowedNS := map[string]bool{}
		for i := range list.Items {
			role := &list.Items[i]
			if !hasRoleLabel(role) || isGrantObject(role) {
				continue
			}
			ns := role.Namespace
			allowed := canAllRoles
			if !allowed {
				var checked bool
				allowed, checked = allowedNS[ns]
				if !checked {
					allowed, err = h.callerCanList(ctx, "roles", ns)
					if err != nil {
						writeError(w, http.StatusInternalServerError, "InternalError", err.Error())
						return
					}
					allowedNS[ns] = allowed
				}
			}
			if !allowed {
				continue
			}
			anyAllowed = true
			raw, _ := json.Marshal(role)
			roles = append(roles, pendingRole{kind: "Role", namespace: ns, name: role.Name, scope: "namespace", obj: role, rules: role.Rules, raw: raw})
		}
		if anyAllowed {
			gf, err := h.grantForSet(ctx, "Role", metav1.NamespaceAll)
			if err != nil {
				writeK8sError(w, "Failed to list role grants", err)
				return
			}
			for k, v := range gf {
				grantFor[k] = v
			}
		} else {
			// No labelled roles matched (or none were in allowed namespaces).
			// Check whether the caller can list roles in any namespace before
			// answering 200 [] vs 403.
			nsList, nsErr := h.clientset.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
			if nsErr == nil {
				for i := range nsList.Items {
					ns := nsList.Items[i].Name
					if _, checked := allowedNS[ns]; checked {
						continue
					}
					ok, err := h.callerCanList(ctx, "roles", ns)
					if err != nil {
						writeError(w, http.StatusInternalServerError, "InternalError", err.Error())
						return
					}
					if ok {
						anyAllowed = true
						break
					}
				}
			}
		}
		if !anyAllowed {
			writeError(w, http.StatusForbidden, "Forbidden", "Forbidden: missing permission list on roles (kubeadp.io)")
			return
		}
	}

	if canClusterRoles {
		crList, err := h.clientset.RbacV1().ClusterRoles().List(ctx, opts)
		if err != nil {
			writeK8sError(w, "Failed to list cluster roles", err)
			return
		}
		gf, err := h.grantForSet(ctx, "ClusterRole", "")
		if err != nil {
			writeK8sError(w, "Failed to list cluster role grants", err)
			return
		}
		for k, v := range gf {
			grantFor[k] = v
		}
		for i := range crList.Items {
			cr := &crList.Items[i]
			if !hasRoleLabel(cr) || isGrantObject(cr) {
				continue
			}
			raw, _ := json.Marshal(cr)
			roles = append(roles, pendingRole{kind: "ClusterRole", name: cr.Name, scope: "cluster", obj: cr, rules: cr.Rules, raw: raw})
		}
	}

	ru := h.userLists(r, reqNS)
	writeJSON(w, http.StatusOK, types.ListRolesResponse{Items: h.roleListItems(ctx, ru, roles, grantFor)})
}

// ListRoles handles GET /api/v1/namespaces/{namespace}/roles.
func (h *RolesHandler) ListRoles(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	list, err := h.clientset.RbacV1().Roles(namespace).List(r.Context(), metav1.ListOptions{LabelSelector: RoleLabelSelector})
	if err != nil {
		writeK8sError(w, "Failed to list roles", err)
		return
	}
	ru := h.userLists(r, namespace)
	grantFor, err := h.grantForSet(r.Context(), "Role", namespace)
	if err != nil {
		writeK8sError(w, "Failed to list role grants", err)
		return
	}
	var roles []pendingRole
	for i := range list.Items {
		role := &list.Items[i]
		if !hasRoleLabel(role) || isGrantObject(role) {
			continue
		}
		raw, _ := json.Marshal(role)
		roles = append(roles, pendingRole{kind: "Role", namespace: namespace, name: role.Name, scope: "namespace", obj: role, rules: role.Rules, raw: raw})
	}
	writeJSON(w, http.StatusOK, types.ListRolesResponse{Items: h.roleListItems(r.Context(), ru, roles, grantFor)})
}

// ListClusterRoles handles GET /api/v1/clusterroles. The console may send a
// ?namespace= query parameter so Used By is scoped to one namespace the caller
// can see.
func (h *RolesHandler) ListClusterRoles(w http.ResponseWriter, r *http.Request) {
	list, err := h.clientset.RbacV1().ClusterRoles().List(r.Context(), metav1.ListOptions{LabelSelector: RoleLabelSelector})
	if err != nil {
		writeK8sError(w, "Failed to list cluster roles", err)
		return
	}
	namespace := r.URL.Query().Get("namespace")
	ru := h.userLists(r, namespace)
	grantFor, err := h.grantForSet(r.Context(), "ClusterRole", "")
	if err != nil {
		writeK8sError(w, "Failed to list cluster role grants", err)
		return
	}
	var roles []pendingRole
	for i := range list.Items {
		cr := &list.Items[i]
		if !hasRoleLabel(cr) || isGrantObject(cr) {
			continue
		}
		raw, _ := json.Marshal(cr)
		roles = append(roles, pendingRole{kind: "ClusterRole", name: cr.Name, scope: "cluster", obj: cr, rules: cr.Rules, raw: raw})
	}
	writeJSON(w, http.StatusOK, types.ListRolesResponse{Items: h.roleListItems(r.Context(), ru, roles, grantFor)})
}

// roleWriteItem builds the enriched view of a role after a single create or
// update, resolving availability (surfacing its error) and ReleasedHere.
func (h *RolesHandler) roleWriteItem(ctx context.Context, cs kubernetes.Interface, kind, namespace, scope string, obj metav1.Object, ru roleUsers, written *bool) types.RoleItem {
	raw, _ := json.Marshal(obj)
	var avail avalResult
	if written != nil {
		// A switch was just applied: carry the state that was written and do
		// not query (or cache) anything from this request.
		v := *written
		avail.allowed = &v
	} else {
		allow, aerr := h.availableForAccess(ctx, kind, namespace, obj.GetName())
		if aerr != nil {
			avail.err = aerr
		} else {
			v := allow
			avail.allowed = &v
		}
	}
	return h.toItem(ctx, kind, namespace, scope, obj, policyRulesOf(obj), raw, ru, avail, h.isOurGrant(ctx, cs, kind, namespace, obj.GetName()))
}

// getRole fetches a single labelled role (kind is "Role" or "ClusterRole")
// using the server's account and answers with its enriched view. A role without
// the kubeadp.io/role=true label is answered as NotFound.
func (h *RolesHandler) getRole(w http.ResponseWriter, r *http.Request, kind, namespace, name string) {
	obj, err := h.fetchRole(r.Context(), h.clientset, kind, namespace, name)
	if err != nil {
		writeK8sError(w, "Failed to get role", err)
		return
	}
	if !hasRoleLabel(obj) {
		gr := schema.GroupResource{Group: rbacv1.GroupName, Resource: roleResource(kind)}
		writeK8sError(w, "Failed to get role", apierrors.NewNotFound(gr, name))
		return
	}
	writeJSON(w, http.StatusOK, h.roleWriteItem(r.Context(), h.clientset, kind, namespace, scopeFor(kind), obj, h.userLists(r, usedByNamespace(r, kind, namespace)), nil))
}

// createRole creates a role (kind is "Role" or "ClusterRole") as the caller.
func (h *RolesHandler) createRole(w http.ResponseWriter, r *http.Request, kind, namespace string) {
	var req types.RoleRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "InvalidRequest", "invalid role payload: "+err.Error())
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "InvalidRequest", "role name is required")
		return
	}
	if refuseSystemRole(w, kind, req.Name, nil) {
		return
	}
	cs := h.impersonated(r)
	ru := h.userLists(r, usedByNamespace(r, kind, namespace))

	var (
		obj  metav1.Object
		err  error
		code int
	)
	switch kind {
	case "Role":
		role := &rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: namespace,
				Name:      req.Name,
				Labels:    map[string]string{RoleLabelKey: RoleLabelValue},
			},
			Rules: req.Rules,
		}
		obj, err = cs.RbacV1().Roles(namespace).Create(r.Context(), role, metav1.CreateOptions{})
		code = http.StatusCreated
	case "ClusterRole":
		cr := &rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{
				Name:   req.Name,
				Labels: map[string]string{RoleLabelKey: RoleLabelValue},
			},
			Rules: req.Rules,
		}
		obj, err = cs.RbacV1().ClusterRoles().Create(r.Context(), cr, metav1.CreateOptions{})
		code = http.StatusCreated
	}
	if err != nil {
		writeK8sError(w, "Failed to create role", err)
		return
	}

	// A missing AvailableForAccess leaves the release alone; nil semantics differ
	// from "turn it off". After a successful switch the answer carries the state
	// that was just written and nothing is cached from this request.
	var warning string
	var written *bool
	if req.AvailableForAccess != nil {
		want := *req.AvailableForAccess
		if err := h.applyAvailable(r.Context(), cs, kind, namespace, req.Name, want); err != nil {
			warning = "the role was saved, but making it available for access failed: " + err.Error()
		} else {
			written = &want
		}
	}
	item := h.roleWriteItem(r.Context(), cs, kind, namespace, scopeFor(kind), obj, ru, written)
	writeJSON(w, code, types.RoleWriteResponse{Item: item, Warning: warning})
}

// updateRole updates a role as the caller. The request rules replace the rules
// on the fetched object, which keeps its labels, annotations, aggregationRule
// and everything else. A missing resourceVersion is a bad request. A ClusterRole
// whose rules are filled by the control plane (aggregationRule) rejects any edit
// of its rules but keeps the object writable for other fields.
func (h *RolesHandler) updateRole(w http.ResponseWriter, r *http.Request, kind, namespace, name string) {
	cs := h.impersonated(r)
	existing, err := h.fetchRole(r.Context(), cs, kind, namespace, name)
	if err != nil {
		writeK8sError(w, "Failed to update role", err)
		return
	}
	if refuseSystemRole(w, kind, name, existing.GetLabels()) {
		return
	}
	var req types.RoleRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "InvalidRequest", "invalid role payload: "+err.Error())
		return
	}
	if req.ResourceVersion == "" {
		writeError(w, http.StatusBadRequest, "InvalidRequest", "a resourceVersion is required to update a role")
		return
	}
	// For an aggregated ClusterRole the sent rules are not written at all; an
	// edit is only refused when they differ from what the control plane filled.
	aggregated := false
	if kind == "ClusterRole" {
		if cr, ok := existing.(*rbacv1.ClusterRole); ok && cr.AggregationRule != nil {
			if !reflect.DeepEqual(cr.Rules, req.Rules) {
				writeError(w, http.StatusBadRequest, "InvalidRequest", "this ClusterRole aggregates rules from the control plane; its rules cannot be edited")
				return
			}
			aggregated = true
		}
	}
	ru := h.userLists(r, usedByNamespace(r, kind, namespace))

	var (
		obj  metav1.Object
		code int
	)
	switch kind {
	case "Role":
		role := existing.(*rbacv1.Role)
		role.Rules = req.Rules
		role.ResourceVersion = req.ResourceVersion
		obj, err = cs.RbacV1().Roles(namespace).Update(r.Context(), role, metav1.UpdateOptions{})
		code = http.StatusOK
	case "ClusterRole":
		cr := existing.(*rbacv1.ClusterRole)
		if !aggregated {
			cr.Rules = req.Rules
		}
		cr.ResourceVersion = req.ResourceVersion
		obj, err = cs.RbacV1().ClusterRoles().Update(r.Context(), cr, metav1.UpdateOptions{})
		code = http.StatusOK
	}
	if err != nil {
		writeK8sError(w, "Failed to update role", err)
		return
	}

	var warning string
	var written *bool
	if req.AvailableForAccess != nil {
		want := *req.AvailableForAccess
		if err := h.applyAvailable(r.Context(), cs, kind, namespace, name, want); err != nil {
			warning = "the role was saved, but making it available for access failed: " + err.Error()
		} else {
			written = &want
		}
	}
	item := h.roleWriteItem(r.Context(), cs, kind, namespace, scopeFor(kind), obj, ru, written)
	writeJSON(w, code, types.RoleWriteResponse{Item: item, Warning: warning})
}

// deleteRole deletes a role as the caller, removing its release first. System
// roles are read-only. A foreign object at a grant name is not our release, so
// it is left alone and does not block the deletion.
func (h *RolesHandler) deleteRole(w http.ResponseWriter, r *http.Request, kind, namespace, name string) {
	cs := h.impersonated(r)
	existing, err := h.fetchRole(r.Context(), cs, kind, namespace, name)
	if err != nil {
		writeK8sError(w, "Failed to delete role", err)
		return
	}
	if refuseSystemRole(w, kind, name, existing.GetLabels()) {
		return
	}
	// Remove the release first so the role never stays available without the
	// role itself. requireOurs=false: a foreign object at the grant name is not
	// our release and must not block deleting the role.
	if err := h.removeGrant(r.Context(), cs, kind, namespace, name, false); err != nil {
		writeK8sError(w, "Failed to remove the release for the role", err)
		return
	}
	if kind == "Role" {
		err = cs.RbacV1().Roles(namespace).Delete(r.Context(), name, metav1.DeleteOptions{})
	} else {
		err = cs.RbacV1().ClusterRoles().Delete(r.Context(), name, metav1.DeleteOptions{})
	}
	if err != nil {
		writeK8sError(w, "Failed to delete role", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// fetchRole returns the existing Role or ClusterRole so callers can inspect its
// labels (for system-role detection) and mutate it in place.
func (h *RolesHandler) fetchRole(ctx context.Context, cs kubernetes.Interface, kind, namespace, name string) (metav1.Object, error) {
	if kind == "Role" {
		return cs.RbacV1().Roles(namespace).Get(ctx, name, metav1.GetOptions{})
	}
	return cs.RbacV1().ClusterRoles().Get(ctx, name, metav1.GetOptions{})
}

func policyRulesOf(obj metav1.Object) []rbacv1.PolicyRule {
	switch o := obj.(type) {
	case *rbacv1.Role:
		return o.Rules
	case *rbacv1.ClusterRole:
		return o.Rules
	}
	return nil
}

func scopeFor(kind string) string {
	if kind == "Role" {
		return "namespace"
	}
	return "cluster"
}

// refuseSystemRole answers 403 and returns true when the role is a Kubernetes
// system role (name prefix system: or the kubernetes.io/bootstrapping label)
// that the console keeps read-only.
func refuseSystemRole(w http.ResponseWriter, kind, name string, labels map[string]string) bool {
	if !isSystemRole(name, labels) {
		return false
	}
	writeError(w, http.StatusForbidden, "Forbidden", "role "+name+" is a system role and is read-only")
	return true
}

// setRoleAvailable toggles 'Available for Access' on a role. Making a role
// available creates the grant as the caller; Kubernetes refuses a grant the
// caller does not hold (escalation), which is surfaced as an error.
func (h *RolesHandler) setRoleAvailable(w http.ResponseWriter, r *http.Request, kind, namespace, name string) {
	var req types.SetRoleAvailableRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "InvalidRequest", "invalid payload: "+err.Error())
		return
	}
	cs := h.impersonated(r)
	display := name
	if namespace != "" {
		display = namespace + "/" + name
	}
	if h.controllerSAName == "" || h.controllerSANamespace == "" {
		writeError(w, http.StatusInternalServerError, "Misconfigured", "cannot make "+display+" available for access: "+errOperatorIdentity().Error())
		return
	}
	if req.Available {
		if err := h.ensureGrant(r.Context(), cs, kind, namespace, name); err != nil {
			writeK8sError(w, "Failed to make "+display+" available for access", err)
			return
		}
	} else {
		if err := h.removeGrant(r.Context(), cs, kind, namespace, name, true); err != nil {
			writeK8sError(w, "Failed to make "+display+" unavailable for access", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, types.SetRoleAvailableRequest{Available: req.Available})
}

// The following exported methods wire the handler to the chi routes.
func (h *RolesHandler) GetRole(w http.ResponseWriter, r *http.Request) {
	h.getRole(w, r, "Role", chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
}

func (h *RolesHandler) GetClusterRole(w http.ResponseWriter, r *http.Request) {
	h.getRole(w, r, "ClusterRole", "", chi.URLParam(r, "name"))
}

func (h *RolesHandler) CreateRole(w http.ResponseWriter, r *http.Request) {
	h.createRole(w, r, "Role", chi.URLParam(r, "namespace"))
}

func (h *RolesHandler) CreateClusterRole(w http.ResponseWriter, r *http.Request) {
	h.createRole(w, r, "ClusterRole", "")
}

func (h *RolesHandler) UpdateRole(w http.ResponseWriter, r *http.Request) {
	h.updateRole(w, r, "Role", chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
}

func (h *RolesHandler) UpdateClusterRole(w http.ResponseWriter, r *http.Request) {
	h.updateRole(w, r, "ClusterRole", "", chi.URLParam(r, "name"))
}

func (h *RolesHandler) DeleteRole(w http.ResponseWriter, r *http.Request) {
	h.deleteRole(w, r, "Role", chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
}

func (h *RolesHandler) DeleteClusterRole(w http.ResponseWriter, r *http.Request) {
	h.deleteRole(w, r, "ClusterRole", "", chi.URLParam(r, "name"))
}

func (h *RolesHandler) SetRoleAvailable(w http.ResponseWriter, r *http.Request) {
	h.setRoleAvailable(w, r, "Role", chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
}

func (h *RolesHandler) SetClusterRoleAvailable(w http.ResponseWriter, r *http.Request) {
	h.setRoleAvailable(w, r, "ClusterRole", "", chi.URLParam(r, "name"))
}
