// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"sort"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/cjblackout/kubeadp/internal/server/types"
)

// ClientContextKey is the context key for the impersonated controller-runtime client.
type ClientContextKey struct{}

// ClientsetContextKey is the context key for the impersonated Kubernetes clientset.
type ClientsetContextKey struct{}

type objPtr[T any] interface {
	*T
	client.Object
}

// Kind is the minimal contract every resource served by ObjectHandler implements.
type Kind[T any, P objPtr[T], R any] interface {
	KindName() string
	ToResp(obj P, withSpec bool) R
}

// ListKind is implemented by resources that support List and ListAll.
type ListKind[T, R any] interface {
	NewList() (client.ObjectList, func() []T)
	WrapList(items []R, total int, page *types.Pagination) any
}

// FilterPaginated marks a list that parses FilterOptions, filters by name,
// sorts by CreationTimestamp, and paginates.
type FilterPaginated interface {
	FilterAndPaginate() bool
}

// NameSorted marks a list that sorts items ascending by metadata.name.
type NameSorted interface {
	SortByName() bool
}

// ListEnricher adds derived fields to converted list responses.
type ListEnricher[T, R any] interface {
	EnrichList(ctx context.Context, k8s client.Client, ns string, items []T, out []R)
}

// GetEnricher adds derived fields to a single converted response.
type GetEnricher[P, R any] interface {
	EnrichGet(ctx context.Context, k8s client.Client, obj P, resp *R)
}

// KeyKind overrides URL parameter lookup (e.g. singleton config or {group} param).
type KeyKind interface {
	ObjectKey(r *http.Request) (ns, name string, key client.ObjectKey)
}

// ErrorTexts overrides default error titles/messages where a resource's REST
// contract differs from the generic "<Kind>" wording.
type ErrorTexts struct {
	List        string
	Get         string
	Create      string
	Update      string
	Delete      string
	ExistsTitle string
	ConflictMsg string
}

// ErrorTextProvider supplies custom ErrorTexts for a kind.
type ErrorTextProvider interface {
	ErrorTexts() ErrorTexts
}

// NotFoundFormatter overrides the default not-found response for an operation
// ("get", "update", "delete", or "suspend").
type NotFoundFormatter interface {
	WriteNotFound(w http.ResponseWriter, op, name string, err error) bool
}

// ResourceOutputter writes Get/Update/Patch responses via writeResourceOutput
// so callers can request YAML output. Resources without it always return JSON.
type ResourceOutputter interface {
	UseResourceOutput() bool
}

// PatchKindNamed overrides the kind noun used in Patch error messages.
type PatchKindNamed interface {
	PatchKind() string
}

// EditGuard refuses mutating requests (Create, Update, Delete).
type EditGuard interface {
	RefuseEdit(w http.ResponseWriter) bool
}

// CreateDecoder decodes a Create request body into a new object.
// Default: strict YAML/JSON manifest decode requiring metadata.name.
type CreateDecoder[P any] interface {
	DecodeCreate(w http.ResponseWriter, r *http.Request, ns string) (P, bool)
}

// CreateValidator validates or defaults a new object before Create.
type CreateValidator[P any] interface {
	ValidateCreate(w http.ResponseWriter, obj P) bool
}

// UpdateDecoder decodes an Update request body and returns a mutator applied on retry.
// Default: strict YAML/JSON manifest decode, generation check, and Spec copy.
type UpdateDecoder[P any] interface {
	DecodeUpdate(w http.ResponseWriter, r *http.Request, existing P) (func(), bool)
}

// UpdateValidator validates an object on Update and Patch.
type UpdateValidator[P any] interface {
	ValidateUpdate(w http.ResponseWriter, r *http.Request, k8s client.Client, obj P) bool
}

// DeleteGuard checks preconditions before deleting an object.
type DeleteGuard interface {
	BeforeDelete(ctx context.Context, k8s client.Client, w http.ResponseWriter, ns, name string) bool
}

// Suspendable enables Suspend and Resume routes.
type Suspendable[P any] interface {
	SetSuspend(obj P, suspend bool)
}

// SuspendGuard checks preconditions before Suspend or Resume.
type SuspendGuard interface {
	BeforeSuspend(ctx context.Context, k8s client.Client, w http.ResponseWriter, ns, name string, suspend bool) bool
}

// SuspendHook updates the response DTO immediately after Suspend or Resume.
type SuspendHook[R any] interface {
	AfterSuspend(resp *R, suspend bool)
}

// ObjectHandler implements standard CRUD and suspend endpoints for a resource kind.
type ObjectHandler[T any, P objPtr[T], R any] struct {
	defaultClient client.Client
	kind          Kind[T, P, R]
}

type specPatchRequest struct {
	Generation int64          `json:"generation,omitempty"`
	Spec       map[string]any `json:"spec"`
}

const maxManifestBytes = 1 << 20

// conflictBackoff spans ~2s so a reread after conflict sees a fresh cache.
var conflictBackoff = wait.Backoff{Steps: 6, Duration: 20 * time.Millisecond, Factor: 3, Jitter: 0.1}

func newObjectHandler[T any, P objPtr[T], R any](c client.Client, k Kind[T, P, R]) ObjectHandler[T, P, R] {
	return ObjectHandler[T, P, R]{defaultClient: c, kind: k}
}

func (h *ObjectHandler[T, P, R]) getClient(ctx context.Context) client.Client {
	return clientFromContext(ctx, h.defaultClient)
}

func (h *ObjectHandler[T, P, R]) key(r *http.Request) (string, string, client.ObjectKey) {
	if kk, ok := h.kind.(KeyKind); ok {
		return kk.ObjectKey(r)
	}
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	return ns, name, client.ObjectKey{Namespace: ns, Name: name}
}

func (h *ObjectHandler[T, P, R]) texts() ErrorTexts {
	k := h.kind.KindName()
	t := ErrorTexts{
		List:        "Failed to list " + k,
		Get:         "Failed to get " + k,
		Create:      "Failed to create " + k,
		Update:      "Failed to update " + k,
		Delete:      "Failed to delete " + k,
		ConflictMsg: "The " + k + " was modified by another user. Reload the page and repeat the change.",
	}
	if p, ok := h.kind.(ErrorTextProvider); ok {
		ov := p.ErrorTexts()
		if ov.List != "" {
			t.List = ov.List
		}
		if ov.Get != "" {
			t.Get = ov.Get
		}
		if ov.Create != "" {
			t.Create = ov.Create
		}
		if ov.Update != "" {
			t.Update = ov.Update
		}
		if ov.Delete != "" {
			t.Delete = ov.Delete
		}
		if ov.ExistsTitle != "" {
			t.ExistsTitle = ov.ExistsTitle
		}
		if ov.ConflictMsg != "" {
			t.ConflictMsg = ov.ConflictMsg
		}
	}
	return t
}

func (h *ObjectHandler[T, P, R]) get(w http.ResponseWriter, r *http.Request, k8s client.Client, key client.ObjectKey, op string) (P, bool) {
	obj := P(new(T))
	if err := k8s.Get(r.Context(), key, obj); err != nil {
		if nf, ok := h.kind.(NotFoundFormatter); ok && nf.WriteNotFound(w, op, key.Name, err) {
			return nil, false
		}
		writeK8sError(w, h.texts().Get, err)
		return nil, false
	}
	return obj, true
}

func (h *ObjectHandler[T, P, R]) writeOut(w http.ResponseWriter, r *http.Request, obj P, resp R) {
	if ro, ok := h.kind.(ResourceOutputter); ok && ro.UseResourceOutput() {
		writeResourceOutput(w, r, http.StatusOK, obj, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *ObjectHandler[T, P, R]) ListAll(w http.ResponseWriter, r *http.Request) {
	h.list(w, r, "")
}

func (h *ObjectHandler[T, P, R]) List(w http.ResponseWriter, r *http.Request) {
	h.list(w, r, chi.URLParam(r, "namespace"))
}

func (h *ObjectHandler[T, P, R]) Suspend(w http.ResponseWriter, r *http.Request) {
	h.setSuspend(w, r, true)
}

func (h *ObjectHandler[T, P, R]) Resume(w http.ResponseWriter, r *http.Request) {
	h.setSuspend(w, r, false)
}

func (h *ObjectHandler[T, P, R]) list(w http.ResponseWriter, r *http.Request, ns string) {
	lk, ok := h.kind.(ListKind[T, R])
	if !ok {
		writeError(w, http.StatusMethodNotAllowed, "List not supported", h.kind.KindName()+" cannot be listed")
		return
	}
	ctx := r.Context()
	k8s := h.getClient(ctx)
	var opts *FilterOptions
	var page *types.Pagination
	var listOpts []client.ListOption
	fp, hasFP := h.kind.(FilterPaginated)
	useFP := hasFP && fp.FilterAndPaginate()
	if useFP {
		var err error
		if opts, err = ParseFilterOptions(r); err != nil {
			writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
			return
		}
		listOpts = BuildListOptions(ns, opts)
	} else if ns != "" {
		listOpts = []client.ListOption{client.InNamespace(ns)}
	}
	listObj, getItems := lk.NewList()
	if err := k8s.List(ctx, listObj, listOpts...); err != nil {
		writeK8sError(w, h.texts().List, err)
		return
	}
	items := getItems()
	total := len(items)
	if useFP {
		filtered := items[:0]
		for _, it := range items {
			if MatchesNameFilter(P(&it).GetName(), opts.Name) {
				filtered = append(filtered, it)
			}
		}
		sort.Slice(filtered, func(i, j int) bool {
			ti := P(&filtered[i]).GetCreationTimestamp()
			tj := P(&filtered[j]).GetCreationTimestamp()
			if opts.SortOrder == "asc" {
				return ti.Before(&tj)
			}
			return tj.Before(&ti)
		})
		items, total, page = paginateSlice(filtered, opts)
	} else if sn, ok := h.kind.(NameSorted); ok && sn.SortByName() {
		sort.Slice(items, func(i, j int) bool {
			return P(&items[i]).GetName() < P(&items[j]).GetName()
		})
	}
	out := make([]R, 0, len(items))
	for i := range items {
		out = append(out, h.kind.ToResp(P(&items[i]), false))
	}
	if le, ok := h.kind.(ListEnricher[T, R]); ok {
		le.EnrichList(ctx, k8s, ns, items, out)
	}
	writeJSON(w, http.StatusOK, lk.WrapList(out, total, page))
}

func (h *ObjectHandler[T, P, R]) Get(w http.ResponseWriter, r *http.Request) {
	_, _, key := h.key(r)
	k8s := h.getClient(r.Context())
	obj, ok := h.get(w, r, k8s, key, "get")
	if !ok {
		return
	}
	resp := h.kind.ToResp(obj, true)
	if ge, ok := h.kind.(GetEnricher[P, R]); ok {
		ge.EnrichGet(r.Context(), k8s, obj, &resp)
	}
	h.writeOut(w, r, obj, resp)
}

func (h *ObjectHandler[T, P, R]) Create(w http.ResponseWriter, r *http.Request) {
	if g, ok := h.kind.(EditGuard); ok && g.RefuseEdit(w) {
		return
	}
	ns := chi.URLParam(r, "namespace")
	var obj P
	var ok bool
	if cd, hasCD := h.kind.(CreateDecoder[P]); hasCD {
		if obj, ok = cd.DecodeCreate(w, r, ns); !ok {
			return
		}
	} else {
		obj = P(new(T))
		if !decodeManifest(w, r, obj) {
			return
		}
		if obj.GetName() == "" {
			writeError(w, http.StatusBadRequest, "metadata.name is required", "")
			return
		}
		obj.SetNamespace(ns)
	}
	if cv, ok := h.kind.(CreateValidator[P]); ok && !cv.ValidateCreate(w, obj) {
		return
	}
	if err := h.getClient(r.Context()).Create(r.Context(), obj); err != nil {
		tx := h.texts()
		if tx.ExistsTitle != "" && apierrors.IsAlreadyExists(err) {
			writeError(w, http.StatusConflict, tx.ExistsTitle, err.Error())
			return
		}
		writeK8sError(w, tx.Create, err)
		return
	}
	writeJSON(w, http.StatusCreated, h.kind.ToResp(obj, false))
}

func (h *ObjectHandler[T, P, R]) Update(w http.ResponseWriter, r *http.Request) {
	if g, ok := h.kind.(EditGuard); ok && g.RefuseEdit(w) {
		return
	}
	_, _, key := h.key(r)
	k8s := h.getClient(r.Context())
	var existing P
	var apply func()
	var ok bool
	if ud, hasUD := h.kind.(UpdateDecoder[P]); hasUD {
		if existing, ok = h.get(w, r, k8s, key, "update"); !ok {
			return
		}
		if apply, ok = ud.DecodeUpdate(w, r, existing); !ok {
			return
		}
	} else {
		submitted := P(new(T))
		if !decodeManifest(w, r, submitted) {
			return
		}
		if existing, ok = h.get(w, r, k8s, key, "update"); !ok {
			return
		}
		if submitted.GetGeneration() > 0 && submitted.GetGeneration() != existing.GetGeneration() {
			writeError(w, http.StatusConflict, "Conflict", h.texts().ConflictMsg)
			return
		}
		if uv, ok := h.kind.(UpdateValidator[P]); ok && !uv.ValidateUpdate(w, r, k8s, submitted) {
			return
		}
		specField := reflect.ValueOf(submitted).Elem().FieldByName("Spec")
		apply = func() {
			reflect.ValueOf(existing).Elem().FieldByName("Spec").Set(specField)
		}
	}
	if err := updateSpec(r.Context(), k8s, existing, apply); err != nil {
		writeK8sError(w, h.texts().Update, err)
		return
	}
	h.writeOut(w, r, existing, h.kind.ToResp(existing, false))
}

func (h *ObjectHandler[T, P, R]) Patch(w http.ResponseWriter, r *http.Request) {
	_, _, key := h.key(r)
	pk := h.kind.KindName()
	if pkn, ok := h.kind.(PatchKindNamed); ok {
		pk = pkn.PatchKind()
	}
	var validate func(http.ResponseWriter, *http.Request, client.Client, P) bool
	if uv, ok := h.kind.(UpdateValidator[P]); ok {
		validate = uv.ValidateUpdate
	}
	if obj, ok := applySpecPatch[T, P](w, r, h.getClient(r.Context()), pk, key, validate); ok {
		h.writeOut(w, r, obj, h.kind.ToResp(obj, true))
	}
}

func (h *ObjectHandler[T, P, R]) Delete(w http.ResponseWriter, r *http.Request) {
	if g, ok := h.kind.(EditGuard); ok && g.RefuseEdit(w) {
		return
	}
	ns, name, key := h.key(r)
	k8s := h.getClient(r.Context())
	if dg, ok := h.kind.(DeleteGuard); ok && !dg.BeforeDelete(r.Context(), k8s, w, ns, name) {
		return
	}
	obj, ok := h.get(w, r, k8s, key, "delete")
	if !ok {
		return
	}
	if err := k8s.Delete(r.Context(), obj); err != nil {
		writeK8sError(w, h.texts().Delete, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *ObjectHandler[T, P, R]) setSuspend(w http.ResponseWriter, r *http.Request, suspend bool) {
	sp, ok := h.kind.(Suspendable[P])
	if !ok {
		writeError(w, http.StatusMethodNotAllowed, "Suspend not supported", h.kind.KindName()+" cannot be suspended")
		return
	}
	ns, name, key := h.key(r)
	k8s := h.getClient(r.Context())
	obj, ok := h.get(w, r, k8s, key, "suspend")
	if !ok {
		return
	}
	if sg, ok := h.kind.(SuspendGuard); ok && !sg.BeforeSuspend(r.Context(), k8s, w, ns, name, suspend) {
		return
	}
	if err := updateField(r.Context(), k8s, obj, func() { sp.SetSuspend(obj, suspend) }); err != nil {
		writeK8sError(w, h.texts().Update, err)
		return
	}
	resp := h.kind.ToResp(obj, false)
	if sh, ok := h.kind.(SuspendHook[R]); ok {
		sh.AfterSuspend(&resp, suspend)
	}
	writeJSON(w, http.StatusOK, resp)
}

func checkConflict(w http.ResponseWriter, got, want int64, noun string) bool {
	if got > 0 && got != want {
		writeError(w, http.StatusConflict, "Conflict", "The "+noun+" was modified by another user. Reload the page and repeat the change.")
		return true
	}
	return false
}

func requireName(w http.ResponseWriter, name, code string) bool {
	if name == "" {
		writeError(w, http.StatusBadRequest, code, "name is required")
		return false
	}
	return true
}

func metaTime(t *metav1.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	v := t.Time
	return &v
}

func setIf[V any](dst **V, src *V) {
	if src != nil {
		*dst = src
	}
}

func setVal[V any](dst, src *V) {
	if src != nil {
		*dst = *src
	}
}

func paginateSlice[T any](items []T, opts *FilterOptions) ([]T, int, *types.Pagination) {
	total := len(items)
	start := min(opts.Offset, total)
	end := min(start+opts.Limit, total)
	return items[start:end], total, &types.Pagination{
		Limit:      opts.Limit,
		Offset:     opts.Offset,
		TotalCount: total,
		HasMore:    end < total,
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, obj any, strict bool) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxManifestBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "Failed to read request body", err.Error())
		return false
	}
	if strict {
		err = yaml.UnmarshalStrict(body, obj)
	} else {
		err = yaml.Unmarshal(body, obj)
	}
	if err != nil {
		title := "Invalid request body"
		if !strict {
			title = "Invalid YAML"
		}
		writeError(w, http.StatusBadRequest, title, err.Error())
		return false
	}
	return true
}

func decodeManifest(w http.ResponseWriter, r *http.Request, obj any) bool {
	return decodeBody(w, r, obj, true)
}

// decodeJSON reads the body of a request and refuses a field it does not know.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, errTitle string) bool {
	return decodeJSONBody(w, r, dst, errTitle, true)
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, errTitle string, strict bool) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxManifestBytes))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, errTitle, err.Error())
		return false
	}
	return true
}

func patchSpec[T any, P objPtr[T]](w http.ResponseWriter, r *http.Request, c client.Client, kind string) (P, bool) {
	return patchSpecValidated[T, P](w, r, c, kind, nil)
}

func patchSpecValidated[T any, P objPtr[T]](w http.ResponseWriter, r *http.Request, c client.Client, kind string, validate func(http.ResponseWriter, *http.Request, client.Client, P) bool) (P, bool) {
	key := client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}
	return applySpecPatch[T, P](w, r, c, kind, key, validate)
}

func applySpecPatch[T any, P objPtr[T]](w http.ResponseWriter, r *http.Request, c client.Client, kind string, key client.ObjectKey, validate func(http.ResponseWriter, *http.Request, client.Client, P) bool) (P, bool) {
	var req specPatchRequest
	if !decodeManifest(w, r, &req) {
		return nil, false
	}
	current := P(new(T))
	if err := c.Get(r.Context(), key, current); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, kind+" not found", err.Error())
		} else {
			writeK8sError(w, "Failed to get "+kind, err)
		}
		return nil, false
	}
	if checkConflict(w, req.Generation, current.GetGeneration(), kind) {
		return nil, false
	}
	merged, err := mergeSpec(current, req.Spec)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid change", err.Error())
		return nil, false
	}
	next := P(new(T))
	if err := yaml.UnmarshalStrict(merged, next); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid change", err.Error())
		return nil, false
	}
	if validate != nil && !validate(w, r, c, next) {
		return nil, false
	}
	spec := reflect.ValueOf(next).Elem().FieldByName("Spec")
	changed := reflect.New(spec.Type()).Elem()
	changed.Set(spec)
	if err := updateSpec(r.Context(), c, next, func() {
		reflect.ValueOf(next).Elem().FieldByName("Spec").Set(changed)
	}); err != nil {
		writeK8sError(w, "Failed to update "+kind, err)
		return nil, false
	}
	return next, true
}

func mergeSpec(current client.Object, spec map[string]any) ([]byte, error) {
	orig, err := json.Marshal(current)
	if err != nil {
		return nil, err
	}
	patch, err := json.Marshal(map[string]any{"spec": spec})
	if err != nil {
		return nil, err
	}
	return jsonpatch.MergePatch(orig, patch)
}

func updateField(ctx context.Context, c client.Client, obj client.Object, set func()) error {
	return updateObject(ctx, c, obj, false, set)
}

func updateSpec(ctx context.Context, c client.Client, obj client.Object, set func()) error {
	return updateObject(ctx, c, obj, true, set)
}

func updateObject(ctx context.Context, c client.Client, obj client.Object, sameSpec bool, set func()) error {
	key := client.ObjectKeyFromObject(obj)
	gen := obj.GetGeneration()
	reread := false
	var changed error
	err := retry.RetryOnConflict(conflictBackoff, func() error {
		if reread {
			reflect.ValueOf(obj).Elem().SetZero()
			if err := c.Get(ctx, key, obj); err != nil {
				return err
			}
			if sameSpec && obj.GetGeneration() != gen {
				changed = apierrors.NewConflict(schema.GroupResource{Group: "kubeadp.io"}, key.Name, errors.New("it was modified by another user, reload and try again"))
				return nil
			}
		}
		reread = true
		set()
		return c.Update(ctx, obj)
	})
	if err == nil {
		err = changed
	}
	return err
}
