// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// newTestAccessRouter builds the access roles router with the given operator
// grant policy. The fake clientset answers every SubjectAccessReview with the
// provided allow value.
func newTestAccessRouter(t *testing.T, grantAny bool, grantRoles []string, allowBind bool) (*chi.Mux, *k8sfake.Clientset) {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = rbacv1.AddToScheme(scheme)

	objs := []runtime.Object{
		&rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: "editor", Namespace: "team-a"},
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get", "list"}},
			},
		},
		&rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: "secret-reader", Namespace: "team-a"},
		},
		&rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{Name: "view"},
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}},
			},
		},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()

	cs := k8sfake.NewSimpleClientset()
	cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		return true, &authzv1.SubjectAccessReview{
			Spec: sar.Spec,
			Status: authzv1.SubjectAccessReviewStatus{
				Allowed: allowBind,
			},
		}, nil
	})

	h := NewAccessHandler(kubeClient, cs, grantAny, grantRoles)
	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/access/roles", h.GetRoles)
	return r, cs
}

func accessUserContext(username string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/team-a/access/roles", nil)
	ctx := context.WithValue(req.Context(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{Username: username, Groups: []string{"viewers"}})
	return req.WithContext(ctx)
}

func TestGetRoles_FiltersByOperatorAndCaller(t *testing.T) {
	// grantAny=false, grantable=[team-a/editor]; caller may bind all roles.
	r, _ := newTestAccessRouter(t, false, []string{"team-a/editor"}, true)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, accessUserContext("alice"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp types.AccessRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Roles) != 1 {
		t.Fatalf("expected exactly 1 grantable role, got %d: %+v", len(resp.Roles), resp.Roles)
	}
	got := resp.Roles[0]
	if got.Kind != "Role" || got.Name != "editor" || got.Namespace != "team-a" {
		t.Fatalf("unexpected role: %+v", got)
	}
	if len(got.Rules) != 1 || len(got.Rules[0].Verbs) != 2 {
		t.Fatalf("expected role rules to be reported, got %+v", got.Rules)
	}
}

func TestGetRoles_PlainNameDoesNotMatchNamespacedRole(t *testing.T) {
	// Plain "editor" only authorizes a ClusterRole named "editor", never Role team-a/editor.
	r, _ := newTestAccessRouter(t, false, []string{"editor", "view"}, true)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, accessUserContext("alice"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp types.AccessRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Roles) != 1 || resp.Roles[0].Kind != "ClusterRole" || resp.Roles[0].Name != "view" {
		t.Fatalf("expected only ClusterRole/view, got %+v", resp.Roles)
	}
}

func TestGetRoles_GrantAnyIncludesClusterRole(t *testing.T) {
	// grantAny=true: both the Role and the ClusterRole are reported.
	r, _ := newTestAccessRouter(t, true, nil, true)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, accessUserContext("alice"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp types.AccessRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	names := map[string]bool{}
	for _, ro := range resp.Roles {
		names[ro.Kind+"/"+ro.Name] = true
	}
	if !names["Role/editor"] || !names["Role/secret-reader"] || !names["ClusterRole/view"] {
		t.Fatalf("grantAny should report all roles, got %+v", resp.Roles)
	}
}

func TestGetRoles_CallerWithoutBindIsHidden(t *testing.T) {
	// grantAny=true but the caller may not bind anything: no roles returned.
	r, _ := newTestAccessRouter(t, true, nil, false)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, accessUserContext("alice"))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp types.AccessRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Roles) != 0 {
		t.Fatalf("expected no roles when caller cannot bind, got %+v", resp.Roles)
	}
}
