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
	"strings"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

type (
	ClientContextKey    struct{} // context key for the impersonated controller-runtime client
	ClientsetContextKey struct{} // context key for the impersonated Kubernetes clientset
	objPtr[T any]       interface {
		*T
		client.Object
	}
	// KindSpec describes one Kubernetes resource served by ObjectHandler.
	KindSpec[T, L any, P objPtr[T]] struct {
		Kind, PatchKind, NameParam, NotFoundDetail string
		FixedKey                                   *client.ObjectKey
		FilterPaginate, SortByName, ResourceOutput bool
		CheckGen, ExplicitNotFound                 bool
		RefuseEdit                                 func(http.ResponseWriter) bool
		Items                                      func(*L) []T
		ToResp                                     func(P, bool) any
		WrapList                                   func([]any, int, *types.Pagination) any
		EnrichList                                 func(context.Context, client.Client, string, []T, []any)
		EnrichGet                                  func(context.Context, client.Client, P, any)
		GetErr                                     func(http.ResponseWriter, string, error) bool
		ValidateCreate                             func(http.ResponseWriter, P) bool
		ValidateUpdate                             func(http.ResponseWriter, *http.Request, client.Client, P) bool
		BeforeDelete                               func(context.Context, client.Client, http.ResponseWriter, string, string) bool
		DecodeCreate                               func(http.ResponseWriter, *http.Request, string) (P, bool)
		DecodeUpdate                               func(http.ResponseWriter, *http.Request, P) (func(), bool)
		SetSuspend                                 func(P, bool)
		BeforeSuspend                              func(context.Context, client.Client, http.ResponseWriter, string, string, bool) bool
		AfterSuspend                               func(any, bool)
	}
	// ObjectHandler implements standard CRUD and suspend endpoints for a resource kind.
	ObjectHandler[T, L any, P objPtr[T]] struct {
		defaultClient client.Client
		spec          KindSpec[T, L, P]
	}
	specPatchRequest struct {
		Generation int64          `json:"generation,omitempty"`
		Spec       map[string]any `json:"spec"`
	}
)

const maxManifestBytes = 1 << 20

// conflictBackoff spans ~2s so a reread after conflict sees a fresh cache.
var conflictBackoff = wait.Backoff{Steps: 6, Duration: 20 * time.Millisecond, Factor: 3, Jitter: 0.1}

func newObj[T, L any, P objPtr[T]](c client.Client, spec KindSpec[T, L, P]) ObjectHandler[T, L, P] {
	return ObjectHandler[T, L, P]{defaultClient: c, spec: spec}
}

func (h *ObjectHandler[T, L, P]) getClient(ctx context.Context) client.Client {
	return clientFromContext(ctx, h.defaultClient)
}

func (h *ObjectHandler[T, L, P]) key(r *http.Request) (string, string, client.ObjectKey) {
	if h.spec.FixedKey != nil {
		return h.spec.FixedKey.Namespace, h.spec.FixedKey.Name, *h.spec.FixedKey
	}
	param := h.spec.NameParam
	if param == "" {
		param = "name"
	}
	ns, name := chi.URLParam(r, "namespace"), chi.URLParam(r, param)
	return ns, name, client.ObjectKey{Namespace: ns, Name: name}
}

func (h *ObjectHandler[T, L, P]) get(w http.ResponseWriter, r *http.Request, k8s client.Client, key client.ObjectKey) (P, bool) {
	obj := P(new(T))
	if err := k8s.Get(r.Context(), key, obj); err != nil {
		if h.spec.GetErr != nil && h.spec.GetErr(w, key.Name, err) {
			return nil, false
		}
		if h.spec.ExplicitNotFound && apierrors.IsNotFound(err) {
			detail := h.spec.NotFoundDetail
			if detail == "" {
				detail = err.Error()
			}
			writeError(w, http.StatusNotFound, h.spec.Kind+" not found", detail)
			return nil, false
		}
		writeK8sError(w, "Failed to get "+h.spec.Kind, err)
		return nil, false
	}
	return obj, true
}

func (h *ObjectHandler[T, L, P]) writeOut(w http.ResponseWriter, r *http.Request, obj P, resp any) {
	if h.spec.ResourceOutput {
		writeResourceOutput(w, r, http.StatusOK, obj, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *ObjectHandler[T, L, P]) ListAll(w http.ResponseWriter, r *http.Request) { h.list(w, r, "") }
func (h *ObjectHandler[T, L, P]) List(w http.ResponseWriter, r *http.Request) {
	h.list(w, r, chi.URLParam(r, "namespace"))
}
func (h *ObjectHandler[T, L, P]) Suspend(w http.ResponseWriter, r *http.Request) {
	h.setSuspend(w, r, true)
}
func (h *ObjectHandler[T, L, P]) Resume(w http.ResponseWriter, r *http.Request) {
	h.setSuspend(w, r, false)
}

func (h *ObjectHandler[T, L, P]) list(w http.ResponseWriter, r *http.Request, ns string) {
	ctx, k8s := r.Context(), h.getClient(r.Context())
	var list L
	var opts *FilterOptions
	var page *types.Pagination
	var listOpts []client.ListOption
	if h.spec.FilterPaginate {
		var err error
		if opts, err = ParseFilterOptions(r); err != nil {
			writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
			return
		}
		listOpts = BuildListOptions(ns, opts)
	} else if ns != "" {
		listOpts = []client.ListOption{client.InNamespace(ns)}
	}
	if err := k8s.List(ctx, any(&list).(client.ObjectList), listOpts...); err != nil {
		writeK8sError(w, "Failed to list "+h.spec.Kind, err)
		return
	}
	items := h.spec.Items(&list)
	total := len(items)
	if h.spec.FilterPaginate {
		filtered := items[:0]
		for _, it := range items {
			if MatchesNameFilter(P(&it).GetName(), opts.Name) {
				filtered = append(filtered, it)
			}
		}
		sort.Slice(filtered, func(i, j int) bool {
			ti, tj := P(&filtered[i]).GetCreationTimestamp(), P(&filtered[j]).GetCreationTimestamp()
			if opts.SortOrder == "asc" {
				return ti.Before(&tj)
			}
			return tj.Before(&ti)
		})
		items, total, page = paginateSlice(filtered, opts)
	} else if h.spec.SortByName {
		sort.Slice(items, func(i, j int) bool { return P(&items[i]).GetName() < P(&items[j]).GetName() })
	}
	out := make([]any, 0, len(items))
	for i := range items {
		out = append(out, h.spec.ToResp(P(&items[i]), false))
	}
	if h.spec.EnrichList != nil {
		h.spec.EnrichList(ctx, k8s, ns, items, out)
	}
	writeJSON(w, http.StatusOK, h.spec.WrapList(out, total, page))
}

func (h *ObjectHandler[T, L, P]) Get(w http.ResponseWriter, r *http.Request) {
	_, _, key := h.key(r)
	k8s := h.getClient(r.Context())
	obj, ok := h.get(w, r, k8s, key)
	if !ok {
		return
	}
	resp := h.spec.ToResp(obj, true)
	if h.spec.EnrichGet != nil {
		h.spec.EnrichGet(r.Context(), k8s, obj, resp)
	}
	h.writeOut(w, r, obj, resp)
}

func (h *ObjectHandler[T, L, P]) Create(w http.ResponseWriter, r *http.Request) {
	if h.spec.RefuseEdit != nil && h.spec.RefuseEdit(w) {
		return
	}
	ns := chi.URLParam(r, "namespace")
	var obj P
	var ok bool
	if h.spec.DecodeCreate != nil {
		if obj, ok = h.spec.DecodeCreate(w, r, ns); !ok {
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
	if h.spec.ValidateCreate != nil && !h.spec.ValidateCreate(w, obj) {
		return
	}
	if err := h.getClient(r.Context()).Create(r.Context(), obj); err != nil {
		if h.spec.ExplicitNotFound && apierrors.IsAlreadyExists(err) {
			writeError(w, http.StatusConflict, h.spec.Kind+" already exists", err.Error())
			return
		}
		writeK8sError(w, "Failed to create "+h.spec.Kind, err)
		return
	}
	writeJSON(w, http.StatusCreated, h.spec.ToResp(obj, false))
}

func (h *ObjectHandler[T, L, P]) Update(w http.ResponseWriter, r *http.Request) {
	if h.spec.RefuseEdit != nil && h.spec.RefuseEdit(w) {
		return
	}
	_, _, key := h.key(r)
	k8s := h.getClient(r.Context())
	var existing P
	var apply func()
	var ok bool
	if h.spec.DecodeUpdate != nil {
		if existing, ok = h.get(w, r, k8s, key); !ok {
			return
		}
		if apply, ok = h.spec.DecodeUpdate(w, r, existing); !ok {
			return
		}
	} else {
		submitted := P(new(T))
		if !decodeManifest(w, r, submitted) {
			return
		}
		if existing, ok = h.get(w, r, k8s, key); !ok {
			return
		}
		if h.spec.CheckGen && checkConflict(w, submitted.GetGeneration(), existing.GetGeneration(), strings.ToLower(h.spec.Kind)) {
			return
		}
		if h.spec.ValidateUpdate != nil && !h.spec.ValidateUpdate(w, r, k8s, submitted) {
			return
		}
		specField := reflect.ValueOf(submitted).Elem().FieldByName("Spec")
		apply = func() { reflect.ValueOf(existing).Elem().FieldByName("Spec").Set(specField) }
	}
	if err := updateSpec(r.Context(), k8s, existing, apply); err != nil {
		writeK8sError(w, "Failed to update "+h.spec.Kind, err)
		return
	}
	h.writeOut(w, r, existing, h.spec.ToResp(existing, false))
}

func (h *ObjectHandler[T, L, P]) Patch(w http.ResponseWriter, r *http.Request) {
	_, _, key := h.key(r)
	pk := h.spec.PatchKind
	if pk == "" {
		pk = h.spec.Kind
	}
	if obj, ok := applySpecPatch[T, P](w, r, h.getClient(r.Context()), pk, key, h.spec.ValidateUpdate); ok {
		h.writeOut(w, r, obj, h.spec.ToResp(obj, true))
	}
}

func (h *ObjectHandler[T, L, P]) Delete(w http.ResponseWriter, r *http.Request) {
	if h.spec.RefuseEdit != nil && h.spec.RefuseEdit(w) {
		return
	}
	ns, name, key := h.key(r)
	k8s := h.getClient(r.Context())
	if h.spec.BeforeDelete != nil && !h.spec.BeforeDelete(r.Context(), k8s, w, ns, name) {
		return
	}
	obj, ok := h.get(w, r, k8s, key)
	if !ok {
		return
	}
	if err := k8s.Delete(r.Context(), obj); err != nil {
		writeK8sError(w, "Failed to delete "+h.spec.Kind, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *ObjectHandler[T, L, P]) setSuspend(w http.ResponseWriter, r *http.Request, suspend bool) {
	ns, name, key := h.key(r)
	k8s := h.getClient(r.Context())
	obj, ok := h.get(w, r, k8s, key)
	if !ok || (h.spec.BeforeSuspend != nil && !h.spec.BeforeSuspend(r.Context(), k8s, w, ns, name, suspend)) {
		return
	}
	if err := updateField(r.Context(), k8s, obj, func() { h.spec.SetSuspend(obj, suspend) }); err != nil {
		writeK8sError(w, "Failed to update "+h.spec.Kind, err)
		return
	}
	resp := h.spec.ToResp(obj, false)
	if h.spec.AfterSuspend != nil {
		h.spec.AfterSuspend(resp, suspend)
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

func referencingAgents(ctx context.Context, k8s client.Client, w http.ResponseWriter, ns, errMsg string, match func(*kubeadpv1alpha1.Agent) bool) ([]string, bool) {
	var agents kubeadpv1alpha1.AgentList
	if err := k8s.List(ctx, &agents, client.InNamespace(ns)); err != nil {
		writeK8sError(w, errMsg, err)
		return nil, false
	}
	var names []string
	for i := range agents.Items {
		if match(&agents.Items[i]) {
			names = append(names, agents.Items[i].Name)
		}
	}
	return names, true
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

func castSlice[R any](items []any) []R {
	out := make([]R, 0, len(items))
	for _, it := range items {
		out = append(out, it.(R))
	}
	return out
}

func paginateSlice[T any](items []T, opts *FilterOptions) ([]T, int, *types.Pagination) {
	total := len(items)
	start := min(opts.Offset, total)
	end := min(start+opts.Limit, total)
	return items[start:end], total, &types.Pagination{Limit: opts.Limit, Offset: opts.Offset, TotalCount: total, HasMore: end < total}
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

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, errTitle string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxManifestBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, errTitle, err.Error())
		return false
	}
	return true
}

func patchSpec[T any, P objPtr[T]](w http.ResponseWriter, r *http.Request, c client.Client, kind string) (P, bool) {
	return patchSpecValidated[T, P](w, r, c, kind, nil)
}

func patchSpecValidated[T any, P objPtr[T]](w http.ResponseWriter, r *http.Request, c client.Client, kind string, validate func(http.ResponseWriter, *http.Request, client.Client, P) bool) (P, bool) {
	return applySpecPatch[T, P](w, r, c, kind, client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}, validate)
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
	if err := updateSpec(r.Context(), c, next, func() { reflect.ValueOf(next).Elem().FieldByName("Spec").Set(changed) }); err != nil {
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
	key, gen, reread := client.ObjectKeyFromObject(obj), obj.GetGeneration(), false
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

func rawExtensionToMap(raw *runtime.RawExtension) map[string]interface{} {
	if raw == nil || len(raw.Raw) == 0 {
		return nil
	}
	var m map[string]interface{}
	if json.Unmarshal(raw.Raw, &m) != nil {
		return nil
	}
	return m
}

func pluginsToInfo(plugins []kubeadpv1alpha1.PluginSpec) []types.PluginInfo {
	if len(plugins) == 0 {
		return nil
	}
	out := make([]types.PluginInfo, 0, len(plugins))
	for _, p := range plugins {
		out = append(out, types.PluginInfo{Name: p.Name, Target: string(p.Target), Options: rawExtensionToMap(p.Options)})
	}
	return out
}

func updatePolicyToInfo(policy *kubeadpv1alpha1.UpdatePolicy) *types.UpdatePolicyInfo {
	if policy == nil {
		return nil
	}
	info := &types.UpdatePolicyInfo{}
	if policy.MaxWait != nil {
		info.MaxWait = policy.MaxWait.Duration.String()
	}
	return info
}
