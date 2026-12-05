// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// LabelProject marks objects that belong to a Project.
const LabelProject = "kubeadp.io/project"

// ExternalSecretGVK is the External Secrets Operator resource the controller creates for a
// Project's externalSecrets. It is handled as unstructured so the operator has no build-time
// dependency on ESO.
var ExternalSecretGVK = schema.GroupVersionKind{Group: "external-secrets.io", Version: "v1", Kind: "ExternalSecret"}

// +kubebuilder:rbac:groups=external-secrets.io,resources=externalsecrets,verbs=get;list;watch;create;update;patch;delete

// ProjectSecretName is the name of the Secret (and of the ExternalSecret) of a Project entry.
func ProjectSecretName(project, entry string) string { return project + "-" + entry }

// buildExternalSecret renders the ESO ExternalSecret of a Project entry. Pure.
func buildExternalSecret(p *kubeadpv1alpha1.Project, e kubeadpv1alpha1.ProjectExternalSecret) *unstructured.Unstructured {
	refresh := time.Hour
	if e.RefreshInterval != nil && e.RefreshInterval.Duration > 0 {
		refresh = e.RefreshInterval.Duration
	}
	kind := e.StoreRef.Kind
	if kind == "" {
		kind = "ClusterSecretStore"
	}
	spec := map[string]any{
		"refreshInterval": refresh.String(),
		"secretStoreRef":  map[string]any{"name": e.StoreRef.Name, "kind": kind},
		"target":          map[string]any{"name": ProjectSecretName(p.Name, e.Name), "creationPolicy": "Owner"},
	}
	if len(e.Data) > 0 {
		data := make([]any, 0, len(e.Data))
		for _, d := range e.Data {
			ref := map[string]any{"key": d.Key}
			if d.Property != "" {
				ref["property"] = d.Property
			}
			if d.Version != "" {
				ref["version"] = d.Version
			}
			data = append(data, map[string]any{"secretKey": d.SecretKey, "remoteRef": ref})
		}
		spec["data"] = data
	}
	if len(e.DataFrom) > 0 {
		from := make([]any, 0, len(e.DataFrom))
		for _, d := range e.DataFrom {
			from = append(from, map[string]any{"extract": map[string]any{"key": d.Key}})
		}
		spec["dataFrom"] = from
	}
	u := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	u.SetGroupVersionKind(ExternalSecretGVK)
	u.SetName(ProjectSecretName(p.Name, e.Name))
	u.SetNamespace(p.Namespace)
	u.SetLabels(map[string]string{LabelProject: p.Name})
	return u
}

// reconcileProjectSecrets makes the ExternalSecrets of a Project match its spec, removes the ones
// no longer listed and reports each entry's state. When the External Secrets Operator is not
// installed the entries are reported as not ready (no error: it can be installed later).
func (r *ProjectReconciler) reconcileProjectSecrets(ctx context.Context, p *kubeadpv1alpha1.Project) ([]kubeadpv1alpha1.ProjectSecretStatus, error) {
	var statuses []kubeadpv1alpha1.ProjectSecretStatus
	want := map[string]bool{}
	for _, e := range p.Spec.ExternalSecrets {
		name := ProjectSecretName(p.Name, e.Name)
		want[name] = true
		st := kubeadpv1alpha1.ProjectSecretStatus{Name: e.Name, SecretName: name}
		desired := buildExternalSecret(p, e)
		if err := controllerutil.SetControllerReference(p, desired, r.Scheme); err != nil {
			return nil, err
		}
		cur := &unstructured.Unstructured{}
		cur.SetGroupVersionKind(ExternalSecretGVK)
		err := r.Get(ctx, client.ObjectKeyFromObject(desired), cur)
		switch {
		case meta.IsNoMatchError(err):
			st.Message = "External Secrets Operator is not installed (no ExternalSecret resource)"
		case apierrors.IsNotFound(err):
			if cerr := r.Create(ctx, desired); cerr != nil {
				st.Message = cerr.Error()
			} else {
				st.Message = "created, waiting for the first synchronisation"
			}
		case err != nil:
			return nil, err
		default:
			if !specEqual(cur, desired) {
				cur.Object["spec"] = desired.Object["spec"]
				cur.SetLabels(desired.GetLabels())
				if uerr := r.Update(ctx, cur); uerr != nil {
					return nil, uerr
				}
			}
			st.Ready, st.Message = externalSecretReady(cur)
		}
		statuses = append(statuses, st)
	}
	// Remove ExternalSecrets of entries that are gone.
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(schema.GroupVersionKind{Group: ExternalSecretGVK.Group, Version: ExternalSecretGVK.Version, Kind: "ExternalSecretList"})
	if err := r.List(ctx, list, client.InNamespace(p.Namespace), client.MatchingLabels{LabelProject: p.Name}); err == nil {
		for i := range list.Items {
			if !want[list.Items[i].GetName()] {
				if err := r.Delete(ctx, &list.Items[i]); err != nil && !apierrors.IsNotFound(err) {
					return nil, err
				}
			}
		}
	} else if !meta.IsNoMatchError(err) {
		return nil, err
	}
	return statuses, nil
}

func specEqual(a, b *unstructured.Unstructured) bool {
	as, _, _ := unstructured.NestedMap(a.Object, "spec")
	bs, _, _ := unstructured.NestedMap(b.Object, "spec")
	// Check all fields the controller manages, including absence of optional keys (data / dataFrom).
	for _, key := range []string{"refreshInterval", "secretStoreRef", "target", "data", "dataFrom"} {
		av, aok := as[key]
		bv, bok := bs[key]
		if aok != bok {
			return false
		}
		if !bok {
			continue
		}
		if !subsetEqual(av, bv) {
			return false
		}
	}
	return true
}

// subsetEqual reports whether every key/value in want is present and equal in got,
// ignoring extra admission-defaulted keys that ESO adds on the live ExternalSecret.
func subsetEqual(got, want any) bool {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for k, wv := range w {
			gv, exists := g[k]
			if !exists || !subsetEqual(gv, wv) {
				return false
			}
		}
		return true
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !subsetEqual(g[i], w[i]) {
				return false
			}
		}
		return true
	default:
		return fmt.Sprint(got) == fmt.Sprint(want)
	}
}

// externalSecretReady reads the Ready condition ESO writes.
func externalSecretReady(u *unstructured.Unstructured) (bool, string) {
	conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, c := range conds {
		m, ok := c.(map[string]any)
		if !ok || m["type"] != "Ready" {
			continue
		}
		msg, _ := m["message"].(string)
		if m["status"] == string(metav1.ConditionTrue) {
			return true, ""
		}
		return false, msg
	}
	return false, "waiting for the first synchronisation"
}
