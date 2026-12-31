// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"sort"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// conflictBackoff spans about two seconds: the read that follows a conflict may
// come from a cache that does not have the other write yet.
var conflictBackoff = wait.Backoff{Steps: 6, Duration: 20 * time.Millisecond, Factor: 3, Jitter: 0.1}

// updateField writes a change of single fields to obj, an object that was read
// before. The controller writes to the same objects all the time; after a
// conflict the object is read again and set is applied to what is there now.
func updateField(ctx context.Context, c client.Client, obj client.Object, set func()) error {
	return updateObject(ctx, c, obj, false, set)
}

// updateSpec replaces the spec of obj, an object that was read before. A write
// of the controller to status or metadata is no reason to refuse the change; a
// spec that somebody else changed in the meantime stays a conflict.
func updateSpec(ctx context.Context, c client.Client, obj client.Object, set func()) error {
	return updateObject(ctx, c, obj, true, set)
}

func updateObject(ctx context.Context, c client.Client, obj client.Object, sameSpec bool, set func()) error {
	key, generation := client.ObjectKeyFromObject(obj), obj.GetGeneration()
	reread := false
	var changed error
	err := retry.RetryOnConflict(conflictBackoff, func() error {
		if reread {
			reflect.ValueOf(obj).Elem().SetZero()
			if err := c.Get(ctx, key, obj); err != nil {
				return err
			}
			if sameSpec && obj.GetGeneration() != generation {
				changed = apierrors.NewConflict(schema.GroupResource{Group: "kubeadp.io"}, key.Name,
					errors.New("it was modified by another user, reload and try again"))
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

// listPage holds the paginated slice and metadata produced by filterSortPaginate.
type listPage[T any] struct {
	Items      []T
	Total      int
	Pagination *types.Pagination
}

// filterSortPaginate filters items by name, sorts by CreationTimestamp, and
// slices according to filterOpts. It is shared by List and ListAll across all
// Kubernetes object handlers.
func filterSortPaginate[T any](
	items []T,
	filterOpts *FilterOptions,
	getMeta func(*T) (name string, created metav1.Time),
	extraFilter func(*T) bool,
) listPage[T] {
	filtered := make([]T, 0, len(items))
	for i := range items {
		if extraFilter != nil {
			if !extraFilter(&items[i]) {
				continue
			}
		} else {
			name, _ := getMeta(&items[i])
			if !MatchesNameFilter(name, filterOpts.Name) {
				continue
			}
		}
		filtered = append(filtered, items[i])
	}

	sort.Slice(filtered, func(i, j int) bool {
		_, ti := getMeta(&filtered[i])
		_, tj := getMeta(&filtered[j])
		if filterOpts.SortOrder == "asc" {
			return ti.Before(&tj)
		}
		return tj.Before(&ti)
	})

	total := len(filtered)
	start := min(filterOpts.Offset, total)
	end := min(start+filterOpts.Limit, total)

	return listPage[T]{
		Items: filtered[start:end],
		Total: total,
		Pagination: &types.Pagination{
			Limit:      filterOpts.Limit,
			Offset:     filterOpts.Offset,
			TotalCount: total,
			HasMore:    end < total,
		},
	}
}

// getK8sObject fetches obj by namespace/name and writes JSON or YAML via
// writeResourceOutput.
func getK8sObject(
	w http.ResponseWriter,
	r *http.Request,
	defaultClient client.Client,
	kind string,
	obj client.Object,
	toResp func(ctx context.Context, k8s client.Client) any,
) {
	ctx := r.Context()
	k8s := clientFromContext(ctx, defaultClient)
	key := client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}
	if err := k8s.Get(ctx, key, obj); err != nil {
		writeK8sError(w, "Failed to get "+kind, err)
		return
	}
	writeResourceOutput(w, r, http.StatusOK, obj, toResp(ctx, k8s))
}

// deleteK8sObject fetches obj by namespace/name, runs an optional beforeDelete
// hook (returning false if it already wrote an HTTP response), deletes obj,
// and writes 204 No Content.
func deleteK8sObject(
	w http.ResponseWriter,
	r *http.Request,
	defaultClient client.Client,
	kind string,
	obj client.Object,
	beforeDelete func(ctx context.Context, k8s client.Client) bool,
) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8s := clientFromContext(ctx, defaultClient)

	if err := k8s.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, obj); err != nil {
		writeK8sError(w, "Failed to get "+kind, err)
		return
	}
	if beforeDelete != nil && !beforeDelete(ctx, k8s) {
		return
	}
	if err := k8s.Delete(ctx, obj); err != nil {
		writeK8sError(w, "Failed to delete "+kind, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// updateRunAccess handles PUT .../jobs/{name}/access and
// PUT .../agentsessions/{name}/access with the same decode, generation guard,
// normalizeAccessSpec, and optimistic-lock update path.
func updateRunAccess(
	w http.ResponseWriter,
	r *http.Request,
	defaultClient client.Client,
	kind string,
	kindLower string,
	obj client.Object,
	check func() error,
	setAccess func(a *kubeadpv1alpha1.AccessSpec),
	toResp func() any,
) {
	var req types.UpdateAccessRequest
	if !decodeJSON(w, r, &req, "Invalid request body") {
		return
	}
	if req.Generation == nil {
		writeError(w, http.StatusBadRequest, "Missing generation", "The current generation is required to update access.")
		return
	}
	ctx := r.Context()
	k8s := clientFromContext(ctx, defaultClient)
	key := client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := k8s.Get(ctx, key, obj); err != nil {
			return err
		}
		if check != nil {
			if err := check(); err != nil {
				return err
			}
		}
		if obj.GetGeneration() != *req.Generation {
			return errGenerationConflict
		}
		setAccess(normalizeAccessSpec(req.Access))
		return k8s.Update(ctx, obj)
	})
	if err != nil {
		if errors.Is(err, errJobFinished) {
			writeError(w, http.StatusConflict, "Job is finished", "Access cannot be changed on a finished job.")
			return
		}
		if errors.Is(err, errGenerationConflict) {
			writeError(w, http.StatusConflict, "Conflict", "This "+kindLower+" was modified by another user. Reload the page and repeat the change.")
			return
		}
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, kind+" not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to update "+kindLower+" access", err)
		return
	}
	writeJSON(w, http.StatusOK, toResp())
}

// createManifestObject decodes a YAML/JSON manifest into obj, validates
// metadata.name, sets Namespace, creates it, and writes 201 JSON.
func createManifestObject(
	w http.ResponseWriter,
	r *http.Request,
	defaultClient client.Client,
	kind string,
	kindLower string,
	obj client.Object,
	toResp func() any,
) {
	namespace := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8s := clientFromContext(ctx, defaultClient)
	if !decodeManifest(w, r, obj) {
		return
	}
	if obj.GetName() == "" {
		writeError(w, http.StatusBadRequest, "metadata.name is required", "")
		return
	}
	obj.SetNamespace(namespace)
	if err := k8s.Create(ctx, obj); err != nil {
		if apierrors.IsAlreadyExists(err) {
			writeError(w, http.StatusConflict, kind+" already exists", err.Error())
			return
		}
		writeK8sError(w, "Failed to create "+kindLower, err)
		return
	}
	writeJSON(w, http.StatusCreated, toResp())
}

// updateManifestObject decodes a YAML/JSON manifest into submitted, fetches
// existing by key, applies copySpec via updateSpec, and writes JSON/YAML via
// writeResourceOutput.
func updateManifestObject(
	w http.ResponseWriter,
	r *http.Request,
	defaultClient client.Client,
	kind string,
	kindLower string,
	key client.ObjectKey,
	notFoundMsg string,
	submitted client.Object,
	existing client.Object,
	copySpec func(),
	toResp func() any,
) {
	ctx := r.Context()
	k8s := clientFromContext(ctx, defaultClient)
	if !decodeManifest(w, r, submitted) {
		return
	}
	if err := k8s.Get(ctx, key, existing); err != nil {
		if apierrors.IsNotFound(err) {
			msg := err.Error()
			if notFoundMsg != "" {
				msg = notFoundMsg
			}
			writeError(w, http.StatusNotFound, kind+" not found", msg)
			return
		}
		writeK8sError(w, "Failed to get "+kindLower, err)
		return
	}
	if err := updateSpec(ctx, k8s, existing, copySpec); err != nil {
		writeK8sError(w, "Failed to update "+kindLower, err)
		return
	}
	writeResourceOutput(w, r, http.StatusOK, existing, toResp())
}
