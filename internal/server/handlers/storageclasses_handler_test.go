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
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

func newStorageClassTestClientset(allowedVerbs map[string]bool, objs ...runtime.Object) (*fake.Clientset, *int) {
	cs := fake.NewSimpleClientset(objs...)
	listCalls := 0
	cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sar := action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		ra := sar.Spec.ResourceAttributes
		sar.Status.Allowed = ra.Group == "kubeadp.io" && ra.Resource == "agents" && allowedVerbs[ra.Verb]
		return true, sar, nil
	})
	cs.PrependReactor("list", "storageclasses", func(action k8stesting.Action) (bool, runtime.Object, error) {
		listCalls++
		return false, nil, nil
	})
	return cs, &listCalls
}

func performStorageClassesReq(t *testing.T, cs *fake.Clientset, user *authmiddleware.UserInfo) *httptest.ResponseRecorder {
	t.Helper()
	h := NewStorageClassesHandler(cs)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/team-a/storageclasses", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "team-a")
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
	if user != nil {
		ctx = context.WithValue(ctx, authmiddleware.UserInfoKey, user)
	}
	rec := httptest.NewRecorder()
	h.List(rec, req.WithContext(ctx))
	return rec
}

func TestStorageClassesList_WithCreateRight(t *testing.T) {
	cs, listCalls := newStorageClassTestClientset(
		map[string]bool{"create": true},
		&storagev1.StorageClass{
			ObjectMeta:  metav1.ObjectMeta{Name: "standard"},
			Provisioner: "rancher.io/local-path",
		},
		&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "fast",
				Annotations: map[string]string{defaultStorageClassAnnotation: "true"},
			},
			Provisioner: "csi.example.io/fast",
		},
	)
	rec := performStorageClassesReq(t, cs, &authmiddleware.UserInfo{Username: "alice"})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if *listCalls != 1 {
		t.Fatalf("expected 1 list call, got %d", *listCalls)
	}
	var body struct {
		Items []StorageClassInfo `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Items) != 2 {
		t.Fatalf("expected 2 storage classes, got %d", len(body.Items))
	}
	if body.Items[0].Name != "fast" || !body.Items[0].Default || body.Items[0].Provisioner != "csi.example.io/fast" {
		t.Fatalf("unexpected first item: %+v", body.Items[0])
	}
	if body.Items[1].Name != "standard" || body.Items[1].Default || body.Items[1].Provisioner != "rancher.io/local-path" {
		t.Fatalf("unexpected second item: %+v", body.Items[1])
	}
}

func TestStorageClassesList_WithUpdateRightOnly(t *testing.T) {
	cs, listCalls := newStorageClassTestClientset(
		map[string]bool{"update": true},
		&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "legacy-default",
				Annotations: map[string]string{betaDefaultStorageClassAnnotation: "true"},
			},
			Provisioner: "kubernetes.io/no-provisioner",
		},
	)
	rec := performStorageClassesReq(t, cs, &authmiddleware.UserInfo{Username: "bob"})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if *listCalls != 1 {
		t.Fatalf("expected 1 list call, got %d", *listCalls)
	}
	var body struct {
		Items []StorageClassInfo `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Items) != 1 || !body.Items[0].Default {
		t.Fatalf("expected legacy beta default class, got %+v", body.Items)
	}
}

func TestStorageClassesList_WithoutRightForbidden(t *testing.T) {
	cs, listCalls := newStorageClassTestClientset(
		map[string]bool{"list": true, "get": true},
		&storagev1.StorageClass{
			ObjectMeta:  metav1.ObjectMeta{Name: "secret-sc"},
			Provisioner: "csi.example.io/internal",
		},
	)
	rec := performStorageClassesReq(t, cs, &authmiddleware.UserInfo{Username: "viewer"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	if *listCalls != 0 {
		t.Fatalf("expected storage classes NOT to be listed when forbidden, got %d calls", *listCalls)
	}
}
