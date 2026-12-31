// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestSanitizeCondition_AndUTF8Truncation(t *testing.T) {
	reasonRe := regexp.MustCompile(`^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$`)
	inputs := []string{"quota-exhausted", "some bad reason!", "", "123", "ValidReason", "a--b"}
	for _, r := range inputs {
		c := sanitizeCondition(metav1.Condition{Type: "Test", Status: metav1.ConditionTrue, Reason: r})
		if !reasonRe.MatchString(c.Reason) {
			t.Fatalf("sanitizeReason(%q) = %q, does not match API server regex", r, c.Reason)
		}
	}

	// Multi-byte UTF-8 truncation must never produce invalid UTF-8.
	multiByte := strings.Repeat("€", 12000) // 36000 bytes (> 32768)
	c := sanitizeCondition(metav1.Condition{Type: "Test", Status: metav1.ConditionTrue, Reason: "Ok", Message: multiByte})
	if len(c.Message) > maxConditionMessageLen {
		t.Fatalf("truncated message length = %d, want <= %d", len(c.Message), maxConditionMessageLen)
	}
	if !utf8.ValidString(c.Message) {
		t.Fatalf("truncated message is not valid UTF-8")
	}
}

func TestUpdateStatusWithFallback_ConflictReturnsErrorAndInvalidFallsBack(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j1", Namespace: "default", ResourceVersion: "1"},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}

	// 1. Conflict returns error without overwriting concurrent writer's state.
	orig := job.DeepCopy()
	updated := job.DeepCopy()
	updated.Status.Phase = kubeadpv1alpha1.JobPhaseFailed

	var conflictCalls atomic.Int32
	cConflict := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(job).
		WithStatusSubresource(job).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				conflictCalls.Add(1)
				return apierrors.NewConflict(schema.GroupResource{Group: "kubeadp.io", Resource: "jobs"}, obj.GetName(), errors.New("conflict"))
			},
		}).
		Build()

	err := updateStatusWithFallback(context.Background(), cConflict, orig, updated, events.NewFakeRecorder(10), func(fresh client.Object) {
		fresh.(*kubeadpv1alpha1.Job).Status.Phase = kubeadpv1alpha1.JobPhaseFailed
	})
	if !apierrors.IsConflict(err) {
		t.Fatalf("expected Conflict error to be returned for recompute, got %v", err)
	}
	if conflictCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 patch attempt on Conflict, got %d", conflictCalls.Load())
	}

	// 2. Invalid falls back once with minimal status.
	var invalidCalls atomic.Int32
	cInvalid := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(job).
		WithStatusSubresource(job).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				n := invalidCalls.Add(1)
				if n == 1 {
					return apierrors.NewInvalid(schema.GroupKind{Group: "kubeadp.io", Kind: "Job"}, obj.GetName(), nil)
				}
				return cl.Status().Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()

	err = updateStatusWithFallback(context.Background(), cInvalid, orig, updated, events.NewFakeRecorder(10), func(fresh client.Object) {
		fresh.(*kubeadpv1alpha1.Job).Status.Phase = kubeadpv1alpha1.JobPhaseFailed
	})
	if err != nil {
		t.Fatalf("expected minimal fallback to succeed on Invalid, got %v", err)
	}
	if invalidCalls.Load() != 2 {
		t.Fatalf("expected 2 patch attempts (invalid -> minimal), got %d", invalidCalls.Load())
	}
}

func TestRecoverReconcile_PanicSetsCondition(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-panic", Namespace: "default"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job).WithStatusSubresource(job).Build()
	rec := events.NewFakeRecorder(10)

	res, err := recoverReconcile(
		context.Background(),
		"Job",
		ctrl.Request{NamespacedName: types.NamespacedName{Name: "j-panic", Namespace: "default"}},
		c,
		&kubeadpv1alpha1.Job{},
		func(obj client.Object, cond metav1.Condition) {
			setStatusConditionSanitized(&obj.(*kubeadpv1alpha1.Job).Status.Conditions, cond)
		},
		rec,
		func() (ctrl.Result, error) {
			panic("boom")
		},
	)
	if err == nil {
		t.Fatalf("expected error from recovered panic")
	}
	if res.RequeueAfter <= 0 {
		t.Fatalf("expected positive RequeueAfter on panic, got %v", res)
	}

	var updated kubeadpv1alpha1.Job
	if getErr := c.Get(context.Background(), types.NamespacedName{Name: "j-panic", Namespace: "default"}, &updated); getErr != nil {
		t.Fatalf("Get: %v", getErr)
	}
	cond := meta.FindStatusCondition(updated.Status.Conditions, kubeadpv1alpha1.ConditionTypeReconcileError)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != kubeadpv1alpha1.ReasonReconcilePanic {
		t.Fatalf("expected ReconcileError=True (ReconcilePanic), got %+v", cond)
	}
}
