// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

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
