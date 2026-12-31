// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/cjblackout/kubeadp/internal/server/types"
)

type fakeWidgetSpec struct {
	Color   string `json:"color,omitempty"`
	Suspend bool   `json:"suspend,omitempty"`
}

type fakeWidget struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              fakeWidgetSpec `json:"spec,omitempty"`
}

func (w *fakeWidget) DeepCopyObject() runtime.Object {
	if w == nil {
		return nil
	}
	cp := *w
	w.ObjectMeta.DeepCopyInto(&cp.ObjectMeta)
	return &cp
}

type fakeWidgetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []fakeWidget `json:"items"`
}

func (l *fakeWidgetList) DeepCopyObject() runtime.Object {
	if l == nil {
		return nil
	}
	cp := *l
	l.ListMeta.DeepCopyInto(&cp.ListMeta)
	if l.Items != nil {
		cp.Items = make([]fakeWidget, len(l.Items))
		for i := range l.Items {
			cp.Items[i] = *l.Items[i].DeepCopyObject().(*fakeWidget)
		}
	}
	return &cp
}

type fakeWidgetResp struct {
	Name      string          `json:"name"`
	Namespace string          `json:"namespace"`
	Color     string          `json:"color"`
	Suspend   bool            `json:"suspend"`
	Enriched  bool            `json:"enriched,omitempty"`
	Spec      *fakeWidgetSpec `json:"spec,omitempty"`
}

type fakeWidgetListResp struct {
	Widgets    []fakeWidgetResp  `json:"widgets"`
	Total      int               `json:"total"`
	Pagination *types.Pagination `json:"pagination,omitempty"`
}

type fakeWidgetKind struct {
	refuseEdit    bool
	blockSuspend  bool
	blockDelete   bool
	suspendNotice bool
}

func (fakeWidgetKind) KindName() string        { return "Widget" }
func (fakeWidgetKind) FilterAndPaginate() bool { return true }
func (fakeWidgetKind) UseResourceOutput() bool { return true }

func (fakeWidgetKind) NewList() (client.ObjectList, func() []fakeWidget) {
	l := &fakeWidgetList{}
	return l, func() []fakeWidget { return l.Items }
}

func (fakeWidgetKind) ToResp(w *fakeWidget, withSpec bool) fakeWidgetResp {
	r := fakeWidgetResp{
		Name:      w.Name,
		Namespace: w.Namespace,
		Color:     w.Spec.Color,
		Suspend:   w.Spec.Suspend,
	}
	if withSpec {
		sp := w.Spec
		r.Spec = &sp
	}
	return r
}

func (fakeWidgetKind) WrapList(items []fakeWidgetResp, total int, p *types.Pagination) any {
	return fakeWidgetListResp{Widgets: items, Total: total, Pagination: p}
}

func (fakeWidgetKind) EnrichList(_ context.Context, _ client.Client, _ string, _ []fakeWidget, out []fakeWidgetResp) {
	for i := range out {
		out[i].Enriched = true
	}
}

func (fakeWidgetKind) EnrichGet(_ context.Context, _ client.Client, _ *fakeWidget, resp *fakeWidgetResp) {
	resp.Enriched = true
}

func (k fakeWidgetKind) RefuseEdit(w http.ResponseWriter) bool {
	if k.refuseEdit {
		writeError(w, http.StatusForbidden, "edit_disabled", "edits refused")
		return true
	}
	return false
}

func (fakeWidgetKind) ValidateCreate(w http.ResponseWriter, obj *fakeWidget) bool {
	if obj.Spec.Color == "invisible" {
		writeError(w, http.StatusBadRequest, "invalid_color", "color cannot be invisible")
		return false
	}
	return true
}

func (fakeWidgetKind) SetSuspend(obj *fakeWidget, suspend bool) { obj.Spec.Suspend = suspend }

func (k fakeWidgetKind) BeforeSuspend(_ context.Context, _ client.Client, w http.ResponseWriter, _, _ string, suspend bool) bool {
	if suspend && k.blockSuspend {
		writeError(w, http.StatusConflict, "cannot_suspend", "widget busy")
		return false
	}
	return true
}

func (k fakeWidgetKind) AfterSuspend(resp *fakeWidgetResp, _ bool) {
	if k.suspendNotice {
		resp.Enriched = true
	}
}

func (k fakeWidgetKind) BeforeDelete(_ context.Context, _ client.Client, w http.ResponseWriter, _, _ string) bool {
	if k.blockDelete {
		writeError(w, http.StatusConflict, "in_use", "widget still referenced")
		return false
	}
	return true
}

func newFakeWidgetRouter(t *testing.T, k fakeWidgetKind, objs ...client.Object) (*chi.Mux, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	gv := schema.GroupVersion{Group: "example.io", Version: "v1alpha1"}
	scheme.AddKnownTypes(gv, &fakeWidget{}, &fakeWidgetList{})
	metav1.AddToGroupVersion(scheme, gv)

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	h := newObjectHandler(c, k)

	r := chi.NewRouter()
	r.Get("/api/v1/widgets", h.ListAll)
	r.Get("/api/v1/namespaces/{namespace}/widgets", h.List)
	r.Post("/api/v1/namespaces/{namespace}/widgets", h.Create)
	r.Get("/api/v1/namespaces/{namespace}/widgets/{name}", h.Get)
	r.Put("/api/v1/namespaces/{namespace}/widgets/{name}", h.Update)
	r.Patch("/api/v1/namespaces/{namespace}/widgets/{name}", h.Patch)
	r.Delete("/api/v1/namespaces/{namespace}/widgets/{name}", h.Delete)
	r.Post("/api/v1/namespaces/{namespace}/widgets/{name}/suspend", h.Suspend)
	r.Post("/api/v1/namespaces/{namespace}/widgets/{name}/resume", h.Resume)
	return r, c
}

func doWidgetReq(r http.Handler, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestObjectHandler_AllRoutesWithMadeUpKind(t *testing.T) {
	now := metav1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	seed := []client.Object{
		&fakeWidget{
			ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "ns-a", CreationTimestamp: now},
			Spec:       fakeWidgetSpec{Color: "blue"},
		},
		&fakeWidget{
			ObjectMeta: metav1.ObjectMeta{Name: "beta", Namespace: "ns-b", CreationTimestamp: metav1.NewTime(now.Add(time.Minute))},
			Spec:       fakeWidgetSpec{Color: "green"},
		},
	}

	router, _ := newFakeWidgetRouter(t, fakeWidgetKind{suspendNotice: true}, seed...)

	// ListAll returns both namespaces and runs EnrichList.
	w := doWidgetReq(router, http.MethodGet, "/api/v1/widgets", "")
	if w.Code != http.StatusOK {
		t.Fatalf("ListAll: want 200, got %d: %s", w.Code, w.Body.String())
	}
	var all fakeWidgetListResp
	if err := json.Unmarshal(w.Body.Bytes(), &all); err != nil {
		t.Fatalf("ListAll decode: %v", err)
	}
	if all.Total != 2 || len(all.Widgets) != 2 || !all.Widgets[0].Enriched {
		t.Fatalf("ListAll unexpected response: %+v", all)
	}

	// List filters by namespace and name.
	w = doWidgetReq(router, http.MethodGet, "/api/v1/namespaces/ns-a/widgets?name=alp", "")
	if w.Code != http.StatusOK {
		t.Fatalf("List: want 200, got %d: %s", w.Code, w.Body.String())
	}
	var nsList fakeWidgetListResp
	if err := json.Unmarshal(w.Body.Bytes(), &nsList); err != nil {
		t.Fatalf("List decode: %v", err)
	}
	if nsList.Total != 1 || nsList.Widgets[0].Name != "alpha" {
		t.Fatalf("List unexpected response: %+v", nsList)
	}

	// Create validates via ValidateCreate and creates a new object.
	w = doWidgetReq(router, http.MethodPost, "/api/v1/namespaces/ns-a/widgets", `{"metadata":{"name":"bad"},"spec":{"color":"invisible"}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("Create invalid: want 400, got %d: %s", w.Code, w.Body.String())
	}
	w = doWidgetReq(router, http.MethodPost, "/api/v1/namespaces/ns-a/widgets", `{"metadata":{"name":"gamma"},"spec":{"color":"red"}}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("Create: want 201, got %d: %s", w.Code, w.Body.String())
	}
	// Duplicate Create returns 409.
	w = doWidgetReq(router, http.MethodPost, "/api/v1/namespaces/ns-a/widgets", `{"metadata":{"name":"gamma"},"spec":{"color":"red"}}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("Create duplicate: want 409, got %d: %s", w.Code, w.Body.String())
	}

	// Get returns enriched response with spec; missing returns 404.
	w = doWidgetReq(router, http.MethodGet, "/api/v1/namespaces/ns-a/widgets/gamma", "")
	if w.Code != http.StatusOK {
		t.Fatalf("Get: want 200, got %d: %s", w.Code, w.Body.String())
	}
	var got fakeWidgetResp
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("Get decode: %v", err)
	}
	if !got.Enriched || got.Spec == nil || got.Spec.Color != "red" {
		t.Fatalf("Get unexpected response: %+v", got)
	}
	w = doWidgetReq(router, http.MethodGet, "/api/v1/namespaces/ns-a/widgets/missing", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("Get missing: want 404, got %d: %s", w.Code, w.Body.String())
	}

	// Update replaces spec.
	w = doWidgetReq(router, http.MethodPut, "/api/v1/namespaces/ns-a/widgets/gamma", `{"metadata":{"name":"gamma"},"spec":{"color":"yellow"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Update: want 200, got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("Update decode: %v", err)
	}
	if got.Color != "yellow" {
		t.Fatalf("Update color: want yellow, got %q", got.Color)
	}

	// Patch merges partial spec.
	w = doWidgetReq(router, http.MethodPatch, "/api/v1/namespaces/ns-a/widgets/gamma", `{"spec":{"color":"purple"}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("Patch: want 200, got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("Patch decode: %v", err)
	}
	if got.Color != "purple" || got.Spec == nil {
		t.Fatalf("Patch unexpected response: %+v", got)
	}

	// Suspend and Resume toggle spec.suspend and run AfterSuspend.
	w = doWidgetReq(router, http.MethodPost, "/api/v1/namespaces/ns-a/widgets/gamma/suspend", "")
	if w.Code != http.StatusOK {
		t.Fatalf("Suspend: want 200, got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("Suspend decode: %v", err)
	}
	if !got.Suspend || !got.Enriched {
		t.Fatalf("Suspend unexpected response: %+v", got)
	}
	w = doWidgetReq(router, http.MethodPost, "/api/v1/namespaces/ns-a/widgets/gamma/resume", "")
	if w.Code != http.StatusOK {
		t.Fatalf("Resume: want 200, got %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("Resume decode: %v", err)
	}
	if got.Suspend {
		t.Fatalf("Resume unexpected response: %+v", got)
	}

	// Delete removes object.
	w = doWidgetReq(router, http.MethodDelete, "/api/v1/namespaces/ns-a/widgets/gamma", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("Delete: want 204, got %d: %s", w.Code, w.Body.String())
	}
}

func TestObjectHandler_Guards(t *testing.T) {
	seed := &fakeWidget{
		ObjectMeta: metav1.ObjectMeta{Name: "guarded", Namespace: "ns-a", Generation: 3},
		Spec:       fakeWidgetSpec{Color: "blue"},
	}

	router, _ := newFakeWidgetRouter(t, fakeWidgetKind{refuseEdit: true, blockSuspend: true, blockDelete: true}, seed)

	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/api/v1/namespaces/ns-a/widgets", `{"metadata":{"name":"x"}}`, http.StatusForbidden},
		{http.MethodPut, "/api/v1/namespaces/ns-a/widgets/guarded", `{"metadata":{"name":"guarded"}}`, http.StatusForbidden},
		{http.MethodDelete, "/api/v1/namespaces/ns-a/widgets/guarded", "", http.StatusForbidden},
		{http.MethodPost, "/api/v1/namespaces/ns-a/widgets/guarded/suspend", "", http.StatusConflict},
	} {
		w := doWidgetReq(router, tc.method, tc.path, tc.body)
		if w.Code != tc.want {
			t.Fatalf("%s %s: want %d, got %d: %s", tc.method, tc.path, tc.want, w.Code, w.Body.String())
		}
	}

	// DeleteGuard without EditGuard returns 409.
	delRouter, _ := newFakeWidgetRouter(t, fakeWidgetKind{blockDelete: true}, seed)
	w := doWidgetReq(delRouter, http.MethodDelete, "/api/v1/namespaces/ns-a/widgets/guarded", "")
	if w.Code != http.StatusConflict {
		t.Fatalf("DeleteGuard: want 409, got %d: %s", w.Code, w.Body.String())
	}

	// Stale generation returns 409 Conflict.
	updRouter, _ := newFakeWidgetRouter(t, fakeWidgetKind{}, seed)
	w = doWidgetReq(updRouter, http.MethodPut, "/api/v1/namespaces/ns-a/widgets/guarded", `{"metadata":{"name":"guarded","generation":1},"spec":{"color":"red"}}`)
	if w.Code != http.StatusConflict {
		t.Fatalf("Stale generation: want 409, got %d: %s", w.Code, w.Body.String())
	}
}
