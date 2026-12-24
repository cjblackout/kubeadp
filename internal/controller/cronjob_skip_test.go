// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const cronRefusalMessage = "Agent \"some-agent\" is over its five-hour minimum: 5% remaining (minimum 10%)"

// newCronJobSkipFixture builds a CronJob with a pending manual trigger. When
// refuse is set, Job creation is refused like the admission webhook would do
// for a blocked Agent.
func newCronJobSkipFixture(t *testing.T, skipOnFailure, refuse bool) (*CronJobReconciler, client.Client) {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add api scheme: %v", err)
	}

	cronJob := &kubeadpv1alpha1.CronJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "skip-cron",
			Namespace: "default",
			Annotations: map[string]string{
				kubeadpv1alpha1.CronJobTriggerAnnotation: "true",
			},
		},
		Spec: kubeadpv1alpha1.CronJobSpec{
			Schedule:        "* * * * *",
			SkipOnFailure:   skipOnFailure,
			MaxRetainedJobs: int32Ptr(10),
			JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
				Spec: kubeadpv1alpha1.JobSpec{
					AgentRef: &kubeadpv1alpha1.AgentReference{Name: "some-agent"},
				},
			},
		},
	}

	builder := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cronJob).
		WithStatusSubresource(&kubeadpv1alpha1.CronJob{}, &kubeadpv1alpha1.Job{})
	if refuse {
		builder = builder.WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*kubeadpv1alpha1.Job); ok {
					// The admission denial carries the clean refusal message.
					return &errors.StatusError{ErrStatus: metav1.Status{
						Reason:  metav1.StatusReasonForbidden,
						Message: cronRefusalMessage,
					}}
				}
				return c.Create(ctx, obj, opts...)
			},
		})
	}
	cl := builder.Build()

	r := &CronJobReconciler{
		Client:   cl,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}
	return r, cl
}

// TestCronJobRefusedRunSkipped asserts that a run refused at admission
// (skipOnFailure=true) creates no Job, is recorded on the CronJob with an
// event and is not retried in the reconcile loop.
func TestCronJobRefusedRunSkipped(t *testing.T) {
	ctx := context.Background()
	r, cl := newCronJobSkipFixture(t, true, true)

	res, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "skip-cron"}})
	if err != nil {
		t.Fatalf("reconcile must not retry a refused run in the loop, got error: %v", err)
	}
	if res.RequeueAfter != 0 || res.Requeue {
		t.Fatalf("expected no requeue for a skipped run, got %+v", res)
	}

	var jobs kubeadpv1alpha1.JobList
	if err := cl.List(ctx, &jobs, client.InNamespace("default")); err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs.Items) != 0 {
		t.Fatalf("expected no Job for a refused run, got %d", len(jobs.Items))
	}

	cronJob := &kubeadpv1alpha1.CronJob{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "default", Name: "skip-cron"}, cronJob); err != nil {
		t.Fatalf("get cronjob: %v", err)
	}
	if cronJob.Status.LastScheduleTime != nil {
		t.Fatalf("a skipped run must not consume the schedule, got LastScheduleTime %v", cronJob.Status.LastScheduleTime)
	}
	cond := findCronCondition(cronJob.Status.Conditions, ConditionReady)
	if cond == nil || cond.Reason != "RunSkipped" || cond.Status != metav1.ConditionFalse {
		t.Fatalf("expected Ready=False reason RunSkipped, got %+v", cond)
	}
	if cond.Message != cronRefusalMessage {
		t.Fatalf("expected the refusal message on the CronJob, got %q", cond.Message)
	}
	if cronJob.Annotations[kubeadpv1alpha1.CronJobTriggerAnnotation] != "" {
		t.Fatal("expected the trigger annotation to be consumed")
	}
}

// TestCronJobAllowedRunCreatesJob asserts that with skipOnFailure=true a run
// that is not refused at admission creates the Job as usual.
func TestCronJobAllowedRunCreatesJob(t *testing.T) {
	ctx := context.Background()
	r, cl := newCronJobSkipFixture(t, true, false)

	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "skip-cron"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var jobs kubeadpv1alpha1.JobList
	if err := cl.List(ctx, &jobs, client.InNamespace("default")); err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs.Items) != 1 {
		t.Fatalf("expected one created Job, got %d", len(jobs.Items))
	}
	if jobs.Items[0].Labels[kubeadpv1alpha1.CronJobLabelKey] != "skip-cron" {
		t.Fatalf("created Job missing the CronJob label: %v", jobs.Items[0].Labels)
	}

	cronJob := &kubeadpv1alpha1.CronJob{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "default", Name: "skip-cron"}, cronJob); err != nil {
		t.Fatalf("get cronjob: %v", err)
	}
	if cronJob.Status.TotalExecutions != 1 {
		t.Fatalf("expected TotalExecutions=1, got %d", cronJob.Status.TotalExecutions)
	}
}

// TestCronJobSkipOnFailureFalseStillCreatesJob asserts that with
// skipOnFailure=false the CronJob still creates the scheduled Job; the
// provider-quota gate at job start then applies to it.
func TestCronJobSkipOnFailureFalseStillCreatesJob(t *testing.T) {
	ctx := context.Background()
	r, cl := newCronJobSkipFixture(t, false, false)

	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "skip-cron"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var jobs kubeadpv1alpha1.JobList
	if err := cl.List(ctx, &jobs, client.InNamespace("default")); err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs.Items) != 1 {
		t.Fatalf("expected the Job to be created with skipOnFailure=false, got %d", len(jobs.Items))
	}
}

func findCronCondition(conds []metav1.Condition, condType string) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == condType {
			return &conds[i]
		}
	}
	return nil
}
