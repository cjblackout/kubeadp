// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cjblackout/kubeadp/internal/a2a"
)

const unadoptedJobLabel = "kubeadp.io/a2a-unadopted-job"

// reconcileOwnedServiceAccount ensures a ServiceAccount with automountServiceAccountToken=false
// exists and is owned by owner.
func reconcileOwnedServiceAccount(ctx context.Context, c client.Client, scheme *runtime.Scheme, owner client.Object, saName string) error {
	f := false
	key := types.NamespacedName{Namespace: owner.GetNamespace(), Name: saName}
	var sa corev1.ServiceAccount
	err := c.Get(ctx, key, &sa)
	if apierrors.IsNotFound(err) {
		sa = corev1.ServiceAccount{
			ObjectMeta: metav1.ObjectMeta{
				Name:      saName,
				Namespace: owner.GetNamespace(),
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "kubeadp-operator",
				},
			},
			AutomountServiceAccountToken: &f,
		}
		if err := ctrl.SetControllerReference(owner, &sa, scheme); err != nil {
			return fmt.Errorf("set controller reference on ServiceAccount %s: %w", saName, err)
		}
		if err := c.Create(ctx, &sa); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create ServiceAccount %s: %w", saName, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get ServiceAccount %s: %w", saName, err)
	}
	if sa.AutomountServiceAccountToken == nil || *sa.AutomountServiceAccountToken {
		sa.AutomountServiceAccountToken = &f
		if err := c.Update(ctx, &sa); err != nil {
			return fmt.Errorf("update ServiceAccount %s: %w", saName, err)
		}
	}
	return nil
}

// reconcilePrincipalSAAndSecret ensures a per-principal ServiceAccount and its
// empty TokenRequest bound Secret exist and are owned by owner.
func reconcilePrincipalSAAndSecret(ctx context.Context, c client.Client, scheme *runtime.Scheme, owner client.Object, name string) error {
	if err := reconcileOwnedServiceAccount(ctx, c, scheme, owner, name); err != nil {
		return err
	}
	key := types.NamespacedName{Namespace: owner.GetNamespace(), Name: name}
	var sec corev1.Secret
	err := c.Get(ctx, key, &sec)
	if apierrors.IsNotFound(err) {
		sec = corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: owner.GetNamespace(),
				Labels: map[string]string{
					"app.kubernetes.io/managed-by": "kubeadp-operator",
				},
			},
			Type: corev1.SecretTypeOpaque,
		}
		if err := ctrl.SetControllerReference(owner, &sec, scheme); err != nil {
			return fmt.Errorf("set controller reference on bound Secret %s: %w", name, err)
		}
		if err := c.Create(ctx, &sec); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create bound Secret %s: %w", name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get bound Secret %s: %w", name, err)
	}
	return nil
}

// adoptJobA2AIdentity attaches controller ownerReferences to a pre-created
// unadopted job ServiceAccount and bound Secret (if they exist) and clears
// the unadopted label. It is idempotent: objects that already carry the owner
// reference and no unadopted label are left untouched.
func adoptJobA2AIdentity(ctx context.Context, c client.Client, scheme *runtime.Scheme, owner client.Object, jobID string) error {
	saName := a2a.JobSAName(jobID)
	key := types.NamespacedName{Namespace: owner.GetNamespace(), Name: saName}

	var sa corev1.ServiceAccount
	if err := c.Get(ctx, key, &sa); err == nil {
		if needsAdoption(&sa, owner) {
			if err := ctrl.SetControllerReference(owner, &sa, scheme); err != nil {
				return err
			}
			delete(sa.Labels, unadoptedJobLabel)
			if err := c.Update(ctx, &sa); err != nil {
				return err
			}
		}
	} else if !apierrors.IsNotFound(err) {
		return err
	}

	var sec corev1.Secret
	if err := c.Get(ctx, key, &sec); err == nil {
		if needsAdoption(&sec, owner) {
			if err := ctrl.SetControllerReference(owner, &sec, scheme); err != nil {
				return err
			}
			delete(sec.Labels, unadoptedJobLabel)
			if err := c.Update(ctx, &sec); err != nil {
				return err
			}
		}
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// needsAdoption reports whether obj still lacks the owner's controller
// reference or still carries the unadopted label.
func needsAdoption(obj client.Object, owner client.Object) bool {
	if ref := metav1.GetControllerOfNoCopy(obj); ref == nil || ref.UID != owner.GetUID() {
		return true
	}
	_, ok := obj.GetLabels()[unadoptedJobLabel]
	return ok
}

// gcOrphanJobA2AIdentities deletes unadopted job ServiceAccounts and bound
// Secrets that have no ownerReferences and are older than maxAge.
func gcOrphanJobA2AIdentities(ctx context.Context, c client.Client, namespace string, maxAge time.Duration, now time.Time) error {
	var saList corev1.ServiceAccountList
	if err := c.List(ctx, &saList, client.InNamespace(namespace), client.HasLabels{unadoptedJobLabel}); err != nil {
		return err
	}
	for i := range saList.Items {
		sa := &saList.Items[i]
		if len(sa.OwnerReferences) == 0 && now.Sub(sa.CreationTimestamp.Time) > maxAge {
			_ = client.IgnoreNotFound(c.Delete(ctx, sa))
		}
	}

	var secList corev1.SecretList
	if err := c.List(ctx, &secList, client.InNamespace(namespace), client.HasLabels{unadoptedJobLabel}); err != nil {
		return err
	}
	for i := range secList.Items {
		sec := &secList.Items[i]
		if len(sec.OwnerReferences) == 0 && now.Sub(sec.CreationTimestamp.Time) > maxAge {
			_ = client.IgnoreNotFound(c.Delete(ctx, sec))
		}
	}
	return nil
}
