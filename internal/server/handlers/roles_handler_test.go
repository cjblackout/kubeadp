// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// newTestRolesRouter builds the roles routes against a fake clientset seeded
// with kube objects, a fake controller-runtime client seeded with kubeadp
// objects, and the given controller ServiceAccount identity.
func newTestRolesRouter(t *testing.T, kubeInit []runtime.Object, kubeadpInit []client.Object, ctrlSAName, ctrlSANamespace string) (*chi.Mux, *k8sfake.Clientset, client.Client) {
	t.Helper()
	cs := k8sfake.NewSimpleClientset(kubeInit...)
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatalf("add client-go scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadp scheme: %v", err)
	}
	kc := fake.NewClientBuilder().WithScheme(scheme).WithObjects(kubeadpInit...).Build()
	h := NewRolesHandler(kc, cs, ctrlSAName, ctrlSANamespace)
	r := chi.NewRouter()
	r.Get("/api/v1/roles", h.ListAllRoles)
	r.Route("/api/v1/namespaces/{namespace}/roles", func(r chi.Router) {
		r.Get("/", h.ListRoles)
		r.Post("/", h.CreateRole)
		r.Get("/{name}", h.GetRole)
		r.Put("/{name}", h.UpdateRole)
		r.Delete("/{name}", h.DeleteRole)
		r.Post("/{name}/available", h.SetRoleAvailable)
	})
	r.Route("/api/v1/clusterroles", func(r chi.Router) {
		r.Get("/", h.ListClusterRoles)
		r.Post("/", h.CreateClusterRole)
		r.Get("/{name}", h.GetClusterRole)
		r.Put("/{name}", h.UpdateClusterRole)
		r.Delete("/{name}", h.DeleteClusterRole)
		r.Post("/{name}/available", h.SetClusterRoleAvailable)
	})
	return r, cs, kc
}

func newTestRolesRouterDefault(t *testing.T) (*chi.Mux, *k8sfake.Clientset) {
	r, cs, _ := newTestRolesRouter(t, nil, nil, "kubeadp-controller", "kubeadp")
	return r, cs
}

func doJSON(r http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, path, reader))
	return rec
}

// allowSAR makes the fake API server answer every SubjectAccessReview with
// Allowed, so AvailableForAccess reflects a release granted by the installation.
func allowSAR(cs *k8sfake.Clientset) {
	cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		sar.Status.Allowed = true
		return true, sar, nil
	})
}

func boolPtr(b bool) *bool { return &b }

// assertValidGrant validates a grant object's name, labels and annotations with
// the same ObjectMeta rules the API server enforces. Label values here cannot
// contain '/' or exceed 63 characters, so the role identity must live in
// annotations, not labels.
func assertValidGrant(t *testing.T, name, namespace string, labels, annotations map[string]string) {
	t.Helper()
	meta := &metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels, Annotations: annotations}
	if errs := apivalidation.ValidateObjectMeta(meta, namespace != "", apivalidation.NameIsDNSSubdomain, nil); len(errs) > 0 {
		t.Fatalf("grant object %q is not valid per the API server: %v", name, errs)
	}
}

func TestListRoles_ReturnsBothKinds(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)
	cs.PrependReactor("*", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return false, nil, nil
	})
	cs.PrependReactor("*", "clusterroles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return false, nil, nil
	})

	// Create one of each kind (the fake clientset stores the objects).
	if rec := doJSON(r, http.MethodPost, "/api/v1/namespaces/team-a/roles", types.RoleRequest{Name: "editor", Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get", "list"}}}}); rec.Code != http.StatusCreated {
		t.Fatalf("create role status = %d; body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(r, http.MethodPost, "/api/v1/clusterroles", types.RoleRequest{Name: "view", Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}}}); rec.Code != http.StatusCreated {
		t.Fatalf("create cluster role status = %d; body = %s", rec.Code, rec.Body.String())
	}

	found := map[string]bool{}
	assertListed := func(path string, want []string) {
		rec := doJSON(r, http.MethodGet, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("list %s status = %d; body = %s", path, rec.Code, rec.Body.String())
		}
		var roles types.ListRolesResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &roles); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		got := map[string]bool{}
		for _, it := range roles.Items {
			found[it.Kind+"/"+it.Name] = true
			got[it.Kind+"/"+it.Name] = true
			if it.System {
				t.Fatalf("unexpected system flag for %s", it.Name)
			}
		}
		for _, w := range want {
			if !got[w] {
				t.Fatalf("list %s: missing %s, got %v", path, w, roles.Items)
			}
		}
	}
	// Namespaced roles are served by the namespaced endpoint, cluster roles by
	// the cluster-scoped one; the console combines them.
	assertListed("/api/v1/namespaces/team-a/roles", []string{"Role/editor"})
	assertListed("/api/v1/clusterroles", []string{"ClusterRole/view"})
	if !found["Role/editor"] || !found["ClusterRole/view"] {
		t.Fatalf("expected both roles, got %+v", found)
	}
}

func TestCreateRole_ForbiddenWithoutRights(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)
	gr := rbacv1.SchemeGroupVersion.WithResource("roles").GroupResource()
	cs.PrependReactor("create", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.CreateAction).GetObject().(*rbacv1.Role).Name
		return true, nil, apierrors.NewForbidden(gr, name, errors.New(`roles.rbac.authorization.k8s.io "editor" is forbidden: User "alice" cannot create resource "roles" in API group "rbac.authorization.k8s.io" in the namespace "team-a"`))
	})

	rec := doJSON(r, http.MethodPost, "/api/v1/namespaces/team-a/roles", types.RoleRequest{Name: "editor"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("is forbidden")) {
		t.Fatalf("expected the API server's forbidden text, got: %s", rec.Body.String())
	}
}

func TestUpdateRole_Conflict(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)
	cs.PrependReactor("get", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.GetAction).GetName()
		return true, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team-a", ResourceVersion: "1"}}, nil
	})
	gr := rbacv1.SchemeGroupVersion.WithResource("roles").GroupResource()
	cs.PrependReactor("update", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(gr, "editor", errors.New(`Operation cannot be fulfilled on roles.rbac.authorization.k8s.io "editor": the object has been modified`))
	})

	rec := doJSON(r, http.MethodPut, "/api/v1/namespaces/team-a/roles/editor", types.RoleRequest{Rules: []rbacv1.PolicyRule{}, ResourceVersion: "2"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("has been modified")) {
		t.Fatalf("expected conflict text, got: %s", rec.Body.String())
	}
}

func TestUpdateRole_MissingResourceVersion_IsBadRequest(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)
	cs.PrependReactor("get", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.GetAction).GetName()
		return true, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "team-a"}}, nil
	})
	// No updates are expected: the handler must reject before touching the API.
	cs.PrependReactor("update", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("update must not be called")
	})

	rec := doJSON(r, http.MethodPut, "/api/v1/namespaces/team-a/roles/editor", types.RoleRequest{Rules: []rbacv1.PolicyRule{}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("resourceVersion")) {
		t.Fatalf("expected a resourceVersion requirement, got: %s", rec.Body.String())
	}
}

func TestUpdateRole_PreservesOtherFields(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)
	// The fetched role carries a label, an annotation and an aggregation rule;
	// an update that only changes rules must keep all of them.
	cs.PrependReactor("get", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.GetAction).GetName()
		return true, &rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{
				Name: name, Namespace: "team-a", ResourceVersion: "1",
				Labels:      map[string]string{"team": "a"},
				Annotations: map[string]string{"note": "keep"},
			},
			Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
		}, nil
	})
	var updated *rbacv1.Role
	cs.PrependReactor("update", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		updated = action.(k8stesting.UpdateAction).GetObject().(*rbacv1.Role)
		return true, updated, nil
	})

	rec := doJSON(r, http.MethodPut, "/api/v1/namespaces/team-a/roles/editor", types.RoleRequest{Rules: []rbacv1.PolicyRule{{Verbs: []string{"list"}}}, ResourceVersion: "2"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body = %s", rec.Code, rec.Body.String())
	}
	if updated.Labels["team"] != "a" || updated.Annotations["note"] != "keep" {
		t.Fatalf("update erased non-rule fields: %+v", updated.ObjectMeta)
	}
	if updated.ResourceVersion != "2" {
		t.Fatalf("expected the request resourceVersion to be applied, got %q", updated.ResourceVersion)
	}
	if len(updated.Rules) != 1 || updated.Rules[0].Verbs[0] != "list" {
		t.Fatalf("rules not replaced: %+v", updated.Rules)
	}
}

func TestUpdateClusterRole_Aggregated_RefusesRuleEdits(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)
	cs.PrependReactor("get", "clusterroles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.GetAction).GetName()
		return true, &rbacv1.ClusterRole{
			ObjectMeta:      metav1.ObjectMeta{Name: name, ResourceVersion: "1"},
			AggregationRule: &rbacv1.AggregationRule{ClusterRoleSelectors: []metav1.LabelSelector{{}}},
			Rules:           []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
		}, nil
	})
	rec := doJSON(r, http.MethodPut, "/api/v1/clusterroles/writer", types.RoleRequest{Rules: []rbacv1.PolicyRule{{Verbs: []string{"list"}}}, ResourceVersion: "2"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("aggregat")) {
		t.Fatalf("expected a clear aggregated-rules message, got: %s", rec.Body.String())
	}
}

func TestSystemRoles_RefuseChanges(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)

	// Creating a role with the system: prefix is refused with a clear text.
	rec := doJSON(r, http.MethodPost, "/api/v1/namespaces/team-a/roles", types.RoleRequest{Name: "system:controller", Rules: []rbacv1.PolicyRule{}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create system role status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("system role")) {
		t.Fatalf("expected clear system-role text, got: %s", rec.Body.String())
	}

	// Updating and deleting a ClusterRole tagged kubernetes.io/bootstrapping is
	// refused; the object still exists afterwards.
	bootstrapped := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "node-bootstrapper", Labels: map[string]string{"kubernetes.io/bootstrapping": "rbac-defaults"}},
	}
	cs.PrependReactor("get", "clusterroles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, bootstrapped, nil
	})
	rec = doJSON(r, http.MethodPut, "/api/v1/clusterroles/node-bootstrapper", types.RoleRequest{Rules: []rbacv1.PolicyRule{}, ResourceVersion: "1"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("update bootstrapped role status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(r, http.MethodDelete, "/api/v1/clusterroles/node-bootstrapper", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("delete bootstrapped role status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
}

func TestSetRoleAvailable_RoleReleaseUsesRoleInSameNamespace(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)

	rec := doJSON(r, http.MethodPost, "/api/v1/namespaces/team-a/roles/editor/available", types.SetRoleAvailableRequest{Available: true})
	if rec.Code != http.StatusOK {
		t.Fatalf("set available status = %d; body = %s", rec.Code, rec.Body.String())
	}
	// A namespaced Role release is a Role + RoleBinding in the same namespace,
	// never a ClusterRole.
	role, err := cs.RbacV1().Roles("team-a").Get(t.Context(), "kubeadp-grant-editor", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected grant Role to exist in team-a: %v", err)
	}
	if len(role.Rules) != 1 || len(role.Rules[0].ResourceNames) != 1 || role.Rules[0].ResourceNames[0] != "editor" || len(role.Rules[0].Resources) != 1 || role.Rules[0].Resources[0] != "roles" {
		t.Fatalf("grant must bind exactly the role, got %+v", role.Rules)
	}
	if _, err := cs.RbacV1().ClusterRoles().Get(t.Context(), "kubeadp-grant-editor", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("a Role release must not create a ClusterRole, got %v", err)
	}
	rb, err := cs.RbacV1().RoleBindings("team-a").Get(t.Context(), "kubeadp-grant-bind-editor", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected grant RoleBinding to exist in team-a: %v", err)
	}
	if rb.RoleRef.Kind != "Role" || rb.RoleRef.Name != "kubeadp-grant-editor" {
		t.Fatalf("unexpected roleRef: %+v", rb.RoleRef)
	}
	if len(rb.Subjects) != 1 || rb.Subjects[0].Name != "kubeadp-controller" || rb.Subjects[0].Namespace != "kubeadp" {
		t.Fatalf("grant binding must target the controller ServiceAccount, got %+v", rb.Subjects)
	}

	// Switching off removes both grant objects.
	rec = doJSON(r, http.MethodPost, "/api/v1/namespaces/team-a/roles/editor/available", types.SetRoleAvailableRequest{Available: false})
	if rec.Code != http.StatusOK {
		t.Fatalf("set unavailable status = %d; body = %s", rec.Code, rec.Body.String())
	}
	if _, err := cs.RbacV1().Roles("team-a").Get(t.Context(), "kubeadp-grant-editor", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected grant Role to be removed, got %v", err)
	}
	if _, err := cs.RbacV1().RoleBindings("team-a").Get(t.Context(), "kubeadp-grant-bind-editor", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected grant RoleBinding to be removed, got %v", err)
	}
}

func TestSetClusterRoleAvailable_UsesClusterRole(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)
	rec := doJSON(r, http.MethodPost, "/api/v1/clusterroles/view/available", types.SetRoleAvailableRequest{Available: true})
	if rec.Code != http.StatusOK {
		t.Fatalf("set available status = %d; body = %s", rec.Code, rec.Body.String())
	}
	cr, err := cs.RbacV1().ClusterRoles().Get(t.Context(), "kubeadp-grant-view", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected grant ClusterRole: %v", err)
	}
	if len(cr.Rules) != 1 || len(cr.Rules[0].Resources) != 1 || cr.Rules[0].Resources[0] != "clusterroles" || cr.Rules[0].ResourceNames[0] != "view" {
		t.Fatalf("grant must bind exactly the cluster role, got %+v", cr.Rules)
	}
	crb, err := cs.RbacV1().ClusterRoleBindings().Get(t.Context(), "kubeadp-grant-bind-view", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected grant ClusterRoleBinding: %v", err)
	}
	if crb.Subjects[0].Name != "kubeadp-controller" {
		t.Fatalf("binding must target the controller ServiceAccount, got %+v", crb.Subjects)
	}
}

func TestSetRoleAvailable_ForeignGrantIsRefused(t *testing.T) {
	// A foreign ClusterRole occupies the grant name; it must never be modified
	// or deleted.
	foreign := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-grant-view", Labels: map[string]string{"owner": "someone-else"}},
		Rules:      []rbacv1.PolicyRule{{Verbs: []string{"*"}}},
	}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{foreign}, nil, "kubeadp-controller", "kubeadp")

	rec := doJSON(r, http.MethodPost, "/api/v1/clusterroles/view/available", types.SetRoleAvailableRequest{Available: true})
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}
	// The foreign object is untouched.
	got, err := cs.RbacV1().ClusterRoles().Get(t.Context(), "kubeadp-grant-view", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("foreign object must survive: %v", err)
	}
	if got.Labels["owner"] != "someone-else" || len(got.Rules) != 1 || got.Rules[0].Verbs[0] != "*" {
		t.Fatalf("foreign object was modified: %+v", got)
	}
}

func TestSetRoleAvailable_WithoutControllerIdentity_IsClearError(t *testing.T) {
	r, _, _ := newTestRolesRouter(t, nil, nil, "", "")
	rec := doJSON(r, http.MethodPost, "/api/v1/clusterroles/view/available", types.SetRoleAvailableRequest{Available: true})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body = %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("ServiceAccount is not configured")) {
		t.Fatalf("expected a clear configuration error, got: %s", rec.Body.String())
	}
}

func TestCreateRole_ReleaseFailureIsWarned(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)
	// Creating the release grant is forbidden: the role still exists but the
	// response must say both the role was saved and the release failed.
	cs.PrependReactor("create", "clusterroles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.CreateAction).GetObject().(*rbacv1.ClusterRole).Name
		if name == "kubeadp-grant-view" {
			gr := rbacv1.SchemeGroupVersion.WithResource("clusterroles").GroupResource()
			return true, nil, apierrors.NewForbidden(gr, name, errors.New("cannot escalate"))
		}
		return false, nil, nil
	})

	rec := doJSON(r, http.MethodPost, "/api/v1/clusterroles", types.RoleRequest{Name: "view", AvailableForAccess: boolPtr(true), Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}}})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body = %s", rec.Code, rec.Body.String())
	}
	var resp types.RoleWriteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Warning == "" || !bytes.Contains([]byte(resp.Warning), []byte("available")) {
		t.Fatalf("expected a warning that the release failed, got: %q", resp.Warning)
	}
	if resp.Item.Name != "view" {
		t.Fatalf("expected the created item, got %+v", resp.Item)
	}
	// The role itself was created.
	if _, err := cs.RbacV1().ClusterRoles().Get(t.Context(), "view", metav1.GetOptions{}); err != nil {
		t.Fatalf("the role should have been created: %v", err)
	}
}

func TestDeleteRole_RemovesReleaseFirst(t *testing.T) {
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "editor", Namespace: "team-a"}}}, nil, "kubeadp-controller", "kubeadp")
	// Release a namespaced Role, then delete it: the grant Role/Binding must be
	// gone before the role.
	if rec := doJSON(r, http.MethodPost, "/api/v1/namespaces/team-a/roles/editor/available", types.SetRoleAvailableRequest{Available: true}); rec.Code != http.StatusOK {
		t.Fatalf("release status = %d; body = %s", rec.Code, rec.Body.String())
	}

	rec := doJSON(r, http.MethodDelete, "/api/v1/namespaces/team-a/roles/editor", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d; body = %s", rec.Code, rec.Body.String())
	}
	if _, err := cs.RbacV1().Roles("team-a").Get(t.Context(), "kubeadp-grant-editor", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("release should be removed with the role, got %v", err)
	}
	if _, err := cs.RbacV1().RoleBindings("team-a").Get(t.Context(), "kubeadp-grant-bind-editor", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("release binding should be removed with the role, got %v", err)
	}
}

func TestListRoles_ReportsUsedByAndAvailability(t *testing.T) {
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.JobSpec{
			Access: &kubeadpv1alpha1.AccessSpec{
				Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindClusterRole, Name: "view"}},
			},
		},
	}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "view", Labels: map[string]string{RoleLabelKey: RoleLabelValue}}, Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}}}}, []client.Object{job}, "kubeadp-controller", "kubeadp")
	allowSAR(cs)

	rec := doJSON(r, http.MethodGet, "/api/v1/clusterroles", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var roles types.ListRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &roles); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(roles.Items) != 1 {
		t.Fatalf("expected one cluster role, got %+v", roles.Items)
	}
	// Released by the installation (the SAR answers allowed) but not released
	// here (no grant object exists).
	if roles.Items[0].AvailableForAccess == nil || !*roles.Items[0].AvailableForAccess {
		t.Fatalf("expected AvailableForAccess; SAR answered allowed")
	}
	if roles.Items[0].ReleasedHere {
		t.Fatalf("expected not ReleasedHere without a grant object")
	}
	if len(roles.Items[0].UsedBy) != 1 || roles.Items[0].UsedBy[0].Name != "job-1" {
		t.Fatalf("expected job-1 in UsedBy, got %+v", roles.Items[0].UsedBy)
	}
}

func TestListRoles_AfterRelease_ReleasedHere(t *testing.T) {
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "view", Labels: map[string]string{RoleLabelKey: RoleLabelValue}}, Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}}}}, nil, "kubeadp-controller", "kubeadp")
	allowSAR(cs)

	if rec := doJSON(r, http.MethodPost, "/api/v1/clusterroles/view/available", types.SetRoleAvailableRequest{Available: true}); rec.Code != http.StatusOK {
		t.Fatalf("release status = %d; body = %s", rec.Code, rec.Body.String())
	}

	rec := doJSON(r, http.MethodGet, "/api/v1/clusterroles", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var roles types.ListRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &roles); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(roles.Items) != 1 || !roles.Items[0].ReleasedHere {
		t.Fatalf("expected ReleasedHere after the release, got %+v", roles.Items)
	}
}

func TestRepair_IncompleteOwnGrant(t *testing.T) {
	// Our grant object exists but with wrong rules (incomplete); releasing must
	// repair it, not fail.
	stub := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "kubeadp-grant-view",
			Labels:      map[string]string{grantManagedByLabel: grantManagedByValue, grantRoleLabel: "true"},
			Annotations: map[string]string{grantForAnnotation: "ClusterRole//view"},
		},
		Rules: []rbacv1.PolicyRule{{Verbs: []string{"bind"}, Resources: []string{"roles"}, ResourceNames: []string{"OTHER"}}},
	}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{stub}, nil, "kubeadp-controller", "kubeadp")
	cs.PrependReactor("*", "clusterrolebindings", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return false, nil, nil
	})

	rec := doJSON(r, http.MethodPost, "/api/v1/clusterroles/view/available", types.SetRoleAvailableRequest{Available: true})
	if rec.Code != http.StatusOK {
		t.Fatalf("release status = %d; body = %s", rec.Code, rec.Body.String())
	}
	got, err := cs.RbacV1().ClusterRoles().Get(t.Context(), "kubeadp-grant-view", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("grant should exist after repair: %v", err)
	}
	if len(got.Rules) == 0 || len(got.Rules[0].ResourceNames) == 0 || got.Rules[0].ResourceNames[0] != "view" {
		t.Fatalf("grant was not repaired to bind exactly the role: %+v", got.Rules)
	}
}

func TestRelease_CreatesValidObjects(t *testing.T) {
	// A Role release must create objects whose name, labels and annotations pass
	// the API server's ObjectMeta validation; the role identity lives in an
	// annotation because label values cannot contain '/'. A long role name is
	// hash-shrunk so the grant object name stays within bounds.
	roleName := "editor-with-an-absurdly-long-role-name-that-forces-the-grant-object-name-well-past-the-two-hundred-character-limit-and-therefore-must-be-hash-shrunk"
	r, cs := newTestRolesRouterDefault(t)
	rec := doJSON(r, http.MethodPost, "/api/v1/namespaces/team-a/roles/"+roleName+"/available", types.SetRoleAvailableRequest{Available: true})
	if rec.Code != http.StatusOK {
		t.Fatalf("set available status = %d; body = %s", rec.Code, rec.Body.String())
	}
	list, err := cs.RbacV1().Roles("team-a").List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list grants: %v", err)
	}
	if len(list.Items) == 0 {
		t.Fatal("expected at least one grant Role")
	}
	for i := range list.Items {
		g := &list.Items[i]
		assertValidGrant(t, g.Name, g.Namespace, g.Labels, g.Annotations)
		if g.Annotations[grantForAnnotation] == "" {
			t.Fatalf("grant %s missing the grant-for annotation: %+v", g.Name, g.Annotations)
		}
	}
}

func TestCreateRole_AvailableForAccessNil_LeavesReleaseAlone(t *testing.T) {
	// A create that does not mention AvailableForAccess must not touch the
	// release at all: the grant ClusterRole create reactor would fail, but a nil
	// release must not be attempted, so no warning is emitted.
	r, cs := newTestRolesRouterDefault(t)
	cs.PrependReactor("create", "clusterroles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.CreateAction).GetObject().(*rbacv1.ClusterRole).Name
		if name == "kubeadp-grant-view" {
			return true, nil, errors.New("should not be attempted")
		}
		return false, nil, nil
	})
	rec := doJSON(r, http.MethodPost, "/api/v1/clusterroles", types.RoleRequest{Name: "view", Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}}})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var resp types.RoleWriteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Warning != "" {
		t.Fatalf("expected no release warning for an unset AvailableForAccess, got %q", resp.Warning)
	}
}

func TestDeleteRole_ForeignGrantDoesNotBlockDelete(t *testing.T) {
	// A foreign object occupies the grant name; it is not our release, so the
	// role must still be deleted and the foreign object left untouched.
	foreign := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-grant-view", Labels: map[string]string{"owner": "someone-else"}},
		Rules:      []rbacv1.PolicyRule{{Verbs: []string{"*"}}},
	}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{foreign, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "view"}, Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}}}}, nil, "kubeadp-controller", "kubeadp")

	rec := doJSON(r, http.MethodDelete, "/api/v1/clusterroles/view", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204; body = %s", rec.Code, rec.Body.String())
	}
	if _, err := cs.RbacV1().ClusterRoles().Get(t.Context(), "view", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the role should have been deleted, got %v", err)
	}
	got, err := cs.RbacV1().ClusterRoles().Get(t.Context(), "kubeadp-grant-view", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("the foreign grant must survive: %v", err)
	}
	if got.Labels["owner"] != "someone-else" || got.Rules[0].Verbs[0] != "*" {
		t.Fatalf("foreign grant was modified: %+v", got)
	}
}

func TestListRoles_UsedByResolvesRoleNamespace(t *testing.T) {
	// A Role access entry without a namespace resolves to the namespace of its
	// object. A job in team-a using Role editor must show that role in UsedBy
	// when the role is listed from team-a.
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.JobSpec{
			Access: &kubeadpv1alpha1.AccessSpec{
				Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindRole, Name: "editor"}},
			},
		},
	}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{&rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "editor", Namespace: "team-a", Labels: map[string]string{RoleLabelKey: RoleLabelValue}}, Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}}}}, []client.Object{job}, "kubeadp-controller", "kubeadp")
	allowSAR(cs)

	rec := doJSON(r, http.MethodGet, "/api/v1/namespaces/team-a/roles", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var roles types.ListRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &roles); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(roles.Items) != 1 {
		t.Fatalf("expected one role, got %+v", roles.Items)
	}
	if len(roles.Items[0].UsedBy) != 1 || roles.Items[0].UsedBy[0].Name != "job-1" {
		t.Fatalf("expected job-1 in UsedBy for Role editor in team-a, got %+v", roles.Items[0].UsedBy)
	}
}

// Point 2: after a successful switch the answer carries the state that was just
// written and does not re-ask the API server (whose answer here would be
// "no", hiding a freshly-released role).
func TestCreateRole_AvailableForAccessCarriesWrittenState(t *testing.T) {
	r, cs, _ := newTestRolesRouter(t, nil, nil, "kubeadp-controller", "kubeadp")
	// No allowSAR reactor: a re-query would answer Allowed=false.
	rec := doJSON(r, http.MethodPost, "/api/v1/clusterroles", types.RoleRequest{Name: "view", Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}}, AvailableForAccess: boolPtr(true)})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var resp types.RoleWriteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Item.AvailableForAccess == nil || !*resp.Item.AvailableForAccess {
		t.Fatalf("expected the written available state, got %v", resp.Item.AvailableForAccess)
	}
	if _, err := cs.RbacV1().ClusterRoles().Get(t.Context(), "kubeadp-grant-view", metav1.GetOptions{}); err != nil {
		t.Fatalf("expected the grant to be created: %v", err)
	}
}

// Point 4: the single-role GET must honour the ?namespace query parameter for
// Used By, like the list does, so a user with rights in one namespace does not
// see names from every namespace.
func TestGetClusterRole_UsedByHonorsNamespaceParam(t *testing.T) {
	jobA := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-team-a", Namespace: "team-a"},
		Spec: kubeadpv1alpha1.JobSpec{
			Access: &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindClusterRole, Name: "view"}}},
		},
	}
	jobB := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-team-b", Namespace: "team-b"},
		Spec: kubeadpv1alpha1.JobSpec{
			Access: &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: kubeadpv1alpha1.AccessRoleKindClusterRole, Name: "view"}}},
		},
	}
	r, _, _ := newTestRolesRouter(t, []runtime.Object{&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "view", Labels: map[string]string{RoleLabelKey: RoleLabelValue}}, Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}}}}, []client.Object{jobA, jobB}, "kubeadp-controller", "kubeadp")

	rec := doJSON(r, http.MethodGet, "/api/v1/clusterroles/view?namespace=team-a", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var item types.RoleItem
	if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(item.UsedBy) != 1 || item.UsedBy[0].Name != "job-team-a" {
		t.Fatalf("Used By should be scoped to team-a, got %+v", item.UsedBy)
	}
}

// Point 5: an object that carries our two labels but whose name is not a grant
// name for its annotation is a normal role and must stay listed, not be hidden.
func TestListClusterRoles_LabelledRoleStaysListed(t *testing.T) {
	labelled := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "my-labelled-role",
			Labels:      map[string]string{RoleLabelKey: RoleLabelValue, grantManagedByLabel: grantManagedByValue, grantRoleLabel: "true"},
			Annotations: map[string]string{grantForAnnotation: "ClusterRole//someother"},
		},
		Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{labelled}, nil, "kubeadp-controller", "kubeadp")
	allowSAR(cs)

	rec := doJSON(r, http.MethodGet, "/api/v1/clusterroles", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var roles types.ListRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &roles); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	found := false
	for _, it := range roles.Items {
		if it.Name == "my-labelled-role" {
			found = true
		}
	}
	if !found {
		t.Fatalf("a labelled non-grant role must stay listed, got %+v", roles.Items)
	}
}

func TestRoles_UnlabelledInvisibleInListAndGet(t *testing.T) {
	unlabelledRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "secret-internal", Namespace: "team-a"},
		Rules:      []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	}
	labelledRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "visible-role", Namespace: "team-a", Labels: map[string]string{RoleLabelKey: RoleLabelValue}},
		Rules:      []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	}
	unlabelledCR := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-internal"},
		Rules:      []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	}
	labelledCR := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: "visible-cr", Labels: map[string]string{RoleLabelKey: RoleLabelValue}},
		Rules:      []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	}
	r, _, _ := newTestRolesRouter(t, []runtime.Object{unlabelledRole, labelledRole, unlabelledCR, labelledCR}, nil, "kubeadp-controller", "kubeadp")

	// ListAllRoles returns only labelled roles.
	rec := doJSON(r, http.MethodGet, "/api/v1/roles", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/roles status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var all types.ListRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &all); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(all.Items) != 2 {
		t.Fatalf("expected 2 labelled roles, got %d: %+v", len(all.Items), all.Items)
	}
	for _, it := range all.Items {
		if it.Name == "secret-internal" || it.Name == "cluster-internal" {
			t.Fatalf("unlabelled role %q must not be listed", it.Name)
		}
	}

	// Namespaced list and cluster list also exclude unlabelled roles.
	rec = doJSON(r, http.MethodGet, "/api/v1/namespaces/team-a/roles", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET namespaced roles status = %d", rec.Code)
	}
	var nsResp types.ListRolesResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &nsResp)
	if len(nsResp.Items) != 1 || nsResp.Items[0].Name != "visible-role" {
		t.Fatalf("expected only visible-role, got %+v", nsResp.Items)
	}

	rec = doJSON(r, http.MethodGet, "/api/v1/clusterroles", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET clusterroles status = %d", rec.Code)
	}
	var crResp types.ListRolesResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &crResp)
	if len(crResp.Items) != 1 || crResp.Items[0].Name != "visible-cr" {
		t.Fatalf("expected only visible-cr, got %+v", crResp.Items)
	}

	// Single GET on an unlabelled role answers 404, identical to a missing role.
	for _, path := range []string{
		"/api/v1/namespaces/team-a/roles/secret-internal",
		"/api/v1/clusterroles/cluster-internal",
	} {
		rec = doJSON(r, http.MethodGet, path, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404; body = %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestListAllRoles_ForbiddenWithoutRight(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "visible", Namespace: "team-a", Labels: map[string]string{RoleLabelKey: RoleLabelValue}}}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{ns, role}, nil, "kubeadp-controller", "kubeadp")
	cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		sar.Status.Allowed = false
		return true, sar, nil
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/roles", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{Username: "nobody"}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
}

func TestListAllRoles_NamespaceLimitedCaller(t *testing.T) {
	roleA := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "role-a", Namespace: "team-a", Labels: map[string]string{RoleLabelKey: RoleLabelValue}}}
	roleB := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: "role-b", Namespace: "team-b", Labels: map[string]string{RoleLabelKey: RoleLabelValue}}}
	cr := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "cluster-view", Labels: map[string]string{RoleLabelKey: RoleLabelValue}}}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{roleA, roleB, cr}, nil, "kubeadp-controller", "kubeadp")
	cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		ra := sar.Spec.ResourceAttributes
		sar.Status.Allowed = ra != nil && ra.Group == "kubeadp.io" && ra.Resource == "roles" && ra.Verb == "list" && ra.Namespace == "team-a"
		return true, sar, nil
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/roles", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{Username: "alice"}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp types.ListRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Name != "role-a" || resp.Items[0].Namespace != "team-a" {
		t.Fatalf("namespace-limited caller should only see team-a/role-a, got %+v", resp.Items)
	}
}

func TestCreateRole_AlwaysSetsRoleLabel(t *testing.T) {
	r, cs := newTestRolesRouterDefault(t)

	rec := doJSON(r, http.MethodPost, "/api/v1/namespaces/team-a/roles", map[string]any{
		"name":   "reader",
		"labels": map[string]string{RoleLabelKey: "false", "extra": "ignored"},
		"rules":  []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create role status = %d; body = %s", rec.Code, rec.Body.String())
	}
	role, err := cs.RbacV1().Roles("team-a").Get(t.Context(), "reader", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get created role: %v", err)
	}
	if role.Labels[RoleLabelKey] != RoleLabelValue {
		t.Fatalf("created Role must carry %s=%s, got labels %+v", RoleLabelKey, RoleLabelValue, role.Labels)
	}

	rec = doJSON(r, http.MethodPost, "/api/v1/clusterroles", map[string]any{
		"name":   "cluster-reader",
		"labels": map[string]string{RoleLabelKey: "false"},
		"rules":  []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create clusterrole status = %d; body = %s", rec.Code, rec.Body.String())
	}
	cr, err := cs.RbacV1().ClusterRoles().Get(t.Context(), "cluster-reader", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get created clusterrole: %v", err)
	}
	if cr.Labels[RoleLabelKey] != RoleLabelValue {
		t.Fatalf("created ClusterRole must carry %s=%s, got labels %+v", RoleLabelKey, RoleLabelValue, cr.Labels)
	}
}

func TestUpdateRole_PreservesRoleLabel(t *testing.T) {
	existing := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "editor",
			Namespace:       "team-a",
			ResourceVersion: "1",
			Labels:          map[string]string{RoleLabelKey: RoleLabelValue, "team": "a"},
		},
		Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{existing}, nil, "kubeadp-controller", "kubeadp")

	rec := doJSON(r, http.MethodPut, "/api/v1/namespaces/team-a/roles/editor", types.RoleRequest{
		Rules:           []rbacv1.PolicyRule{{Verbs: []string{"list"}}},
		ResourceVersion: "1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d; body = %s", rec.Code, rec.Body.String())
	}
	got, err := cs.RbacV1().Roles("team-a").Get(t.Context(), "editor", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get updated role: %v", err)
	}
	if got.Labels[RoleLabelKey] != RoleLabelValue || got.Labels["team"] != "a" {
		t.Fatalf("update must preserve %s=%s and other labels, got %+v", RoleLabelKey, RoleLabelValue, got.Labels)
	}
}

func TestLabelGivesNoGrant(t *testing.T) {
	labelled := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "only-labelled",
			Namespace: "team-a",
			Labels:    map[string]string{RoleLabelKey: RoleLabelValue},
		},
		Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	}
	r, _, _ := newTestRolesRouter(t, []runtime.Object{labelled}, nil, "kubeadp-controller", "kubeadp")

	rec := doJSON(r, http.MethodGet, "/api/v1/namespaces/team-a/roles/only-labelled", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var item types.RoleItem
	if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if item.AvailableForAccess == nil || *item.AvailableForAccess {
		t.Fatalf("label alone must never make a role available for access, got %v", item.AvailableForAccess)
	}
	if item.ReleasedHere {
		t.Fatalf("label alone must never set ReleasedHere")
	}
}

func TestListRoles_GrantListErrorIsReturned(t *testing.T) {
	labelled := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "visible",
			Namespace: "team-a",
			Labels:    map[string]string{RoleLabelKey: RoleLabelValue},
		},
		Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	}
	r, cs, _ := newTestRolesRouter(t, []runtime.Object{labelled}, nil, "kubeadp-controller", "kubeadp")
	cs.PrependReactor("list", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la, ok := action.(k8stesting.ListAction)
		if ok && la.GetListRestrictions().Labels.String() == grantRoleLabel+"=true" {
			return true, nil, errors.New("grant list unavailable")
		}
		return false, nil, nil
	})

	for _, path := range []string{"/api/v1/roles", "/api/v1/namespaces/team-a/roles"} {
		rec := doJSON(r, http.MethodGet, path, nil)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("GET %s status = %d, want 500; body = %s", path, rec.Code, rec.Body.String())
		}
		if !bytes.Contains(rec.Body.Bytes(), []byte("Failed to list role grants")) {
			t.Fatalf("GET %s expected grant error message, got %s", path, rec.Body.String())
		}
	}

	cr := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "visible-cr",
			Labels: map[string]string{RoleLabelKey: RoleLabelValue},
		},
		Rules: []rbacv1.PolicyRule{{Verbs: []string{"get"}}},
	}
	r2, cs2, _ := newTestRolesRouter(t, []runtime.Object{cr}, nil, "kubeadp-controller", "kubeadp")
	cs2.PrependReactor("list", "clusterroles", func(action k8stesting.Action) (bool, runtime.Object, error) {
		la, ok := action.(k8stesting.ListAction)
		if ok && la.GetListRestrictions().Labels.String() == grantRoleLabel+"=true" {
			return true, nil, errors.New("cluster grant list unavailable")
		}
		return false, nil, nil
	})
	rec := doJSON(r2, http.MethodGet, "/api/v1/clusterroles", nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("GET /api/v1/clusterroles status = %d, want 500; body = %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte("Failed to list cluster role grants")) {
		t.Fatalf("GET /api/v1/clusterroles expected grant error message, got %s", rec.Body.String())
	}
}
