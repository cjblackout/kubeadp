// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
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

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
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
			ObjectMeta: metav1.ObjectMeta{Name: "editor", Namespace: "team-a", Labels: map[string]string{RoleLabelKey: RoleLabelValue}},
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get", "list"}},
			},
		},
		&rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: "secret-reader", Namespace: "team-a", Labels: map[string]string{RoleLabelKey: RoleLabelValue}},
		},
		&rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{Name: "unlabelled-role", Namespace: "team-a"},
		},
		&rbacv1.ClusterRole{
			ObjectMeta: metav1.ObjectMeta{Name: "view", Labels: map[string]string{RoleLabelKey: RoleLabelValue}},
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
		t.Fatalf("grantAny should report all labelled roles, got %+v", resp.Roles)
	}
	if names["Role/unlabelled-role"] {
		t.Fatalf("unlabelled role must not appear in the access picker, got %+v", resp.Roles)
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

func TestGetRoles_ReportsCapabilitiesAndCanUpdate(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = rbacv1.AddToScheme(scheme)
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	cs := k8sfake.NewSimpleClientset()
	cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		attr := sar.Spec.ResourceAttributes
		allowed := attr.Verb == "escalate" && attr.Resource == "roles" && attr.Namespace == "team-a"
		return true, &authzv1.SubjectAccessReview{
			Spec:   sar.Spec,
			Status: authzv1.SubjectAccessReviewStatus{Allowed: allowed},
		}, nil
	})
	h := NewAccessHandler(kubeClient, cs, true, nil)
	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/access/roles", h.GetRoles)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/team-a/access/roles?resource=jobs&name=job-1", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey, &authmiddleware.UserInfo{Username: "alice"}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp types.AccessRolesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !resp.OperatorGrantAny {
		t.Fatalf("expected OperatorGrantAny=true")
	}
	if !resp.CanEscalateRole {
		t.Fatalf("expected CanEscalateRole=true")
	}
	if resp.CanEscalateClusterRole {
		t.Fatalf("expected CanEscalateClusterRole=false")
	}
	if resp.CanUpdate == nil || *resp.CanUpdate {
		t.Fatalf("expected CanUpdate=false, got %v", resp.CanUpdate)
	}
}

func TestGetDiscovery_ReturnsSortedGroupsAndResources(t *testing.T) {
	scheme := runtime.NewScheme()
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	cs := k8sfake.NewSimpleClientset()
	cs.Fake.Resources = []*metav1.APIResourceList{
		{
			GroupVersion: "apps/v1",
			APIResources: []metav1.APIResource{
				{Name: "deployments", Namespaced: true, Verbs: metav1.Verbs{"list", "get"}},
			},
		},
		{
			GroupVersion: "v1",
			APIResources: []metav1.APIResource{
				{Name: "pods", Namespaced: true, Verbs: metav1.Verbs{"watch", "get", "list"}},
				{Name: "configmaps", Namespaced: true, Verbs: metav1.Verbs{"get"}},
			},
		},
	}

	h := NewAccessHandler(kubeClient, cs, false, nil)
	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/access/discovery", h.GetDiscovery)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/team-a/access/discovery", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp types.AccessDiscoveryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Groups) != 2 || resp.Groups[0].Name != "" || resp.Groups[1].Name != "apps" {
		t.Fatalf("unexpected groups: %+v", resp.Groups)
	}
	if len(resp.Groups[0].Resources) != 2 || resp.Groups[0].Resources[0].Name != "configmaps" || resp.Groups[0].Resources[1].Name != "pods" {
		t.Fatalf("unexpected core resources: %+v", resp.Groups[0].Resources)
	}
}

func TestJobUpdateAccess_GenerationConflictAndStatusUpdate(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	runningJob := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "running-job", Namespace: "team-a", ResourceVersion: "12", Generation: 2},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	doneJob := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "done-job", Namespace: "team-a", ResourceVersion: "20", Generation: 3},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted},
	}
	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(runningJob, doneJob).Build()
	h := NewJobHandler(kubeClient)

	r := chi.NewRouter()
	r.Put("/api/v1/namespaces/{namespace}/jobs/{name}/access", h.UpdateAccess)

	genPtr := func(v int64) *int64 { return &v }
	sampleAccess := &kubeadpv1alpha1.AccessSpec{Roles: []kubeadpv1alpha1.AccessRole{{Kind: "Role", Name: "editor", Namespace: "team-a"}}}

	// Missing generation returns 400 Bad Request.
	missingBody, _ := json.Marshal(types.UpdateAccessRequest{Access: sampleAccess})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/namespaces/team-a/jobs/running-job/access", bytes.NewReader(missingBody)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing generation status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}

	// Stale generation returns 409 Conflict without overwriting.
	staleBody, _ := json.Marshal(types.UpdateAccessRequest{
		Generation: genPtr(1),
		Access:     sampleAccess,
	})
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/namespaces/team-a/jobs/running-job/access", bytes.NewReader(staleBody)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale generation status = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}

	// Finished job returns 409 Conflict.
	doneBody, _ := json.Marshal(types.UpdateAccessRequest{
		Generation: genPtr(3),
		Access:     sampleAccess,
	})
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/namespaces/team-a/jobs/done-job/access", bytes.NewReader(doneBody)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("finished job update status = %d, want 409; body = %s", rec.Code, rec.Body.String())
	}

	// Status update changed resourceVersion (10 -> 12) while generation stayed 2: succeeds!
	okBody, _ := json.Marshal(types.UpdateAccessRequest{
		Generation: genPtr(2),
		Access:     sampleAccess,
	})
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/namespaces/team-a/jobs/running-job/access", bytes.NewReader(okBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid update after status change got %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var updated types.JobResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if updated.Generation != 2 {
		t.Fatalf("expected generation 2 in response, got %d", updated.Generation)
	}
}
