// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"reflect"
	"runtime/debug"
	"strings"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

const (
	maxConditionReasonLen  = 128
	maxConditionMessageLen = 32768
)

// sanitizeReason normalizes a condition reason into a CamelCase token accepted
// by the Kubernetes API server (^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$).
func sanitizeReason(reason string) string {
	var b strings.Builder
	upper := true
	for _, r := range reason {
		switch {
		case r >= 'a' && r <= 'z':
			if upper {
				r -= 'a' - 'A'
			}
			b.WriteRune(r)
			upper = false
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
			upper = false
		case (r >= '0' && r <= '9' || r == '_' || r == ',' || r == ':') && b.Len() > 0:
			b.WriteRune(r)
			upper = false
		default:
			upper = true
		}
		if b.Len() >= maxConditionReasonLen {
			break
		}
	}
	res := strings.TrimRight(b.String(), ",:")
	if res == "" {
		return "Unknown"
	}
	return res
}

// truncateUTF8 truncates s to at most maxBytes without splitting a multi-byte UTF-8 rune.
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// sanitizeCondition returns a copy of cond with a valid CamelCase Reason and
// rune-safe bounded Message so a status write is never rejected.
func sanitizeCondition(cond metav1.Condition) metav1.Condition {
	cond.Reason = sanitizeReason(cond.Reason)
	if len(cond.Message) > maxConditionMessageLen {
		cond.Message = truncateUTF8(cond.Message, maxConditionMessageLen-3) + "..."
	}
	return cond
}

// setStatusConditionSanitized sets cond on conditions after sanitizing it.
func setStatusConditionSanitized(conditions *[]metav1.Condition, cond metav1.Condition) {
	meta.SetStatusCondition(conditions, sanitizeCondition(cond))
}

// specOrMetaChangedPredicate passes Create/Delete/Generic events and Update
// events where spec (generation), annotations, labels, finalizers, or
// deletionTimestamp changed, filtering out status-only updates to prevent hot loops.
func specOrMetaChangedPredicate() predicate.Predicate {
	finalizerOrDeletionChanged := predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectOld == nil || e.ObjectNew == nil {
				return false
			}
			if e.ObjectOld.GetDeletionTimestamp().IsZero() != e.ObjectNew.GetDeletionTimestamp().IsZero() {
				return true
			}
			return !reflect.DeepEqual(e.ObjectOld.GetFinalizers(), e.ObjectNew.GetFinalizers())
		},
	}
	return predicate.Or(
		predicate.GenerationChangedPredicate{},
		predicate.AnnotationChangedPredicate{},
		predicate.LabelChangedPredicate{},
		finalizerOrDeletionChanged,
	)
}

// updateStatusWithFallback patches obj's status using optimistic-lock MergeFrom.
// On Conflict, it returns the error so Reconcile recomputes from the fresh object
// (never overwriting concurrent writers with a stale desired status).
// On Invalid, it retries once with minimal (merging only phase and the fallback condition).
func updateStatusWithFallback(
	ctx context.Context,
	c client.Client,
	orig client.Object,
	obj client.Object,
	recorder events.EventRecorder,
	minimal func(fresh client.Object),
) error {
	err := c.Status().Patch(ctx, obj, client.MergeFromWithOptions(orig, client.MergeFromWithOptimisticLock{}))
	if err == nil {
		return nil
	}

	if apierrors.IsInvalid(err) && minimal != nil {
		key := client.ObjectKeyFromObject(obj)
		fresh, ok := obj.DeepCopyObject().(client.Object)
		if !ok {
			return err
		}
		if getErr := c.Get(ctx, key, fresh); getErr != nil {
			return fmt.Errorf("re-fetching %s for minimal status fallback: %w", key, getErr)
		}
		base, ok := fresh.DeepCopyObject().(client.Object)
		if !ok {
			return err
		}
		minimal(fresh)
		if recorder != nil {
			recorder.Eventf(fresh, nil, corev1.EventTypeWarning, "StatusFallback", "StatusUpdate",
				"Status update rejected (%v); retried with minimal status", err)
		}
		return c.Status().Patch(ctx, fresh, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
	}

	return err
}

// recoverReconcile wraps a Reconcile body so a panic in one object never
// crashes the controller manager; it records ReconcileError + an event and
// returns a bounded requeue.
func recoverReconcile(
	ctx context.Context,
	kind string,
	req ctrl.Request,
	c client.Client,
	obj client.Object,
	setErrCond func(obj client.Object, cond metav1.Condition),
	recorder events.EventRecorder,
	fn func() (ctrl.Result, error),
) (res ctrl.Result, err error) {
	defer func() {
		if r := recover(); r != nil {
			logger := log.FromContext(ctx)
			panicErr := fmt.Errorf("panic reconciling %s %s: %v", kind, req.NamespacedName, r)
			logging.Fail(logger, logging.LevelError, "reconcile-panic:"+req.NamespacedName.String(), "reconcile the "+kind, panicErr,
				logging.Object(kind, req.Namespace, req.Name), logging.Stack(string(debug.Stack())), logging.Action("degraded"), logging.NextRetry(10*time.Second),
				logging.Hint("the controller recovered from a bug; the reconcile is retried and the object reports the panic in its condition"))
			if c != nil && obj != nil && setErrCond != nil {
				if getErr := c.Get(ctx, req.NamespacedName, obj); getErr == nil {
					base, ok := obj.DeepCopyObject().(client.Object)
					setErrCond(obj, sanitizeCondition(metav1.Condition{
						Type:               kubeadpv1alpha1.ConditionTypeReconcileError,
						Status:             metav1.ConditionTrue,
						Reason:             kubeadpv1alpha1.ReasonReconcilePanic,
						Message:            panicErr.Error(),
						ObservedGeneration: obj.GetGeneration(),
					}))
					if ok {
						_ = c.Status().Patch(ctx, obj, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
					}
					if recorder != nil {
						recorder.Eventf(obj, nil, corev1.EventTypeWarning, kubeadpv1alpha1.ReasonReconcilePanic, "Reconcile", "%s", panicErr.Error())
					}
				}
			}
			res = ctrl.Result{RequeueAfter: 10 * time.Second}
			err = panicErr
		}
	}()
	start := logging.Now()
	res, err = fn()
	// A conflict or a namespace-deleting refusal is expected churn, not a
	// failure: the handling point logged it at debug, so the reconcile is not
	// retried through the error path (which would log the same failure a
	// second time at error level).
	if isWriteConflict(err) {
		return ctrl.Result{Requeue: true}, nil
	}
	if isNamespaceTerminatingRefusal(err) || isOwnObjectGone(err, kind, req.Name) {
		return ctrl.Result{}, nil
	}
	// A reconcile that came through without an error succeeded: the open
	// failure episode of this object is closed with one closing line. A failure
	// that this very reconcile reported and answered with a later attempt is
	// not over.
	if err == nil {
		logging.SucceededSince("reconcile:"+req.NamespacedName.String(), start)
	}
	return res, err
}
