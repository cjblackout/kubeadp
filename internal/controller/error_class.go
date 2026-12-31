// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"reflect"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/go-logr/logr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// isWriteConflict reports an optimistic-locking conflict: the reconcile lost
// a race and the winning writer's own events retrigger the reconcile. Per the
// logging policy such a conflict is a debug line, never an error, and the
// reconcile is not retried with a backoff.
func isWriteConflict(err error) bool {
	return err != nil && apierrors.IsConflict(err)
}

// isNamespaceTerminatingRefusal reports a create or update the API server
// refused because the namespace is being deleted. Nothing in that namespace
// can succeed anymore, so the refusal is a debug line and is not retried.
func isNamespaceTerminatingRefusal(err error) bool {
	return err != nil && apierrors.HasStatusCause(err, corev1.NamespaceTerminatingCause)
}

// isHarmlessWriteError reports a write failure that is the expected churn of
// concurrent reconciles or a namespace that is going away. These failures are
// logged at debug and never retried through the error path.
func isHarmlessWriteError(err error) bool {
	return isWriteConflict(err) || isNamespaceTerminatingRefusal(err)
}

// isOwnObjectGone reports a write to the reconciled object itself after it was
// deleted: its last finalizer went away during the reconcile. Nothing is left
// to do. A missing object of another kind or name stays a failure.
func isOwnObjectGone(err error, kind, name string) bool {
	var status apierrors.APIStatus
	if !apierrors.IsNotFound(err) || !errors.As(err, &status) {
		return false
	}
	details := status.Status().Details
	return details != nil && details.Group == kubeadpv1alpha1.GroupVersion.Group &&
		details.Name == name && strings.EqualFold(details.Kind, kind+"s")
}

// objectKind returns the kind of a typed object for log lines. Typed client
// objects carry no GroupVersionKind, so the Go type name is used.
func objectKind(obj client.Object) string {
	if obj == nil {
		return ""
	}
	if gvk := obj.GetObjectKind().GroupVersionKind(); gvk.Kind != "" {
		return gvk.Kind
	}
	t := reflect.TypeOf(obj)
	for t != nil && t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t == nil {
		return ""
	}
	return t.Name()
}

// logReconcileFailure logs one reconcile failure at its handling point. A
// conflict or a namespace-deleting refusal is expected churn: it is logged at
// debug with the consequence "ignored" and the reconcile loop is not retried
// through the error path (recoverReconcile demotes the returned error the
// same way). Every other failure is logged at error with repetition control.
func logReconcileFailure(logger logr.Logger, err error, msg string, obj client.Object, fields ...logging.Field) {
	if isHarmlessWriteError(err) {
		logging.Log(logger, logging.LevelDebug, msg, err, append(fields,
			logging.Object(objectKind(obj), obj.GetNamespace(), obj.GetName()),
			logging.Action("ignored"))...)
		return
	}
	logging.Fail(logger, logging.LevelError, "reconcile:"+obj.GetNamespace()+"/"+obj.GetName()+":"+msg, msg, err, append(fields,
		logging.Object(objectKind(obj), obj.GetNamespace(), obj.GetName()))...)
}

// logReconcileFailureFrom is logReconcileFailure for call sites that build
// their logger from the context at the failure point.
func logReconcileFailureFrom(ctx context.Context, err error, msg string, obj client.Object, fields ...logging.Field) {
	logReconcileFailure(log.FromContext(ctx), err, msg, obj, fields...)
}
