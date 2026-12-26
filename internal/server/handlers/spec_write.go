// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const maxManifestBytes = 1 << 20

// decodeManifest reads a YAML or JSON resource from the request body. A field
// the API type does not have is refused: it would be dropped silently otherwise.
func decodeManifest(w http.ResponseWriter, r *http.Request, obj any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxManifestBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "Failed to read request body", err.Error())
		return false
	}
	if err := yaml.UnmarshalStrict(body, obj); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return false
	}
	return true
}

// specPatchRequest changes the fields of a spec that are named in it (JSON merge
// patch: null removes a field) and leaves every other field as it is.
type specPatchRequest struct {
	// Generation is the generation the change is based on. When it is set and
	// the resource has a newer one, the change is refused with 409.
	Generation int64          `json:"generation,omitempty"`
	Spec       map[string]any `json:"spec"`
}

// specPatchValidator validates a merged spec before it is persisted. Returning
// false aborts the patch (the validator writes its own error response).
type specPatchValidator[P client.Object] func(w http.ResponseWriter, r *http.Request, c client.Client, next P) bool

// patchSpec applies a specPatchRequest to the resource named in the route.
func patchSpec[T any, P interface {
	*T
	client.Object
}](w http.ResponseWriter, r *http.Request, c client.Client, kind string) (P, bool) {
	key := client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}
	return applySpecPatch[T, P](w, r, c, kind, key, nil)
}

// patchSpecValidated is patchSpec with a validator that runs on the merged spec
// before it is persisted.
func patchSpecValidated[T any, P interface {
	*T
	client.Object
}](w http.ResponseWriter, r *http.Request, c client.Client, kind string, validate func(w http.ResponseWriter, r *http.Request, c client.Client, next P) bool) (P, bool) {
	key := client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}
	return applySpecPatch[T, P](w, r, c, kind, key, validate)
}

// applySpecPatch applies a specPatchRequest to the resource at the given key.
// Cluster-scoped singletons use it directly with a fixed-name key.
func applySpecPatch[T any, P interface {
	*T
	client.Object
}](w http.ResponseWriter, r *http.Request, c client.Client, kind string, key client.ObjectKey, validate func(w http.ResponseWriter, r *http.Request, c client.Client, next P) bool) (P, bool) {
	var req specPatchRequest
	if !decodeManifest(w, r, &req) {
		return nil, false
	}

	current := P(new(T))
	if err := c.Get(r.Context(), key, current); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, kind+" not found", err.Error())
			return nil, false
		}
		writeK8sError(w, "Failed to get "+kind, err)
		return nil, false
	}
	if req.Generation > 0 && req.Generation != current.GetGeneration() {
		writeError(w, http.StatusConflict, "Conflict", "The "+kind+" was modified by another user. Reload the page and repeat the change.")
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
	original, err := json.Marshal(current)
	if err != nil {
		return nil, err
	}
	patch, err := json.Marshal(map[string]any{"spec": spec})
	if err != nil {
		return nil, err
	}
	return jsonpatch.MergePatch(original, patch)
}
