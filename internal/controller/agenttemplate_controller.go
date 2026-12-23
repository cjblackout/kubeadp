// Copyright Contributors to the kubeadp project

package controller

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// AgentTemplateReconciler reconciles AgentTemplate resources.
// It is a lightweight controller that updates ObservedGeneration and conditions.
// Agent re-reconciliation on template changes is handled by AgentReconciler's
// Watches + findAgentsForTemplate.
type AgentTemplateReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=kubeadp.io,resources=agenttemplates,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=kubeadp.io,resources=agenttemplates/status,verbs=get;update;patch

// Reconcile handles AgentTemplate reconciliation.
func (r *AgentTemplateReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var tmpl kubeadpv1alpha1.AgentTemplate
	if err := r.Get(ctx, req.NamespacedName, &tmpl); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		logger.Error(err, "Failed to get AgentTemplate")
		return ctrl.Result{}, err
	}

	// Update observed generation
	if tmpl.Status.ObservedGeneration != tmpl.Generation {
		tmpl.Status.ObservedGeneration = tmpl.Generation

		// Set Ready condition using standard meta.SetStatusCondition
		meta.SetStatusCondition(&tmpl.Status.Conditions, metav1.Condition{
			Type:               ConditionReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: tmpl.Generation,
			Reason:             "Valid",
			Message:            templateReadyMessage(&tmpl),
		})

		if err := r.Status().Update(ctx, &tmpl); err != nil {
			logger.Error(err, "Failed to update AgentTemplate status")
			return ctrl.Result{}, err
		}
	}

	return ctrl.Result{}, nil
}

// templateReadyMessage says which Agents the template is for, and warns about a missing engine.
func templateReadyMessage(tmpl *kubeadpv1alpha1.AgentTemplate) string {
	if tmpl.Spec.Engine != nil || (tmpl.Spec.Worker != nil && tmpl.Spec.Worker.DefaultEngine != nil) {
		return "The template can be used"
	}
	return "The template can be used. It names no engine and is read as a template for the default engine: set spec.engine, a later release requires it"
}

// SetupWithManager sets up the controller with the Manager.
func (r *AgentTemplateReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&kubeadpv1alpha1.AgentTemplate{}).
		Complete(r)
}
