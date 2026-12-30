// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	authzv1 "k8s.io/api/authorization/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// AccessFinalizer cleans up access bindings that live outside the namespace of
// their owner and therefore cannot use owner references.
const AccessFinalizer = "kubeadp.io/access"

const (
	accessManagedLabel   = "app.kubernetes.io/managed-by"
	accessManagedByValue = "kubeadp-operator"

	accessOwnerKindLabel      = "kubeadp.io/access-owner-kind"
	accessOwnerNamespaceLabel = "kubeadp.io/access-owner-namespace"
	accessOwnerNameLabel      = "kubeadp.io/access-owner-name"
	accessOwnerUIDLabel       = "kubeadp.io/access-owner-uid"

	accessRoleBindingPrefix = "kubeadp-ar-"
	accessRuleBindingPrefix = "kubeadp-al-"
	accessRulesPrefix       = "kubeadp-ao-"
)

// AccessConfig controls what the operator is allowed to grant.
type AccessConfig struct {
	// GrantAny permits binding any Role/ClusterRole and owning any rule. When
	// false only the roles the operator holds the bind right on may be bound and
	// no own rules may be declared.
	GrantAny bool
	// GrantableRoles is the allow-list passed to the controller ClusterRole so
	// the operator holds the bind right on those roles (the installation may
	// release roles this way). With a GrantClient set, the runtime gate is a
	// SelfSubjectAccessReview (verb bind) on exactly the role; without one the
	// list is compared directly (used by unit tests).
	GrantableRoles []string
	// GrantClient, when set, answers grantableRole with a SelfSubjectAccessReview
	// (verb bind on exactly the role) asked of the API server, cached briefly.
	// The API server is then the single truth for what the operator may bind: a
	// role released here or by the installation both answer allowed, and a role
	// that stops being released is refused for new runs.
	GrantClient client.Client
	// grantCache short-circuits the reviews.
	grantCache *accessGrantCache
}

// AccessGrantCacheTTL is how long a SelfSubjectAccessReview result is trusted.
const AccessGrantCacheTTL = 30 * time.Second

// accessGrantCache is a short-lived cache of SelfSubjectAccessReview results.
type accessGrantCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	entries map[string]accessGrantEntry
}

type accessGrantEntry struct {
	allowed bool
	at      time.Time
}

func newAccessGrantCache(ttl time.Duration) *accessGrantCache {
	return &accessGrantCache{ttl: ttl, entries: make(map[string]accessGrantEntry)}
}

func (c *accessGrantCache) get(key string) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok {
		return false, false
	}
	if time.Since(e.at) > c.ttl {
		delete(c.entries, key)
		return false, false
	}
	return e.allowed, true
}

func (c *accessGrantCache) set(key string, allowed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = accessGrantEntry{allowed: allowed, at: time.Now()}
}

// NewAccessConfig builds an AccessConfig whose grants are answered by the API
// server with a SelfSubjectAccessReview, so the Helm values stay as rights in
// the controller ClusterRole and the review is the single truth at runtime.
func NewAccessConfig(grantAny bool, grantableRoles []string, grantClient client.Client) AccessConfig {
	return AccessConfig{
		GrantAny:       grantAny,
		GrantableRoles: grantableRoles,
		GrantClient:    grantClient,
		grantCache:     newAccessGrantCache(AccessGrantCacheTTL),
	}
}

// grantableRole reports whether the operator may bind the given role. A refused
// role is (false, nil). A review failure is an error: the run is kept Pending so
// an existing binding is not pruned while the truth is unknown.
func (c AccessConfig) grantableRole(ctx context.Context, kind kubeadpv1alpha1.AccessRoleKind, namespace, name string) (bool, error) {
	if c.GrantAny {
		return true, nil
	}
	if c.GrantClient != nil {
		return c.grantBySSAR(ctx, kind, namespace, name)
	}
	for _, entry := range c.GrantableRoles {
		if kind == kubeadpv1alpha1.AccessRoleKindClusterRole {
			if !strings.Contains(entry, "/") && entry == name {
				return true, nil
			}
		} else if kind == kubeadpv1alpha1.AccessRoleKindRole {
			if namespace != "" && entry == namespace+"/"+name {
				return true, nil
			}
		}
	}
	return false, nil
}

// grantBySSAR asks the API server, as the operator, whether it may bind the role
// (verb bind on exactly this role). A SelfSubjectAccessReview needs no
// additional RBAC: any authenticated identity may ask about itself. Only a "yes"
// is cached; a "no" is asked again so a user who has just released the role does
// not wait out the cache.
func (c AccessConfig) grantBySSAR(ctx context.Context, kind kubeadpv1alpha1.AccessRoleKind, namespace, name string) (bool, error) {
	key := string(kind) + "/" + namespace + "/" + name
	if c.grantCache != nil {
		if v, ok := c.grantCache.get(key); ok {
			return v, nil
		}
	}
	sar := &authzv1.SelfSubjectAccessReview{
		Spec: authzv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace: namespace,
				Verb:      "bind",
				Group:     rbacv1.GroupName,
				Resource:  accessKindResource(kind),
				Name:      name,
			},
		},
	}
	if err := c.GrantClient.Create(ctx, sar); err != nil {
		return false, err
	}
	if sar.Status.Allowed && c.grantCache != nil {
		c.grantCache.set(key, true)
	}
	return sar.Status.Allowed, nil
}

// accessKindResource returns the Kubernetes resource name for an access role
// kind.
func accessKindResource(kind kubeadpv1alpha1.AccessRoleKind) string {
	if kind == kubeadpv1alpha1.AccessRoleKindClusterRole {
		return "clusterroles"
	}
	return "roles"
}

// grantableRules reports whether the operator may own access rules.
func (c AccessConfig) grantableRules() bool {
	return c.GrantAny
}

// foreignObjectError indicates an existing RBAC object at the deterministic
// target name is not owned by the requesting object.
type foreignObjectError struct {
	kind      string
	namespace string
	name      string
}

func (e *foreignObjectError) Error() string {
	if e.namespace != "" {
		return fmt.Sprintf("existing %s %s/%s is not owned by this object", e.kind, e.namespace, e.name)
	}
	return fmt.Sprintf("existing %s %s is not owned by this object", e.kind, e.name)
}

func isForeignObjectError(err error) bool {
	var fe *foreignObjectError
	return errors.As(err, &fe)
}

// ownerKindString returns a stable, lowercase DNS-safe kind token for owner.
func ownerKindString(owner client.Object) string {
	switch owner.(type) {
	case *kubeadpv1alpha1.Agent:
		return "agent"
	case *kubeadpv1alpha1.AgentSession:
		return "agentsession"
	case *kubeadpv1alpha1.Job:
		return "job"
	default:
		gvk := owner.GetObjectKind().GroupVersionKind()
		if gvk.Kind != "" {
			return strings.ToLower(gvk.Kind)
		}
		return "object"
	}
}

// accessOwnerLabels returns the label set identifying owner on created RBAC
// objects. Only kind and UID are stored as labels so owner names longer than
// 63 characters never break Kubernetes label validation.
func accessOwnerLabels(owner client.Object) map[string]string {
	return map[string]string{
		accessManagedLabel:   accessManagedByValue,
		accessOwnerKindLabel: ownerKindString(owner),
		accessOwnerUIDLabel:  string(owner.GetUID()),
	}
}

// accessOwnerAnnotations returns the human-readable owner namespace and name
// annotations stored on created RBAC objects.
func accessOwnerAnnotations(owner client.Object) map[string]string {
	return map[string]string{
		accessOwnerNamespaceLabel: owner.GetNamespace(),
		accessOwnerNameLabel:      owner.GetName(),
	}
}

// accessOwnerMatchLabels returns the label selector matching all objects owned
// by owner.
func accessOwnerMatchLabels(owner client.Object) client.MatchingLabels {
	return client.MatchingLabels(accessOwnerLabels(owner))
}

// isOwnedBy reports whether labels belong to owner.
func isOwnedBy(labels map[string]string, owner client.Object) bool {
	if labels == nil {
		return false
	}
	if labels[accessManagedLabel] != accessManagedByValue {
		return false
	}
	if labels[accessOwnerKindLabel] != ownerKindString(owner) {
		return false
	}
	if owner.GetUID() == "" || labels[accessOwnerUIDLabel] != string(owner.GetUID()) {
		return false
	}
	return true
}

// shortHash returns the first 12 hex characters of the SHA-256 of s.
func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

// accessRoleHash computes a content-based hash for an AccessRole so reordering
// does not rename or churn bindings.
func accessRoleHash(role kubeadpv1alpha1.AccessRole) string {
	return shortHash(string(role.Kind) + "\x00" + role.Namespace + "\x00" + role.Name)
}

// accessRuleHash computes a content-based hash for an AccessRule so reordering
// does not rename or churn owned roles or bindings.
func accessRuleHash(rule kubeadpv1alpha1.AccessRule) string {
	sorted := func(in []string) []string {
		if len(in) == 0 {
			return nil
		}
		out := append([]string(nil), in...)
		sort.Strings(out)
		return out
	}
	canonical := struct {
		Namespace     string   `json:"namespace"`
		APIGroups     []string `json:"apiGroups"`
		Resources     []string `json:"resources"`
		ResourceNames []string `json:"resourceNames"`
		Verbs         []string `json:"verbs"`
	}{
		Namespace:     rule.Namespace,
		APIGroups:     sorted(rule.APIGroups),
		Resources:     sorted(rule.Resources),
		ResourceNames: sorted(rule.ResourceNames),
		Verbs:         sorted(rule.Verbs),
	}
	b, _ := json.Marshal(canonical)
	return shortHash(string(b))
}

// refusedOwnRuleReason explains how a refused own rule can be granted. The
// safe way comes first: a Role or ClusterRole with that rule, allowed in
// controller.access.grantableRoles and named in access.roles. grantAny is the
// second way, with the warning that it makes the operator as powerful as a
// cluster administrator. The rule is named by its content (verbs, resources,
// namespace) because the generated role name says nothing to the user.
func refusedOwnRuleReason(rule kubeadpv1alpha1.AccessRule) string {
	what := strings.Join(rule.Verbs, ", ") + " " + strings.Join(rule.Resources, ", ")
	roleKind := "a ClusterRole"
	grantable := "its plain name for a ClusterRole"
	if rule.Namespace != "" {
		what += " in namespace " + rule.Namespace
		roleKind = "a Role in that namespace or a ClusterRole"
		grantable = fmt.Sprintf("\"%s/<name>\" for a Role, or its plain name for a ClusterRole", rule.Namespace)
	} else {
		what += " cluster-wide"
	}
	return fmt.Sprintf("own access rule (%s) is not grantable by the operator; to grant it, create %s with that rule, allow the role in controller.access.grantableRoles (%s) and name it in access.roles of the run; as a second way set controller.access.grantAny: true in the Helm values (it makes the operator as powerful as a cluster administrator)", what, roleKind, grantable)
}

// boundedAccessName constructs a deterministic, collision-resistant Kubernetes
// object name (<= 63 chars) incorporating owner kind, namespace, name, and a
// content hash.
func boundedAccessName(prefix string, owner client.Object, contentHash string) string {
	kind := ownerKindString(owner)
	ns := owner.GetNamespace()
	name := owner.GetName()
	ownerHash := shortHash(kind + "\x00" + ns + "\x00" + name)
	// Keep readable prefix + short owner name + ownerHash + contentHash within 63 chars.
	suffix := "-" + ownerHash + "-" + contentHash
	maxStem := 63 - len(prefix) - len(suffix)
	stem := strings.Trim(kind+"-"+name, "-")
	if len(stem) > maxStem {
		if maxStem > 0 {
			stem = strings.TrimRight(stem[:maxStem], "-")
		} else {
			stem = ""
		}
	}
	if stem == "" {
		return prefix + strings.TrimPrefix(suffix, "-")
	}
	return prefix + stem + suffix
}

type accessObjectKey struct {
	kind      string // "RoleBinding", "ClusterRoleBinding", "Role", "ClusterRole"
	namespace string
	name      string
}

// desiredRoleBindingKey returns the expected object key for an AccessRole.
func desiredRoleBindingKey(owner client.Object, ownerNS string, role kubeadpv1alpha1.AccessRole) accessObjectKey {
	bindingName := boundedAccessName(accessRoleBindingPrefix, owner, accessRoleHash(role))
	if role.Kind == kubeadpv1alpha1.AccessRoleKindRole {
		ns := role.Namespace
		if ns == "" {
			ns = ownerNS
		}
		return accessObjectKey{kind: "RoleBinding", namespace: ns, name: bindingName}
	}
	if role.Namespace != "" {
		return accessObjectKey{kind: "RoleBinding", namespace: role.Namespace, name: bindingName}
	}
	return accessObjectKey{kind: "ClusterRoleBinding", name: bindingName}
}

// desiredRuleKeys returns the expected role and binding object keys for an AccessRule.
func desiredRuleKeys(owner client.Object, rule kubeadpv1alpha1.AccessRule) []accessObjectKey {
	h := accessRuleHash(rule)
	roleName := boundedAccessName(accessRulesPrefix, owner, h)
	bindingName := boundedAccessName(accessRuleBindingPrefix, owner, h)
	if rule.Namespace != "" {
		return []accessObjectKey{
			{kind: "Role", namespace: rule.Namespace, name: roleName},
			{kind: "RoleBinding", namespace: rule.Namespace, name: bindingName},
		}
	}
	return []accessObjectKey{
		{kind: "ClusterRole", name: roleName},
		{kind: "ClusterRoleBinding", name: bindingName},
	}
}

// reconcileAccess ensures the per-run ServiceAccount exists (when access is
// requested), reconciles every requested role binding and own rule using
// content-based names and owner labels, and revokes any previously managed
// RBAC object belonging to owner that is no longer declared. Transient errors
// keep the entry's keys in desired so a brief API error never revokes rights.
func reconcileAccess(ctx context.Context, c client.Client, scheme *runtime.Scheme, policy AccessConfig, owner client.Object, spec *kubeadpv1alpha1.AccessSpec, saName string) (*kubeadpv1alpha1.AccessStatus, error) {
	status := &kubeadpv1alpha1.AccessStatus{ServiceAccountName: saName}
	desired := make(map[accessObjectKey]struct{})

	ownerNS := owner.GetNamespace()
	hasAccess := spec != nil && spec.HasAccess()

	if hasAccess {
		if err := reconcileOwnedServiceAccount(ctx, c, scheme, owner, saName); err != nil {
			return status, err
		}
	}

	var bindings []kubeadpv1alpha1.AccessBinding

	if spec != nil {
		for _, role := range spec.Roles {
			binding := kubeadpv1alpha1.AccessBinding{
				Kind:      role.Kind,
				Name:      role.Name,
				Namespace: role.Namespace,
			}
			targetNS := role.Namespace
			if role.Kind == kubeadpv1alpha1.AccessRoleKindRole && targetNS == "" {
				targetNS = ownerNS
				binding.Namespace = targetNS
			}
			key := desiredRoleBindingKey(owner, ownerNS, role)
			granted, gerr := policy.grantableRole(ctx, role.Kind, targetNS, role.Name)
			if gerr != nil {
				// The review could not be answered. Keep any existing binding
				// (reserve the key so prune does not remove it) and retry.
				desired[key] = struct{}{}
				binding.State = kubeadpv1alpha1.AccessBindingPending
				binding.Reason = gerr.Error()
				bindings = append(bindings, binding)
				continue
			}
			if !granted {
				bound, berr := hasRoleBinding(ctx, c, owner, role, saName)
				if berr != nil {
					// Could not tell whether the run is already bound. Keep any
					// existing binding (reserve the key) and report Pending.
					desired[key] = struct{}{}
					binding.State = kubeadpv1alpha1.AccessBindingPending
					binding.Reason = berr.Error()
				} else if bound {
					// Already bound for this run: it keeps the right until the
					// run ends, so the last thing reported is why.
					desired[key] = struct{}{}
					binding.State = kubeadpv1alpha1.AccessBindingGranted
					binding.Reason = "Role is no longer available for access"
				} else {
					binding.State = kubeadpv1alpha1.AccessBindingRefused
					binding.Reason = "Role is not available for access: make it available for access on the Roles page"
				}
				bindings = append(bindings, binding)
				continue
			}
			// Reserve the key before calling the API so transient errors keep
			// existing rights intact during prune.
			desired[key] = struct{}{}
			if _, err := reconcileRoleBinding(ctx, c, scheme, owner, ownerNS, saName, role); err != nil {
				if apierrors.IsNotFound(err) {
					delete(desired, key)
					binding.State = kubeadpv1alpha1.AccessBindingRefused
					binding.Reason = fmt.Sprintf("%s %q not found", role.Kind, role.Name)
				} else if isForeignObjectError(err) {
					delete(desired, key)
					binding.State = kubeadpv1alpha1.AccessBindingRefused
					binding.Reason = err.Error()
				} else {
					binding.State = kubeadpv1alpha1.AccessBindingPending
					binding.Reason = err.Error()
				}
				bindings = append(bindings, binding)
				continue
			}
			binding.State = kubeadpv1alpha1.AccessBindingGranted
			bindings = append(bindings, binding)
		}

		for _, rule := range spec.Rules {
			h := accessRuleHash(rule)
			roleName := boundedAccessName(accessRulesPrefix, owner, h)
			binding := kubeadpv1alpha1.AccessBinding{
				Kind:      kubeadpv1alpha1.AccessRoleKindRole,
				Name:      roleName,
				Namespace: rule.Namespace,
			}
			if rule.Namespace == "" {
				binding.Kind = kubeadpv1alpha1.AccessRoleKindClusterRole
			}
			if !policy.grantableRules() {
				binding.State = kubeadpv1alpha1.AccessBindingRefused
				binding.Reason = refusedOwnRuleReason(rule)
				bindings = append(bindings, binding)
				continue
			}
			// Reserve both role and binding keys before API calls so a failing
			// binding update never prunes the role (or vice versa).
			keys := desiredRuleKeys(owner, rule)
			for _, k := range keys {
				desired[k] = struct{}{}
			}
			if _, err := reconcileRule(ctx, c, scheme, owner, ownerNS, saName, rule); err != nil {
				if isForeignObjectError(err) {
					for _, k := range keys {
						delete(desired, k)
					}
					binding.State = kubeadpv1alpha1.AccessBindingRefused
					binding.Reason = err.Error()
				} else {
					binding.State = kubeadpv1alpha1.AccessBindingPending
					binding.Reason = err.Error()
				}
				bindings = append(bindings, binding)
				continue
			}
			binding.State = kubeadpv1alpha1.AccessBindingGranted
			bindings = append(bindings, binding)
		}
	}

	// The run may start jobs in its own Project only: the project-scope
	// admission policy asks for this right.
	var projectErr error
	if rule := projectUseRule(owner); hasAccess && rule != nil {
		for _, k := range desiredRuleKeys(owner, *rule) {
			desired[k] = struct{}{}
		}
		if _, err := reconcileRule(ctx, c, scheme, owner, ownerNS, saName, *rule); err != nil {
			projectErr = fmt.Errorf("grant use of the project: %w", err)
		}
	}

	// Revoke every managed object owned by this owner that is no longer desired.
	if err := pruneAccessObjects(ctx, c, owner, desired); err != nil {
		return status, err
	}

	status.Bindings = bindings
	return status, projectErr
}

// projectUseRule returns the right of a session or job to use its own Project,
// or nil for an owner that does not run in one Project. It is granted next to
// spec.access whatever the access policy allows, because the operator holds the
// verb itself.
func projectUseRule(owner client.Object) *kubeadpv1alpha1.AccessRule {
	var project string
	switch o := owner.(type) {
	case *kubeadpv1alpha1.AgentSession:
		project = o.Spec.Project
	case *kubeadpv1alpha1.Job:
		project = o.Spec.Project
	}
	if project == "" {
		return nil
	}
	return &kubeadpv1alpha1.AccessRule{
		Namespace:     owner.GetNamespace(),
		APIGroups:     []string{kubeadpv1alpha1.GroupVersion.Group},
		Resources:     []string{"projects"},
		ResourceNames: []string{project},
		Verbs:         []string{"use"},
	}
}

// hasRoleBinding reports whether the binding that grants this run's
// ServiceAccount the role already exists and belongs to this run. It is used to
// decide whether a refused role keeps its rights until the run ends (the binding
// exists and must not be pruned) or was never granted (report Refused).
//
// NotFound is (false, nil); any other error is (false, err) so the caller
// reports Pending and keeps the existing binding rather than pruning it on a
// transient API failure.
func hasRoleBinding(ctx context.Context, c client.Client, owner client.Object, role kubeadpv1alpha1.AccessRole, saName string) (bool, error) {
	name := boundedAccessName(accessRoleBindingPrefix, owner, accessRoleHash(role))
	ownerNS := owner.GetNamespace()

	var check func(roleRef *rbacv1.RoleRef, subjects []rbacv1.Subject, labels, annotations map[string]string) bool
	check = func(roleRef *rbacv1.RoleRef, subjects []rbacv1.Subject, labels, annotations map[string]string) bool {
		return bindingForRun(ownerNS, saName, role, roleRef, subjects, labels, annotations, owner)
	}

	if role.Kind == kubeadpv1alpha1.AccessRoleKindRole || role.Namespace != "" {
		ns := role.Namespace
		if ns == "" {
			ns = ownerNS
		}
		var rb rbacv1.RoleBinding
		err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &rb)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return check(&rb.RoleRef, rb.Subjects, rb.Labels, rb.Annotations), nil
	}

	var crb rbacv1.ClusterRoleBinding
	err := c.Get(ctx, types.NamespacedName{Name: name}, &crb)
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return check(&crb.RoleRef, crb.Subjects, crb.Labels, crb.Annotations), nil
}

// bindingForRun verifies a binding object at our grant name belongs to this run
// (the owner labels the prune uses), names this exact role and this run's
// ServiceAccount, so a short API failure or a foreign object can never be
// mistaken for this run's binding.
func bindingForRun(ownerNS, saName string, role kubeadpv1alpha1.AccessRole, roleRef *rbacv1.RoleRef, subjects []rbacv1.Subject, labels, annotations map[string]string, owner client.Object) bool {
	for k, v := range accessOwnerLabels(owner) {
		if labels[k] != v {
			return false
		}
	}
	for k, v := range accessOwnerAnnotations(owner) {
		if annotations[k] != v {
			return false
		}
	}
	wantKind := "ClusterRole"
	if role.Kind == kubeadpv1alpha1.AccessRoleKindRole {
		wantKind = "Role"
	}
	if roleRef == nil || roleRef.Kind != wantKind || roleRef.Name != role.Name {
		return false
	}
	if len(subjects) != 1 || subjects[0].Kind != "ServiceAccount" || subjects[0].Name != saName || subjects[0].Namespace != ownerNS {
		return false
	}
	return true
}

// reconcileRoleBinding binds the run's ServiceAccount to an existing Role or
// ClusterRole described by role, returning the object key of the binding.
func reconcileRoleBinding(ctx context.Context, c client.Client, scheme *runtime.Scheme, owner client.Object, ownerNS, saName string, role kubeadpv1alpha1.AccessRole) (accessObjectKey, error) {
	subject := rbacv1.Subject{
		Kind:      "ServiceAccount",
		Name:      saName,
		Namespace: ownerNS,
	}
	bindingName := boundedAccessName(accessRoleBindingPrefix, owner, accessRoleHash(role))
	labels := accessOwnerLabels(owner)
	annotations := accessOwnerAnnotations(owner)

	if role.Kind == kubeadpv1alpha1.AccessRoleKindRole {
		ns := role.Namespace
		if ns == "" {
			ns = ownerNS
		}
		var r rbacv1.Role
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: role.Name}, &r); err != nil {
			return accessObjectKey{}, err
		}
		rb := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: bindingName, Namespace: ns, Labels: labels, Annotations: annotations},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: role.Name},
			Subjects:   []rbacv1.Subject{subject},
		}
		if ns == ownerNS {
			if err := ctrl.SetControllerReference(owner, rb, scheme); err != nil {
				return accessObjectKey{}, err
			}
		}
		if err := createOrUpdateBinding(ctx, c, owner, rb); err != nil {
			return accessObjectKey{}, err
		}
		return accessObjectKey{kind: "RoleBinding", namespace: ns, name: bindingName}, nil
	}

	// ClusterRole.
	var cr rbacv1.ClusterRole
	if err := c.Get(ctx, types.NamespacedName{Name: role.Name}, &cr); err != nil {
		return accessObjectKey{}, err
	}
	if role.Namespace != "" {
		rb := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: bindingName, Namespace: role.Namespace, Labels: labels, Annotations: annotations},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role.Name},
			Subjects:   []rbacv1.Subject{subject},
		}
		if role.Namespace == ownerNS {
			if err := ctrl.SetControllerReference(owner, rb, scheme); err != nil {
				return accessObjectKey{}, err
			}
		}
		if err := createOrUpdateBinding(ctx, c, owner, rb); err != nil {
			return accessObjectKey{}, err
		}
		return accessObjectKey{kind: "RoleBinding", namespace: role.Namespace, name: bindingName}, nil
	}

	crb := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: bindingName, Labels: labels, Annotations: annotations},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role.Name},
		Subjects:   []rbacv1.Subject{subject},
	}
	if err := createOrUpdateBinding(ctx, c, owner, crb); err != nil {
		return accessObjectKey{}, err
	}
	return accessObjectKey{kind: "ClusterRoleBinding", name: bindingName}, nil
}

// reconcileRule creates (or updates) the Role/ClusterRole for an own rule and
// binds it to the run's ServiceAccount, returning the keys of both objects.
func reconcileRule(ctx context.Context, c client.Client, scheme *runtime.Scheme, owner client.Object, ownerNS, saName string, rule kubeadpv1alpha1.AccessRule) ([]accessObjectKey, error) {
	polRules := []rbacv1.PolicyRule{
		{APIGroups: rule.APIGroups, Resources: rule.Resources, ResourceNames: rule.ResourceNames, Verbs: rule.Verbs},
	}
	h := accessRuleHash(rule)
	roleName := boundedAccessName(accessRulesPrefix, owner, h)
	bindingName := boundedAccessName(accessRuleBindingPrefix, owner, h)
	subject := rbacv1.Subject{Kind: "ServiceAccount", Name: saName, Namespace: ownerNS}
	labels := accessOwnerLabels(owner)
	annotations := accessOwnerAnnotations(owner)

	if rule.Namespace != "" {
		role := &rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: roleName, Namespace: rule.Namespace, Labels: labels, Annotations: annotations},
			Rules:      polRules,
		}
		if rule.Namespace == ownerNS {
			if err := ctrl.SetControllerReference(owner, role, scheme); err != nil {
				return nil, err
			}
		}
		if err := createOrUpdateNamed(ctx, c, owner, role); err != nil {
			return nil, err
		}
		rb := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: bindingName, Namespace: rule.Namespace, Labels: labels, Annotations: annotations},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: roleName},
			Subjects:   []rbacv1.Subject{subject},
		}
		if rule.Namespace == ownerNS {
			if err := ctrl.SetControllerReference(owner, rb, scheme); err != nil {
				return nil, err
			}
		}
		if err := createOrUpdateBinding(ctx, c, owner, rb); err != nil {
			return nil, err
		}
		return []accessObjectKey{
			{kind: "Role", namespace: rule.Namespace, name: roleName},
			{kind: "RoleBinding", namespace: rule.Namespace, name: bindingName},
		}, nil
	}

	cr := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: roleName, Labels: labels, Annotations: annotations},
		Rules:      polRules,
	}
	if err := createOrUpdateNamed(ctx, c, owner, cr); err != nil {
		return nil, err
	}
	crb := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: bindingName, Labels: labels, Annotations: annotations},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: roleName},
		Subjects:   []rbacv1.Subject{subject},
	}
	if err := createOrUpdateBinding(ctx, c, owner, crb); err != nil {
		return nil, err
	}
	return []accessObjectKey{
		{kind: "ClusterRole", name: roleName},
		{kind: "ClusterRoleBinding", name: bindingName},
	}, nil
}

// createOrUpdateBinding creates a RoleBinding/ClusterRoleBinding or updates an
// existing one owned by owner. Foreign objects are never modified. Because
// roleRef is immutable in Kubernetes, a differing roleRef deletes and recreates
// the binding.
func createOrUpdateBinding(ctx context.Context, c client.Client, owner client.Object, obj client.Object) error {
	err := c.Create(ctx, obj)
	if err == nil {
		return nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return err
	}
	var existing client.Object
	var kind string
	switch obj.(type) {
	case *rbacv1.RoleBinding:
		existing = &rbacv1.RoleBinding{}
		kind = "RoleBinding"
	case *rbacv1.ClusterRoleBinding:
		existing = &rbacv1.ClusterRoleBinding{}
		kind = "ClusterRoleBinding"
	default:
		return fmt.Errorf("unsupported binding type %T", obj)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(obj), existing); err != nil {
		return err
	}
	if !isOwnedBy(existing.GetLabels(), owner) {
		return &foreignObjectError{kind: kind, namespace: existing.GetNamespace(), name: existing.GetName()}
	}

	switch e := existing.(type) {
	case *rbacv1.RoleBinding:
		o := obj.(*rbacv1.RoleBinding)
		if e.RoleRef != o.RoleRef {
			if err := c.Delete(ctx, e); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
			return c.Create(ctx, o)
		}
		if reflect.DeepEqual(e.Labels, o.Labels) &&
			reflect.DeepEqual(e.Annotations, o.Annotations) &&
			reflect.DeepEqual(e.Subjects, o.Subjects) &&
			reflect.DeepEqual(e.GetOwnerReferences(), o.GetOwnerReferences()) {
			return nil
		}
		e.Annotations = o.Annotations
		e.Labels = o.Labels
		e.Subjects = o.Subjects
	case *rbacv1.ClusterRoleBinding:
		o := obj.(*rbacv1.ClusterRoleBinding)
		if e.RoleRef != o.RoleRef {
			if err := c.Delete(ctx, e); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
			return c.Create(ctx, o)
		}
		if reflect.DeepEqual(e.Labels, o.Labels) &&
			reflect.DeepEqual(e.Annotations, o.Annotations) &&
			reflect.DeepEqual(e.Subjects, o.Subjects) &&
			reflect.DeepEqual(e.GetOwnerReferences(), o.GetOwnerReferences()) {
			return nil
		}
		e.Annotations = o.Annotations
		e.Labels = o.Labels
		e.Subjects = o.Subjects
	}
	existing.SetOwnerReferences(obj.GetOwnerReferences())
	return c.Update(ctx, existing)
}

// createOrUpdateNamed creates a Role/ClusterRole or updates an existing one
// owned by owner. Foreign objects are never modified.
func createOrUpdateNamed(ctx context.Context, c client.Client, owner client.Object, obj client.Object) error {
	err := c.Create(ctx, obj)
	if err == nil {
		return nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return err
	}
	var existing client.Object
	var kind string
	switch obj.(type) {
	case *rbacv1.Role:
		existing = &rbacv1.Role{}
		kind = "Role"
	case *rbacv1.ClusterRole:
		existing = &rbacv1.ClusterRole{}
		kind = "ClusterRole"
	default:
		return fmt.Errorf("unsupported role type %T", obj)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(obj), existing); err != nil {
		return err
	}
	if !isOwnedBy(existing.GetLabels(), owner) {
		return &foreignObjectError{kind: kind, namespace: existing.GetNamespace(), name: existing.GetName()}
	}
	switch e := existing.(type) {
	case *rbacv1.Role:
		o := obj.(*rbacv1.Role)
		if reflect.DeepEqual(e.Labels, o.Labels) &&
			reflect.DeepEqual(e.Annotations, o.Annotations) &&
			reflect.DeepEqual(e.Rules, o.Rules) &&
			reflect.DeepEqual(e.GetOwnerReferences(), o.GetOwnerReferences()) {
			return nil
		}
		e.Annotations = o.Annotations
		e.Labels = o.Labels
		e.Rules = o.Rules
	case *rbacv1.ClusterRole:
		o := obj.(*rbacv1.ClusterRole)
		if reflect.DeepEqual(e.Labels, o.Labels) &&
			reflect.DeepEqual(e.Annotations, o.Annotations) &&
			reflect.DeepEqual(e.Rules, o.Rules) &&
			reflect.DeepEqual(e.GetOwnerReferences(), o.GetOwnerReferences()) {
			return nil
		}
		e.Annotations = o.Annotations
		e.Labels = o.Labels
		e.Rules = o.Rules
	}
	existing.SetOwnerReferences(obj.GetOwnerReferences())
	return c.Update(ctx, existing)
}

// pruneAccessObjects deletes every RBAC object carrying owner's labels that is
// not in keep.
func pruneAccessObjects(ctx context.Context, c client.Client, owner client.Object, keep map[accessObjectKey]struct{}) error {
	match := accessOwnerMatchLabels(owner)

	var crbs rbacv1.ClusterRoleBindingList
	if err := c.List(ctx, &crbs, match); err != nil {
		return err
	}
	for i := range crbs.Items {
		item := &crbs.Items[i]
		key := accessObjectKey{kind: "ClusterRoleBinding", name: item.Name}
		if _, ok := keep[key]; ok {
			continue
		}
		if err := c.Delete(ctx, item); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}

	var rbs rbacv1.RoleBindingList
	if err := c.List(ctx, &rbs, match); err != nil {
		return err
	}
	for i := range rbs.Items {
		item := &rbs.Items[i]
		key := accessObjectKey{kind: "RoleBinding", namespace: item.Namespace, name: item.Name}
		if _, ok := keep[key]; ok {
			continue
		}
		if err := c.Delete(ctx, item); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}

	var crs rbacv1.ClusterRoleList
	if err := c.List(ctx, &crs, match); err != nil {
		return err
	}
	for i := range crs.Items {
		item := &crs.Items[i]
		key := accessObjectKey{kind: "ClusterRole", name: item.Name}
		if _, ok := keep[key]; ok {
			continue
		}
		if err := c.Delete(ctx, item); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}

	var rs rbacv1.RoleList
	if err := c.List(ctx, &rs, match); err != nil {
		return err
	}
	for i := range rs.Items {
		item := &rs.Items[i]
		key := accessObjectKey{kind: "Role", namespace: item.Namespace, name: item.Name}
		if _, ok := keep[key]; ok {
			continue
		}
		if err := c.Delete(ctx, item); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

// AccessGrantedCondition builds the AccessGranted condition from a status.
func AccessGrantedCondition(status *kubeadpv1alpha1.AccessStatus, observedGeneration int64) metav1.Condition {
	cond := metav1.Condition{
		Type:               kubeadpv1alpha1.AccessGranted,
		ObservedGeneration: observedGeneration,
	}
	if status == nil || len(status.Bindings) == 0 {
		cond.Status = metav1.ConditionTrue
		cond.Reason = "NoAccess"
		cond.Message = "No access requested"
		return cond
	}
	refused := 0
	pending := 0
	for _, b := range status.Bindings {
		switch b.State {
		case kubeadpv1alpha1.AccessBindingRefused:
			refused++
		case kubeadpv1alpha1.AccessBindingPending:
			pending++
		}
	}
	if refused > 0 {
		cond.Status = metav1.ConditionFalse
		cond.Reason = "AccessRefused"
		cond.Message = fmt.Sprintf("%d of %d access entries refused", refused, len(status.Bindings))
		return cond
	}
	if pending > 0 {
		cond.Status = metav1.ConditionFalse
		cond.Reason = "AccessPending"
		cond.Message = fmt.Sprintf("%d of %d access entries pending", pending, len(status.Bindings))
		return cond
	}
	cond.Status = metav1.ConditionTrue
	cond.Reason = "Granted"
	cond.Message = "All access bindings granted"
	return cond
}

// firstRefusedAccessReason returns the reason of the first refused binding, or
// empty string if none are refused.
func firstRefusedAccessReason(status *kubeadpv1alpha1.AccessStatus) string {
	if status == nil {
		return ""
	}
	for _, b := range status.Bindings {
		if b.State == kubeadpv1alpha1.AccessBindingRefused {
			if b.Reason != "" {
				return b.Reason
			}
			return fmt.Sprintf("access entry %s/%s refused", b.Kind, b.Name)
		}
	}
	return ""
}

// reconcileAccessCleanup removes all access bindings and owned rules carrying
// owner's labels, regardless of what the current spec contains.
func reconcileAccessCleanup(ctx context.Context, c client.Client, owner client.Object, _ *kubeadpv1alpha1.AccessSpec) error {
	return pruneAccessObjects(ctx, c, owner, nil)
}

// accessEnabled reports whether the object declares any access needing
// reconciliation.
func accessEnabled(spec *kubeadpv1alpha1.AccessSpec) bool {
	return spec != nil && spec.HasAccess()
}

// accessSpecNeedsFinalizer reports whether the spec creates any binding or rule
// outside the owner's namespace (a cluster-wide ClusterRole binding/rule or a
// binding/rule in another namespace). Such objects cannot use owner references,
// so they need the access finalizer for cleanup.
func accessSpecNeedsFinalizer(spec *kubeadpv1alpha1.AccessSpec, ownerNS string) bool {
	if spec == nil {
		return false
	}
	for _, role := range spec.Roles {
		if role.Kind == kubeadpv1alpha1.AccessRoleKindClusterRole && role.Namespace == "" {
			return true
		}
		if role.Namespace != "" && role.Namespace != ownerNS {
			return true
		}
	}
	for _, rule := range spec.Rules {
		if rule.Namespace == "" || rule.Namespace != ownerNS {
			return true
		}
	}
	return false
}

// hasExistingAccessStatus reports whether status.access records any previously
// reconciled bindings.
func hasExistingAccessStatus(status *kubeadpv1alpha1.AccessStatus) bool {
	return status != nil && len(status.Bindings) > 0
}

// reconcileAgentAccessCleanup removes any RBAC bindings and owned roles left
// over from a pre-upgrade Agent spec.access (identified strictly by owner
// labels), drops the stale AccessGranted condition, and removes the access
// finalizer once nothing is left.
func (r *AgentReconciler) reconcileAgentAccessCleanup(ctx context.Context, agent *kubeadpv1alpha1.Agent) error {
	if err := reconcileAccessCleanup(ctx, r.Client, agent, nil); err != nil {
		return err
	}
	if controllerutil.ContainsFinalizer(agent, AccessFinalizer) {
		controllerutil.RemoveFinalizer(agent, AccessFinalizer)
		if err := r.Update(ctx, agent); err != nil {
			return err
		}
	}
	meta.RemoveStatusCondition(&agent.Status.Conditions, kubeadpv1alpha1.AccessGranted)
	return nil
}
