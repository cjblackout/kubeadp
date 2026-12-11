// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

// A2APolicyReadyCondition is the condition type carrying the compilation
// readiness of an A2APolicy object.
const A2APolicyReadyCondition = "Ready"

// A2APolicyReconciler reconciles an A2APolicy object. It is a status-only
// controller: the operator compiles the policy's rules into its bundle every
// request anyway, so the controller only validates the object and reports the
// result in status (Ready condition, observedGeneration, bundleRevision and a
// human Error). A rule that fails validation makes the policy not Ready, is
// ignored for Allow (the compiler drops it) and fails closed for Deny (no
// denial is produced for it): an invalid rule allows nothing and denies
// nothing.
type A2APolicyReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// Reconcile validates the A2APolicy and updates its status.
func (r *A2APolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var pol kubeadpv1alpha1.A2APolicy
	if err := r.Get(ctx, req.NamespacedName, &pol); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	if !pol.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	validationErr := a2a.ValidateA2APolicy(&pol)

	if validationErr == nil {
		meta.SetStatusCondition(&pol.Status.Conditions, metav1.Condition{
			Type:               A2APolicyReadyCondition,
			Status:             metav1.ConditionTrue,
			Reason:             "Ready",
			Message:            fmt.Sprintf("%d rule(s) valid", len(pol.Spec.Rules)),
			ObservedGeneration: pol.Generation,
		})
		pol.Status.Error = ""
	} else {
		logger.Info("A2APolicy is not Ready", "policy", req.NamespacedName.String(), "error", validationErr.Error())
		meta.SetStatusCondition(&pol.Status.Conditions, metav1.Condition{
			Type:               A2APolicyReadyCondition,
			Status:             metav1.ConditionFalse,
			Reason:             "InvalidRule",
			Message:            validationErr.Error(),
			ObservedGeneration: pol.Generation,
		})
		pol.Status.Error = validationErr.Error()
	}
	pol.Status.ObservedGeneration = pol.Generation

	if err := r.Status().Update(ctx, &pol); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *A2APolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&kubeadpv1alpha1.A2APolicy{}).
		Complete(r)
}
