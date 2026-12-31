// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

func accessTestScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = rbacv1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	return scheme
}

func TestReconcileAccess_RolesWithinPolicy(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: false, GrantableRoles: []string{"agents/editor"}}

	ownerNS := "agents"
	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: ownerNS, UID: "job-uid-1"},
	}
	role := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "editor", Namespace: ownerNS},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}},
	}
	spec := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "editor", Namespace: ownerNS}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner, role).Build()
	ctx := context.Background()

	status, err := reconcileAccess(ctx, c, scheme, policy, owner, spec, a2a.JobSAName("job-1"))
	if err != nil {
		t.Fatalf("reconcileAccess: %v", err)
	}
	if len(status.Bindings) != 1 || status.Bindings[0].State != kubeadpv1alpha1.AccessBindingGranted {
		t.Fatalf("expected 1 granted binding, got %+v", status.Bindings)
	}
	if status.ServiceAccountName != a2a.JobSAName("job-1") {
		t.Fatalf("unexpected SA name %q", status.ServiceAccountName)
	}

	var sa corev1.ServiceAccount
	if err := c.Get(ctx, types.NamespacedName{Namespace: ownerNS, Name: a2a.JobSAName("job-1")}, &sa); err != nil {
		t.Fatalf("expected SA to exist: %v", err)
	}

	var rbs rbacv1.RoleBindingList
	if err := c.List(ctx, &rbs, client.InNamespace(ownerNS)); err != nil {
		t.Fatalf("list rolebindings: %v", err)
	}
	if len(rbs.Items) != 1 {
		t.Fatalf("expected 1 rolebinding, got %d", len(rbs.Items))
	}
	if !isOwnedBy(rbs.Items[0].Labels, owner) {
		t.Fatalf("expected owner labels on rolebinding, got %+v", rbs.Items[0].Labels)
	}
	if rbs.Items[0].RoleRef.Name != "editor" {
		t.Fatalf("expected roleRef editor, got %s", rbs.Items[0].RoleRef.Name)
	}
}

func TestReconcileAccess_GrantableRolesStrictMatching(t *testing.T) {
	policy := AccessConfig{
		GrantAny:       false,
		GrantableRoles: []string{"view", "team-a/editor"},
	}
	// ClusterRole matches plain name only.
	if g, _ := policy.grantableRole(context.Background(), kubeadpv1alpha1.AccessRoleKindClusterRole, "", "view"); !g {
		t.Fatalf("expected ClusterRole view to be grantable")
	}
	if g, _ := policy.grantableRole(context.Background(), kubeadpv1alpha1.AccessRoleKindClusterRole, "", "editor"); g {
		t.Fatalf("expected ClusterRole editor NOT to match team-a/editor")
	}
	// Role matches namespace/name only, never plain name.
	if g, _ := policy.grantableRole(context.Background(), kubeadpv1alpha1.AccessRoleKindRole, "team-a", "view"); g {
		t.Fatalf("expected Role team-a/view NOT to match plain ClusterRole entry view")
	}
	if g, _ := policy.grantableRole(context.Background(), kubeadpv1alpha1.AccessRoleKindRole, "team-a", "editor"); !g {
		t.Fatalf("expected Role team-a/editor to be grantable")
	}
	if g, _ := policy.grantableRole(context.Background(), kubeadpv1alpha1.AccessRoleKindRole, "team-b", "editor"); g {
		t.Fatalf("expected Role team-b/editor NOT to match team-a/editor")
	}
}

func TestReconcileAccess_RoleNotGrantable_Refused(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: false, GrantableRoles: []string{"agents/editor"}}

	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-2", Namespace: "agents", UID: "job-uid-2"},
	}
	existing := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-admin-ish", Namespace: "agents"},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: []string{"*"}}},
	}
	spec := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "cluster-admin-ish", Namespace: "agents"}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner, existing).Build()
	ctx := context.Background()

	status, err := reconcileAccess(ctx, c, scheme, policy, owner, spec, a2a.JobSAName("job-2"))
	if err != nil {
		t.Fatalf("reconcileAccess: %v", err)
	}
	if len(status.Bindings) != 1 || status.Bindings[0].State != kubeadpv1alpha1.AccessBindingRefused {
		t.Fatalf("expected refused binding, got %+v", status.Bindings)
	}
	cond := AccessGrantedCondition(status, owner.Generation)
	if cond.Status != metav1.ConditionFalse || cond.Reason != "AccessRefused" {
		t.Fatalf("expected AccessRefused condition, got %+v", cond)
	}
}

// errGetClient fails Get for one key and defers everything else to the real
// client, to simulate a transient API-server read failure.
type errGetClient struct {
	client.Client
	failKey types.NamespacedName
	err     error
}

func (e *errGetClient) Get(ctx context.Context, key types.NamespacedName, obj client.Object, opts ...client.GetOption) error {
	if key == e.failKey {
		return e.err
	}
	return e.Client.Get(ctx, key, obj, opts...)
}

// Watch lets errGetClient satisfy client.WithWatch, which the fake client
// builder returns; the reconciler never watches.
func (e *errGetClient) Watch(ctx context.Context, obj client.ObjectList, opts ...client.ListOption) (watch.Interface, error) {
	return nil, errors.New("watch is not used in this test")
}

func TestHasRoleBinding_States(t *testing.T) {
	scheme := accessTestScheme()
	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-9", Namespace: "agents", UID: "job-uid-9"},
	}
	role := kubeadpv1alpha1.AccessRole{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "editor", Namespace: "agents"}
	sa := a2a.JobSAName("job-9")
	name := boundedAccessName(accessRoleBindingPrefix, owner, accessRoleHash(role))
	key := types.NamespacedName{Namespace: "agents", Name: name}

	good := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "agents", Labels: accessOwnerLabels(owner), Annotations: accessOwnerAnnotations(owner)},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "editor"},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: sa, Namespace: "agents"}},
	}

	// A) No binding: not found is (false, nil).
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	got, err := hasRoleBinding(context.Background(), c, owner, role, sa)
	if err != nil || got {
		t.Fatalf("no binding: got (%v, %v), want (false, nil)", got, err)
	}

	// B) Our binding exists: (true, nil).
	c = fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(good).Build()
	got, err = hasRoleBinding(context.Background(), c, owner, role, sa)
	if err != nil || !got {
		t.Fatalf("our binding: got (%v, %v), want (true, nil)", got, err)
	}

	// C) A foreign object at the grant name (owned by someone else) is not this
	// run's binding: (false, nil), so it is not mistaken for a kept right.
	foreign := good.DeepCopy()
	foreign.Labels[accessOwnerUIDLabel] = "someone-else"
	c = fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(foreign).Build()
	got, err = hasRoleBinding(context.Background(), c, owner, role, sa)
	if err != nil || got {
		t.Fatalf("foreign binding: got (%v, %v), want (false, nil)", got, err)
	}

	// D) A transient read failure is returned, not swallowed into a "no".
	boom := errors.New("apiserver transient failure")
	c = &errGetClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(good).Build(), failKey: key, err: boom}
	got, err = hasRoleBinding(context.Background(), c, owner, role, sa)
	if err == nil || got {
		t.Fatalf("read error: got (%v, %v), want (false, <error>)", got, err)
	}
}

func TestReconcileAccess_BindingGetErrorKeepsPending(t *testing.T) {
	// A refused role whose binding could not be read must report Pending and
	// keep the binding, never Refused-and-pruned on a transient API failure.
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: false, GrantableRoles: []string{}}

	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-10", Namespace: "agents", UID: "job-uid-10"},
	}
	role := kubeadpv1alpha1.AccessRole{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "editor", Namespace: "agents"}
	sa := a2a.JobSAName("job-10")
	name := boundedAccessName(accessRoleBindingPrefix, owner, accessRoleHash(role))
	key := types.NamespacedName{Namespace: "agents", Name: name}
	binding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "agents", Labels: accessOwnerLabels(owner), Annotations: accessOwnerAnnotations(owner)},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "editor"},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: sa, Namespace: "agents"}},
	}
	spec := &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{role}}
	real := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner, binding).Build()
	c := &errGetClient{Client: real, failKey: key, err: errors.New("boom")}

	status, err := reconcileAccess(context.Background(), c, scheme, policy, owner, spec, sa)
	if err != nil {
		t.Fatalf("reconcileAccess: %v", err)
	}
	if len(status.Bindings) != 1 || status.Bindings[0].State != kubeadpv1alpha1.AccessBindingPending {
		t.Fatalf("expected a Pending binding, got %+v", status.Bindings)
	}
	// The binding must still exist after the reconcile (not pruned).
	var rb rbacv1.RoleBinding
	if err := real.Get(context.Background(), key, &rb); err != nil {
		t.Fatalf("binding should be kept on a read failure, got %v", err)
	}
}

func TestReconcileAccess_TwoNamespacesAndKindsNoCollision(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: true}
	ctx := context.Background()

	viewer := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "viewer"},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}},
	}
	agentA := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "same", Namespace: "ns-a", UID: "uid-agent-a"},
	}
	agentB := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "same", Namespace: "ns-b", UID: "uid-agent-b"},
	}
	jobA := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "same", Namespace: "ns-a", UID: "uid-job-a"},
	}
	spec := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindClusterRole, Name: "viewer"}},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(viewer, agentA, agentB, jobA).Build()

	for _, tc := range []struct {
		owner client.Object
		sa    string
	}{
		{agentA, a2a.AgentSAName("same")},
		{agentB, a2a.AgentSAName("same")},
		{jobA, a2a.JobSAName("same")},
	} {
		status, err := reconcileAccess(ctx, c, scheme, policy, tc.owner, spec, tc.sa)
		if err != nil {
			t.Fatalf("reconcileAccess(%s/%s): %v", tc.owner.GetNamespace(), tc.owner.GetName(), err)
		}
		if status.Bindings[0].State != kubeadpv1alpha1.AccessBindingGranted {
			t.Fatalf("expected granted, got %+v", status.Bindings[0])
		}
	}

	var crbs rbacv1.ClusterRoleBindingList
	if err := c.List(ctx, &crbs); err != nil {
		t.Fatalf("list crbs: %v", err)
	}
	if len(crbs.Items) != 3 {
		t.Fatalf("expected 3 distinct ClusterRoleBindings, got %d", len(crbs.Items))
	}

	// Cleaning up agentA must leave agentB and jobA intact.
	if err := reconcileAccessCleanup(ctx, c, agentA, spec); err != nil {
		t.Fatalf("cleanup agentA: %v", err)
	}
	if err := c.List(ctx, &crbs); err != nil {
		t.Fatalf("list crbs after cleanup: %v", err)
	}
	if len(crbs.Items) != 2 {
		t.Fatalf("expected 2 remaining ClusterRoleBindings, got %d", len(crbs.Items))
	}
}

func TestReconcileAccess_RevocationAndReordering(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: true}
	ctx := context.Background()

	owner := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-r", Namespace: "agents", UID: "uid-agent-r"},
	}
	roleA := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "role-a", Namespace: "agents"}}
	roleB := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "role-b", Namespace: "other-ns"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner, roleA, roleB).Build()

	spec1 := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{
			{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "role-a", Namespace: "agents"},
			{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "role-b", Namespace: "other-ns"},
		},
	}
	if _, err := reconcileAccess(ctx, c, scheme, policy, owner, spec1, a2a.AgentSAName("agent-r")); err != nil {
		t.Fatalf("reconcile spec1: %v", err)
	}

	// Capture names before reordering.
	var rbs1 rbacv1.RoleBindingList
	if err := c.List(ctx, &rbs1); err != nil {
		t.Fatalf("list rbs1: %v", err)
	}
	if len(rbs1.Items) != 2 {
		t.Fatalf("expected 2 bindings, got %d", len(rbs1.Items))
	}
	names1 := map[string]bool{}
	for _, rb := range rbs1.Items {
		names1[rb.Namespace+"/"+rb.Name] = true
	}

	// Reorder entries: names must stay identical.
	specReordered := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{spec1.Roles[1], spec1.Roles[0]},
	}
	if _, err := reconcileAccess(ctx, c, scheme, policy, owner, specReordered, a2a.AgentSAName("agent-r")); err != nil {
		t.Fatalf("reconcile reordered: %v", err)
	}
	var rbs2 rbacv1.RoleBindingList
	if err := c.List(ctx, &rbs2); err != nil {
		t.Fatalf("list rbs2: %v", err)
	}
	if len(rbs2.Items) != 2 {
		t.Fatalf("expected 2 bindings after reorder, got %d", len(rbs2.Items))
	}
	for _, rb := range rbs2.Items {
		if !names1[rb.Namespace+"/"+rb.Name] {
			t.Fatalf("reordering changed binding name to %s/%s", rb.Namespace, rb.Name)
		}
	}

	// Remove one entry: only role-a must remain.
	specOne := &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{spec1.Roles[0]}}
	if _, err := reconcileAccess(ctx, c, scheme, policy, owner, specOne, a2a.AgentSAName("agent-r")); err != nil {
		t.Fatalf("reconcile specOne: %v", err)
	}
	var rbs3 rbacv1.RoleBindingList
	if err := c.List(ctx, &rbs3); err != nil {
		t.Fatalf("list rbs3: %v", err)
	}
	if len(rbs3.Items) != 1 || rbs3.Items[0].RoleRef.Name != "role-a" {
		t.Fatalf("expected only role-a binding after removing role-b, got %+v", rbs3.Items)
	}

	// Remove whole access spec: zero bindings must remain.
	if _, err := reconcileAccess(ctx, c, scheme, policy, owner, nil, a2a.AgentSAName("agent-r")); err != nil {
		t.Fatalf("reconcile nil: %v", err)
	}
	var rbs4 rbacv1.RoleBindingList
	if err := c.List(ctx, &rbs4); err != nil {
		t.Fatalf("list rbs4: %v", err)
	}
	if len(rbs4.Items) != 0 {
		t.Fatalf("expected 0 bindings after clearing spec.access, got %d", len(rbs4.Items))
	}
}

func TestReconcileAccess_ForeignObjectRefusedAndUntouched(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: true}
	ctx := context.Background()

	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-f", Namespace: "agents", UID: "uid-job-f"},
	}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "editor", Namespace: "agents"}}
	accessRole := kubeadpv1alpha1.AccessRole{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "editor", Namespace: "agents"}
	targetName := boundedAccessName(accessRoleBindingPrefix, owner, accessRoleHash(accessRole))

	foreign := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      targetName,
			Namespace: "agents",
			Labels:    map[string]string{"owner": "someone-else"},
		},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "other"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner, role, foreign).Build()

	spec := &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{accessRole}}
	status, err := reconcileAccess(ctx, c, scheme, policy, owner, spec, a2a.JobSAName("job-f"))
	if err != nil {
		t.Fatalf("reconcileAccess: %v", err)
	}
	if len(status.Bindings) != 1 || status.Bindings[0].State != kubeadpv1alpha1.AccessBindingRefused {
		t.Fatalf("expected refused for foreign object, got %+v", status.Bindings)
	}

	var got rbacv1.RoleBinding
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents", Name: targetName}, &got); err != nil {
		t.Fatalf("foreign object should still exist: %v", err)
	}
	if got.RoleRef.Name != "other" {
		t.Fatalf("foreign object was modified: %+v", got.RoleRef)
	}
}

func TestCreateOrUpdateBinding_RecreatesOnRoleRefChange(t *testing.T) {
	scheme := accessTestScheme()
	ctx := context.Background()

	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-rr", Namespace: "agents", UID: "uid-job-rr"},
	}
	existing := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "b1", Namespace: "agents", Labels: accessOwnerLabels(owner)},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "old-role"},
	}
	desired := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "b1", Namespace: "agents", Labels: accessOwnerLabels(owner)},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "new-role"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner, existing).Build()

	if err := createOrUpdateBinding(ctx, c, owner, desired); err != nil {
		t.Fatalf("createOrUpdateBinding: %v", err)
	}
	var got rbacv1.RoleBinding
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents", Name: "b1"}, &got); err != nil {
		t.Fatalf("get binding: %v", err)
	}
	if got.RoleRef.Name != "new-role" {
		t.Fatalf("expected new-role after recreate, got %s", got.RoleRef.Name)
	}
}

func TestReconcileAccess_OwnRuleWithinGrantAny(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: true}

	owner := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-1", Namespace: "agents", UID: "agent-uid-1"},
	}
	spec := &kubeadpv1alpha1.AccessSpec{
		Rules: []kubeadpv1alpha1.AccessRule{
			{Namespace: "", APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}},
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner).Build()
	ctx := context.Background()

	status, err := reconcileAccess(ctx, c, scheme, policy, owner, spec, a2a.AgentSAName("agent-1"))
	if err != nil {
		t.Fatalf("reconcileAccess: %v", err)
	}
	if len(status.Bindings) != 1 || status.Bindings[0].State != kubeadpv1alpha1.AccessBindingGranted {
		t.Fatalf("expected granted rule, got %+v", status.Bindings)
	}
	var crs rbacv1.ClusterRoleList
	if err := c.List(ctx, &crs); err != nil {
		t.Fatalf("list clusterroles: %v", err)
	}
	if len(crs.Items) != 1 {
		t.Fatalf("expected 1 clusterrole, got %d", len(crs.Items))
	}
}

func TestReconcileAccess_OwnRulesRefusedWhenGrantAnyFalse(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: false, GrantableRoles: []string{"agents/editor"}}

	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-3", Namespace: "agents", UID: "job-uid-3"},
	}
	spec := &kubeadpv1alpha1.AccessSpec{
		Rules: []kubeadpv1alpha1.AccessRule{{Namespace: "agents", APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner).Build()
	ctx := context.Background()

	status, err := reconcileAccess(ctx, c, scheme, policy, owner, spec, a2a.JobSAName("job-3"))
	if err != nil {
		t.Fatalf("reconcileAccess: %v", err)
	}
	if len(status.Bindings) != 1 || status.Bindings[0].State != kubeadpv1alpha1.AccessBindingRefused {
		t.Fatalf("expected refused own-rule under grantAny=false, got %+v", status.Bindings)
	}
	reason := status.Bindings[0].Reason
	// The reason names the rule by its content, the safe way first (a Role or
	// ClusterRole allowed in grantableRoles and named in access.roles), and
	// grantAny only as the second way with its warning.
	if !strings.Contains(reason, "get pods in namespace agents") {
		t.Errorf("reason must name the rule by its content, got %q", reason)
	}
	if strings.Contains(reason, "kubeadp-ao-") {
		t.Errorf("reason must not name the generated role, got %q", reason)
	}
	if safe := strings.Index(reason, "grantableRoles"); safe < 0 || strings.Index(reason, "grantAny") < safe {
		t.Errorf("reason must name the safe way before grantAny, got %q", reason)
	}
	if !strings.Contains(reason, "\"agents/<name>\" for a Role") {
		t.Errorf("reason must show the grantableRoles entry for a Role, got %q", reason)
	}
	if !strings.Contains(reason, "access.roles") {
		t.Errorf("reason must name access.roles, got %q", reason)
	}
	if !strings.Contains(reason, "controller.access.grantAny") {
		t.Errorf("reason must name the second way (chart value), got %q", reason)
	}
	if !strings.Contains(reason, "as powerful as a cluster administrator") {
		t.Errorf("reason must warn about grantAny, got %q", reason)
	}
}

func TestReconcileAccess_OwnClusterRuleRefusedNamesRuleAndRemedy(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: false, GrantableRoles: []string{"agents/editor"}}

	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-4", Namespace: "agents", UID: "job-uid-4"},
	}
	spec := &kubeadpv1alpha1.AccessSpec{
		Rules: []kubeadpv1alpha1.AccessRule{{Namespace: "", APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner).Build()
	ctx := context.Background()

	status, err := reconcileAccess(ctx, c, scheme, policy, owner, spec, a2a.JobSAName("job-4"))
	if err != nil {
		t.Fatalf("reconcileAccess: %v", err)
	}
	if len(status.Bindings) != 1 || status.Bindings[0].State != kubeadpv1alpha1.AccessBindingRefused {
		t.Fatalf("expected refused own cluster-rule under grantAny=false, got %+v", status.Bindings)
	}
	reason := status.Bindings[0].Reason
	if !strings.Contains(reason, "get pods cluster-wide") {
		t.Errorf("reason must name the rule by its content, got %q", reason)
	}
	if strings.Contains(reason, "kubeadp-ao-") {
		t.Errorf("reason must not name the generated role, got %q", reason)
	}
	if safe := strings.Index(reason, "grantableRoles"); safe < 0 || strings.Index(reason, "grantAny") < safe {
		t.Errorf("reason must name the safe way before grantAny, got %q", reason)
	}
	if !strings.Contains(reason, "its plain name for a ClusterRole") {
		t.Errorf("reason must show the grantableRoles entry for a ClusterRole, got %q", reason)
	}
	if !strings.Contains(reason, "access.roles") {
		t.Errorf("reason must name access.roles, got %q", reason)
	}
	if !strings.Contains(reason, "controller.access.grantAny") {
		t.Errorf("reason must name the second way (chart value), got %q", reason)
	}
	if !strings.Contains(reason, "as powerful as a cluster administrator") {
		t.Errorf("reason must warn about grantAny, got %q", reason)
	}
}

func TestAccessGrantedCondition_PendingIsNotGranted(t *testing.T) {
	status := &kubeadpv1alpha1.AccessStatus{
		Bindings: []kubeadpv1alpha1.AccessBinding{
			{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "editor", Namespace: "agents", State: kubeadpv1alpha1.AccessBindingPending, Reason: "transient error"},
		},
	}
	cond := AccessGrantedCondition(status, 3)
	if cond.Status != metav1.ConditionFalse || cond.Reason != "AccessPending" {
		t.Fatalf("expected False/AccessPending, got %+v", cond)
	}
}

func TestJobReconciler_FinishedJobAndRefusedAccess(t *testing.T) {
	scheme := accessTestScheme()
	ctx := context.Background()

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "job-done",
			Namespace:  "agents",
			UID:        "uid-job-done",
			Finalizers: []string{AccessFinalizer},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			Access: &kubeadpv1alpha1.AccessSpec{
				Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindClusterRole, Name: "viewer"}},
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted,
			Access: &kubeadpv1alpha1.AccessStatus{
				Bindings: []kubeadpv1alpha1.AccessBinding{{Kind: kubeadpv1alpha1.AccessRoleKindClusterRole, Name: "viewer", State: kubeadpv1alpha1.AccessBindingGranted}},
			},
		},
	}
	crb := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "b-done", Labels: accessOwnerLabels(job)},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "viewer"},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(job).WithRuntimeObjects(job, crb).Build()
	r := &JobReconciler{Client: c, Scheme: scheme, AccessConfig: AccessConfig{GrantAny: true}}

	if err := r.cleanupFinishedJobAccess(ctx, job); err != nil {
		t.Fatalf("cleanupFinishedJobAccess: %v", err)
	}
	if controllerutil.ContainsFinalizer(job, AccessFinalizer) {
		t.Fatalf("expected AccessFinalizer to be removed after cleanup")
	}
	var crbs rbacv1.ClusterRoleBindingList
	if err := c.List(ctx, &crbs); err != nil {
		t.Fatalf("list crbs: %v", err)
	}
	if len(crbs.Items) != 0 {
		t.Fatalf("expected 0 crbs after finished job cleanup, got %d", len(crbs.Items))
	}

	// Refused access fails the job immediately.
	refusedJob := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "job-refused",
			Namespace:  "agents",
			UID:        "uid-job-refused",
			Finalizers: []string{AccessFinalizer},
		},
	}
	stored := refusedJob.DeepCopy()
	refusedAccess := &kubeadpv1alpha1.AccessStatus{Bindings: []kubeadpv1alpha1.AccessBinding{
		{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "viewer", State: kubeadpv1alpha1.AccessBindingGranted},
		{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "editor", State: kubeadpv1alpha1.AccessBindingRefused, Reason: "Role not grantable by the operator"},
	}}
	c2 := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(stored).WithRuntimeObjects(stored).Build()
	r2 := &JobReconciler{Client: c2, Scheme: scheme}
	if err := c2.Get(ctx, client.ObjectKeyFromObject(stored), refusedJob); err != nil {
		t.Fatal(err)
	}
	refusedJob.Status.Access = refusedAccess
	if _, err := r2.failJobForRefusedAccess(ctx, refusedJob, "Role not grantable by the operator"); err != nil {
		t.Fatalf("failJobForRefusedAccess: %v", err)
	}
	if refusedJob.Status.Phase != kubeadpv1alpha1.JobPhaseFailed {
		t.Fatalf("expected Failed phase, got %s", refusedJob.Status.Phase)
	}
	if controllerutil.ContainsFinalizer(refusedJob, AccessFinalizer) {
		t.Fatalf("expected AccessFinalizer removed on refused job")
	}

	// The refused entry and its reason stay after the cleanup of the finished job.
	if err := r2.cleanupFinishedJobAccess(ctx, refusedJob); err != nil {
		t.Fatalf("cleanupFinishedJobAccess: %v", err)
	}
	var got kubeadpv1alpha1.Job
	if err := c2.Get(ctx, client.ObjectKeyFromObject(refusedJob), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Access == nil || len(got.Status.Access.Bindings) != 1 || got.Status.Access.Bindings[0].Name != "editor" || got.Status.Access.Bindings[0].Reason == "" {
		t.Fatalf("expected only the refused entry with its reason, got %+v", got.Status.Access)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.AccessGranted)
	if cond == nil || cond.Reason != "AccessRefused" {
		t.Fatalf("expected condition AccessRefused to stay, got %+v", cond)
	}
}

// A right taken away from a running Job is gone at once, not when the Job ends.
func TestStartedJobFollowsItsAccess(t *testing.T) {
	scheme := accessTestScheme()
	ctx := context.Background()
	role := func(name string) kubeadpv1alpha1.AccessRole {
		return kubeadpv1alpha1.AccessRole{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: name, Namespace: "agents"}
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-run", Namespace: "agents", UID: "uid-job-run"},
		Spec:       kubeadpv1alpha1.JobSpec{Access: &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{role("viewer"), role("editor")}}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "abc123"},
	}
	objects := []runtime.Object{job}
	for _, name := range []string{"viewer", "editor"} {
		objects = append(objects, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "agents"}})
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(job).WithRuntimeObjects(objects...).Build()
	r := &JobReconciler{Client: c, Scheme: scheme, AccessConfig: AccessConfig{GrantAny: true}}

	apply := func(roles ...kubeadpv1alpha1.AccessRole) []string {
		t.Helper()
		current := &kubeadpv1alpha1.Job{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(job), current); err != nil {
			t.Fatal(err)
		}
		current.Spec.Access = &kubeadpv1alpha1.AccessSpec{Roles: roles}
		if err := c.Update(ctx, current); err != nil {
			t.Fatal(err)
		}
		if err := r.reconcileStartedJobAccess(ctx, current); err != nil {
			t.Fatalf("reconcileStartedJobAccess: %v", err)
		}
		stored := &kubeadpv1alpha1.Job{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(job), stored); err != nil {
			t.Fatal(err)
		}
		if stored.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
			t.Fatalf("phase = %s, want Running", stored.Status.Phase)
		}
		var reported int
		if stored.Status.Access != nil {
			reported = len(stored.Status.Access.Bindings)
		}
		if reported != len(roles) {
			t.Fatalf("status reports %d roles, want %d", reported, len(roles))
		}
		var bindings rbacv1.RoleBindingList
		if err := c.List(ctx, &bindings); err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, b := range bindings.Items {
			names = append(names, b.RoleRef.Name)
		}
		slices.Sort(names)
		return names
	}
	if got := apply(role("viewer"), role("editor")); !slices.Equal(got, []string{"editor", "viewer"}) {
		t.Fatalf("bindings = %v", got)
	}
	if got := apply(role("viewer")); !slices.Equal(got, []string{"viewer"}) {
		t.Fatalf("bindings after one role was removed = %v", got)
	}
	if got := apply(); len(got) != 0 {
		t.Fatalf("bindings after every role was removed = %v", got)
	}
}

type failOnceUpdateClient struct {
	client.Client
	failed bool
}

func (f *failOnceUpdateClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if !f.failed {
		f.failed = true
		return errors.New("simulated transient API error")
	}
	return f.Client.Update(ctx, obj, opts...)
}

func TestReconcileAccess_TransientUpdateErrorDoesNotPrune(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: true}
	ctx := context.Background()

	owner := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-retry", Namespace: "agents", UID: "uid-agent-retry"},
	}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "editor", Namespace: "agents"}}
	accessRole := kubeadpv1alpha1.AccessRole{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "editor", Namespace: "agents"}
	rule := kubeadpv1alpha1.AccessRule{Namespace: "agents", APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}
	spec := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{accessRole},
		Rules: []kubeadpv1alpha1.AccessRule{rule},
	}

	base := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner, role).Build()
	if _, err := reconcileAccess(ctx, base, scheme, policy, owner, spec, a2a.AgentSAName("agent-retry")); err != nil {
		t.Fatalf("initial reconcileAccess: %v", err)
	}

	// Mutate both existing binding and rule Role so the next reconcile issues Update calls.
	var rbs rbacv1.RoleBindingList
	if err := base.List(ctx, &rbs); err != nil {
		t.Fatalf("list rbs: %v", err)
	}
	if len(rbs.Items) != 2 {
		t.Fatalf("expected 2 rolebindings initially, got %d", len(rbs.Items))
	}
	for i := range rbs.Items {
		rbs.Items[i].Annotations = map[string]string{"drift": "true"}
		if err := base.Update(ctx, &rbs.Items[i]); err != nil {
			t.Fatalf("drift binding: %v", err)
		}
	}

	flaky := &failOnceUpdateClient{Client: base}
	status, err := reconcileAccess(ctx, flaky, scheme, policy, owner, spec, a2a.AgentSAName("agent-retry"))
	if err != nil {
		t.Fatalf("reconcileAccess with transient error: %v", err)
	}
	if !flaky.failed {
		t.Fatalf("expected Update error to have been injected")
	}
	sawPending := false
	for _, b := range status.Bindings {
		if b.State == kubeadpv1alpha1.AccessBindingPending {
			sawPending = true
		}
	}
	if !sawPending {
		t.Fatalf("expected at least one Pending binding, got %+v", status.Bindings)
	}
	if cond := AccessGrantedCondition(status, owner.Generation); cond.Status != metav1.ConditionFalse || cond.Reason != "AccessPending" {
		t.Fatalf("expected False/AccessPending condition, got %+v", cond)
	}

	// Neither binding nor owned Role may have been pruned.
	if err := base.List(ctx, &rbs); err != nil {
		t.Fatalf("list rbs after transient error: %v", err)
	}
	if len(rbs.Items) != 2 {
		t.Fatalf("expected 2 rolebindings preserved after transient error, got %d", len(rbs.Items))
	}
	var roles rbacv1.RoleList
	if err := base.List(ctx, &roles, client.MatchingLabels(accessOwnerLabels(owner))); err != nil {
		t.Fatalf("list owned roles: %v", err)
	}
	if len(roles.Items) != 1 {
		t.Fatalf("expected 1 owned role preserved after transient error, got %d", len(roles.Items))
	}
}

func TestReconcileAccess_LongOwnerName(t *testing.T) {
	scheme := accessTestScheme()
	policy := AccessConfig{GrantAny: true}
	ctx := context.Background()

	longName := strings.Repeat("a", 100)
	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: longName, Namespace: "agents", UID: "uid-long-owner"},
	}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "editor", Namespace: "agents"}}
	spec := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "editor", Namespace: "agents"}},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner, role).Build()
	status, err := reconcileAccess(ctx, c, scheme, policy, owner, spec, a2a.JobSAName(longName))
	if err != nil {
		t.Fatalf("reconcileAccess: %v", err)
	}
	if len(status.Bindings) != 1 || status.Bindings[0].State != kubeadpv1alpha1.AccessBindingGranted {
		t.Fatalf("expected granted binding for 100-char owner name, got %+v", status.Bindings)
	}

	var rbs rbacv1.RoleBindingList
	if err := c.List(ctx, &rbs, client.MatchingLabels(accessOwnerLabels(owner))); err != nil {
		t.Fatalf("list rbs: %v", err)
	}
	if len(rbs.Items) != 1 {
		t.Fatalf("expected 1 rolebinding, got %d", len(rbs.Items))
	}
	rb := rbs.Items[0]
	if len(rb.Name) > 63 {
		t.Fatalf("binding name exceeds 63 chars: %d (%s)", len(rb.Name), rb.Name)
	}
	for k, v := range rb.Labels {
		if len(v) > 63 {
			t.Fatalf("label %s value exceeds 63 chars: %d (%s)", k, len(v), v)
		}
	}
	if _, hasNameLabel := rb.Labels[accessOwnerNameLabel]; hasNameLabel {
		t.Fatalf("owner name must not be stored as a label")
	}
	if _, hasNSLabel := rb.Labels[accessOwnerNamespaceLabel]; hasNSLabel {
		t.Fatalf("owner namespace must not be stored as a label")
	}
	if rb.Annotations[accessOwnerNameLabel] != longName {
		t.Fatalf("expected annotation %s=%q, got %q", accessOwnerNameLabel, longName, rb.Annotations[accessOwnerNameLabel])
	}
	if rb.Annotations[accessOwnerNamespaceLabel] != "agents" {
		t.Fatalf("expected annotation %s=agents, got %q", accessOwnerNamespaceLabel, rb.Annotations[accessOwnerNamespaceLabel])
	}

	if err := reconcileAccessCleanup(ctx, c, owner, spec); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if err := c.List(ctx, &rbs, client.MatchingLabels(accessOwnerLabels(owner))); err != nil {
		t.Fatalf("list rbs after cleanup: %v", err)
	}
	if len(rbs.Items) != 0 {
		t.Fatalf("expected 0 rolebindings after cleanup, got %d", len(rbs.Items))
	}
}

func TestAccessSpecHelpers(t *testing.T) {
	if accessEnabled(nil) {
		t.Fatalf("expected accessEnabled(nil) false")
	}
	if accessEnabled(&kubeadpv1alpha1.AccessSpec{}) {
		t.Fatalf("expected accessEnabled(empty) false")
	}
	sameNS := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "r", Namespace: "agents"}},
	}
	if accessSpecNeedsFinalizer(sameNS, "agents") {
		t.Fatalf("expected no finalizer for same-namespace Role")
	}
	otherNS := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "r", Namespace: "other"}},
	}
	if !accessSpecNeedsFinalizer(otherNS, "agents") {
		t.Fatalf("expected finalizer for cross-namespace Role")
	}
	otherNSCR := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindClusterRole, Name: "view", Namespace: "other"}},
	}
	if !accessSpecNeedsFinalizer(otherNSCR, "agents") {
		t.Fatalf("expected finalizer for cross-namespace ClusterRole binding")
	}
	clusterCR := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindClusterRole, Name: "view"}},
	}
	if !accessSpecNeedsFinalizer(clusterCR, "agents") {
		t.Fatalf("expected finalizer for cluster-wide ClusterRole binding")
	}
	otherNSRule := &kubeadpv1alpha1.AccessSpec{
		Rules: []kubeadpv1alpha1.AccessRule{{Namespace: "other", Resources: []string{"pods"}, Verbs: []string{"get"}}},
	}
	if !accessSpecNeedsFinalizer(otherNSRule, "agents") {
		t.Fatalf("expected finalizer for cross-namespace rule")
	}
}

// A session with access may use its own Project whatever the access policy
// allows; the right goes with the access.
func TestReconcileAccess_UseOfOwnProject(t *testing.T) {
	scheme := accessTestScheme()
	owner := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "agents", UID: "session-uid-1"},
		Spec:       kubeadpv1alpha1.AgentSessionSpec{Project: "alpha"},
	}
	spec := &kubeadpv1alpha1.AccessSpec{
		Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindClusterRole, Name: "view", Namespace: "agents"}},
	}
	view := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "view"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(owner, view).Build()
	ctx := context.Background()
	policy := AccessConfig{GrantableRoles: []string{"view"}}
	sa := a2a.SessionSAName("s1")

	status, err := reconcileAccess(ctx, c, scheme, policy, owner, spec, sa)
	if err != nil {
		t.Fatalf("reconcileAccess: %v", err)
	}
	if len(status.Bindings) != 1 {
		t.Fatalf("status lists the declared access only, got %+v", status.Bindings)
	}
	var roles rbacv1.RoleList
	if err := c.List(ctx, &roles, client.InNamespace("agents")); err != nil {
		t.Fatal(err)
	}
	if len(roles.Items) != 1 || len(roles.Items[0].Rules) != 1 {
		t.Fatalf("expected one Role with one rule, got %+v", roles.Items)
	}
	rule := roles.Items[0].Rules[0]
	if len(rule.Verbs) != 1 || rule.Verbs[0] != "use" ||
		len(rule.APIGroups) != 1 || rule.APIGroups[0] != "kubeadp.io" ||
		len(rule.Resources) != 1 || rule.Resources[0] != "projects" ||
		len(rule.ResourceNames) != 1 || rule.ResourceNames[0] != "alpha" {
		t.Fatalf("unexpected rule %+v", rule)
	}

	if _, err := reconcileAccess(ctx, c, scheme, policy, owner, nil, sa); err != nil {
		t.Fatalf("reconcileAccess without access: %v", err)
	}
	if err := c.List(ctx, &roles, client.InNamespace("agents")); err != nil {
		t.Fatal(err)
	}
	if len(roles.Items) != 0 {
		t.Fatalf("the right must go with the access, got %+v", roles.Items)
	}
}

// TestAgentUpgradeAccessCleanup verifies that after upgrading from a release
// that supported Agent spec.access (the API server drops the unknown fields),
// reconciling the Agent with a fresh controller removes all operator-owned RBAC
// objects created for that Agent, drops the AccessGranted condition and the
// access finalizer, and never touches bindings without our owner labels.
func TestAgentUpgradeAccessCleanup(t *testing.T) {
	scheme := accessTestScheme()
	ctx := context.Background()

	// Simulate an Agent stored by the previous release with spec.access and
	// status.access; unmarshaling drops the removed fields as the API server does.
	rawOldAgent := []byte(`{
		"apiVersion": "kubeadp.io/v1alpha1",
		"kind": "Agent",
		"metadata": {
			"name": "legacy-agent",
			"namespace": "agents",
			"uid": "legacy-agent-uid-1",
			"finalizers": ["kubeadp.io/access"]
		},
		"spec": {
			"workspaceDir": "/workspace",
			"access": {
				"roles": [{"kind": "ClusterRole", "name": "view"}],
				"rules": [{"apiGroups": [""], "resources": ["pods"], "verbs": ["get"]}]
			}
		},
		"status": {
			"access": {
				"serviceAccountName": "kubeadp-agent-legacy-agent",
				"bindings": [{"kind": "ClusterRole", "name": "view", "state": "granted"}]
			},
			"conditions": [{
				"type": "AccessGranted",
				"status": "True",
				"reason": "Granted",
				"message": "granted",
				"lastTransitionTime": "2026-01-01T00:00:00Z"
			}]
		}
	}`)
	var agent kubeadpv1alpha1.Agent
	if err := json.Unmarshal(rawOldAgent, &agent); err != nil {
		t.Fatalf("unmarshal old Agent: %v", err)
	}
	labels := accessOwnerLabels(&agent)

	ownedRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-access-agent-rb", Namespace: "agents", Labels: labels},
	}
	ownedCrossRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-access-agent-cross", Namespace: "other", Labels: labels},
	}
	ownedCRB := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-access-agent-crb", Labels: labels},
	}
	ownedRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-access-agent-role", Namespace: "agents", Labels: labels},
	}
	ownedCR := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-access-agent-cr", Labels: labels},
	}
	userRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "user-managed-rb", Namespace: "agents"},
	}
	userCRB := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "user-managed-crb"},
	}
	otherOwnerLabels := map[string]string{
		accessManagedLabel:   accessManagedByValue,
		accessOwnerKindLabel: "Agent",
		accessOwnerUIDLabel:  "other-agent-uid",
	}
	otherAgentCRB := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-access-other-agent-crb", Labels: otherOwnerLabels},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithRuntimeObjects(&agent, ownedRB, ownedCrossRB, ownedCRB, ownedRole, ownedCR, userRB, userCRB, otherAgentCRB).
		Build()

	// Fresh reconciler simulates a restarted controller after upgrade.
	r := &AgentReconciler{Client: c, Scheme: scheme}
	var current kubeadpv1alpha1.Agent
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents", Name: "legacy-agent"}, &current); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileAgentAccessCleanup(ctx, &current); err != nil {
		t.Fatalf("reconcileAgentAccessCleanup: %v", err)
	}

	// All operator-owned RBAC objects for this Agent must be gone.
	var rbs rbacv1.RoleBindingList
	if err := c.List(ctx, &rbs); err != nil {
		t.Fatal(err)
	}
	if len(rbs.Items) != 1 || rbs.Items[0].Name != "user-managed-rb" {
		t.Fatalf("expected only user-managed-rb to remain, got %+v", rbs.Items)
	}
	var crbs rbacv1.ClusterRoleBindingList
	if err := c.List(ctx, &crbs); err != nil {
		t.Fatal(err)
	}
	if len(crbs.Items) != 2 {
		t.Fatalf("expected user-managed-crb and other-agent CRB to remain, got %+v", crbs.Items)
	}
	var rs rbacv1.RoleList
	if err := c.List(ctx, &rs); err != nil {
		t.Fatal(err)
	}
	if len(rs.Items) != 0 {
		t.Fatalf("expected owned Roles to be deleted, got %+v", rs.Items)
	}
	var crs rbacv1.ClusterRoleList
	if err := c.List(ctx, &crs); err != nil {
		t.Fatal(err)
	}
	if len(crs.Items) != 0 {
		t.Fatalf("expected owned ClusterRoles to be deleted, got %+v", crs.Items)
	}

	// Finalizer and stale AccessGranted condition must be removed.
	if meta.FindStatusCondition(current.Status.Conditions, kubeadpv1alpha1.AccessGranted) != nil {
		t.Fatalf("expected AccessGranted condition to be removed from in-memory Agent status")
	}
	var reloaded kubeadpv1alpha1.Agent
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents", Name: "legacy-agent"}, &reloaded); err != nil {
		t.Fatal(err)
	}
	if controllerutil.ContainsFinalizer(&reloaded, AccessFinalizer) {
		t.Fatalf("expected AccessFinalizer to be removed after cleanup")
	}
	// Re-run with a new object instance to verify idempotence.
	if err := r.reconcileAgentAccessCleanup(ctx, &reloaded); err != nil {
		t.Fatalf("second reconcileAgentAccessCleanup: %v", err)
	}
	if meta.FindStatusCondition(reloaded.Status.Conditions, kubeadpv1alpha1.AccessGranted) != nil {
		t.Fatalf("expected AccessGranted condition removed on idempotent rerun")
	}
}
