// Copyright Contributors to the KubeOpenCode project

//go:build !integration

package controller

import (
	"context"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

func TestCronScheduleWithTZ(t *testing.T) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

	t.Run("timezone-aware Next", func(t *testing.T) {
		// Parse "0 9 * * *" (9:00 AM daily)
		baseSched, err := parser.Parse("0 9 * * *")
		if err != nil {
			t.Fatalf("failed to parse schedule: %v", err)
		}

		loc, err := time.LoadLocation("America/New_York")
		if err != nil {
			t.Fatalf("failed to load timezone: %v", err)
		}

		tzSched := &cronScheduleWithTZ{Schedule: baseSched, loc: loc}

		// Use a known UTC time: 2024-01-15 14:00:00 UTC (= 9:00 AM EST)
		now := time.Date(2024, 1, 15, 14, 0, 0, 0, time.UTC)

		next := tzSched.Next(now)
		// Next should be 9:00 AM EST on Jan 16, which is 14:00 UTC Jan 16
		expectedUTC := time.Date(2024, 1, 16, 14, 0, 0, 0, time.UTC)
		if !next.Equal(expectedUTC) {
			t.Errorf("Next() = %v, want %v (9 AM EST on Jan 16 = 14:00 UTC)", next, expectedUTC)
		}
	})

	t.Run("UTC schedule (no timezone wrapper)", func(t *testing.T) {
		sched, err := parser.Parse("0 9 * * *")
		if err != nil {
			t.Fatalf("failed to parse: %v", err)
		}

		now := time.Date(2024, 1, 15, 8, 0, 0, 0, time.UTC)
		next := sched.Next(now)
		expected := time.Date(2024, 1, 15, 9, 0, 0, 0, time.UTC)
		if !next.Equal(expected) {
			t.Errorf("Next() = %v, want %v", next, expected)
		}
	})
}

func TestGetMostRecentScheduleTime(t *testing.T) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	r := &CronJobReconciler{}

	t.Run("no schedule due yet", func(t *testing.T) {
		sched, _ := parser.Parse("0 0 1 1 *") // Jan 1 midnight (far future)
		cronJob := &kubeopenv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				CreationTimestamp: metav1.NewTime(time.Now()),
			},
		}
		now := time.Now()
		scheduled, missed := r.getMostRecentScheduleTime(cronJob, sched, now)
		if scheduled != nil {
			t.Errorf("expected nil scheduled time, got %v", scheduled)
		}
		if missed != 0 {
			t.Errorf("expected 0 missed, got %d", missed)
		}
	})

	t.Run("one missed schedule", func(t *testing.T) {
		sched, _ := parser.Parse("* * * * *") // every minute
		past := time.Now().Add(-2 * time.Minute)
		cronJob := &kubeopenv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				CreationTimestamp: metav1.NewTime(past),
			},
		}
		now := time.Now()
		scheduled, missed := r.getMostRecentScheduleTime(cronJob, sched, now)
		if scheduled == nil {
			t.Fatal("expected non-nil scheduled time")
		}
		if missed < 1 {
			t.Errorf("expected at least 1 missed, got %d", missed)
		}
	})

	t.Run("uses lastScheduleTime when set", func(t *testing.T) {
		sched, _ := parser.Parse("* * * * *") // every minute
		creation := time.Now().Add(-10 * time.Minute)
		lastSchedule := time.Now().Add(-1 * time.Minute)
		cronJob := &kubeopenv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				CreationTimestamp: metav1.NewTime(creation),
			},
			Status: kubeopenv1alpha1.CronJobStatus{
				LastScheduleTime: &metav1.Time{Time: lastSchedule},
			},
		}
		now := time.Now()
		_, missed := r.getMostRecentScheduleTime(cronJob, sched, now)
		// With lastSchedule only ~1 minute ago, should have ~1 missed
		if missed > 3 {
			t.Errorf("expected <= 3 missed (from lastScheduleTime), got %d", missed)
		}
	})

	t.Run("too many missed schedules caps at 101", func(t *testing.T) {
		sched, _ := parser.Parse("* * * * *") // every minute
		longAgo := time.Now().Add(-200 * time.Minute)
		cronJob := &kubeopenv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				CreationTimestamp: metav1.NewTime(longAgo),
			},
		}
		now := time.Now()
		_, missed := r.getMostRecentScheduleTime(cronJob, sched, now)
		if missed < 101 {
			t.Errorf("expected > 100 missed (safety break), got %d", missed)
		}
	})
}

func TestIsAtRetainedLimit(t *testing.T) {
	r := &CronJobReconciler{}

	t.Run("nil maxRetainedJobs never limits", func(t *testing.T) {
		cronJob := &kubeopenv1alpha1.CronJob{}
		jobs := make([]kubeopenv1alpha1.Job, 100)
		if r.isAtRetainedLimit(cronJob, jobs) {
			t.Error("expected no limit when maxRetainedJobs is nil")
		}
	})

	t.Run("under limit", func(t *testing.T) {
		max := int32(10)
		cronJob := &kubeopenv1alpha1.CronJob{
			Spec: kubeopenv1alpha1.CronJobSpec{MaxRetainedJobs: &max},
		}
		jobs := make([]kubeopenv1alpha1.Job, 5)
		if r.isAtRetainedLimit(cronJob, jobs) {
			t.Error("expected not at limit with 5/10 jobs")
		}
	})

	t.Run("at limit", func(t *testing.T) {
		max := int32(10)
		cronJob := &kubeopenv1alpha1.CronJob{
			Spec: kubeopenv1alpha1.CronJobSpec{MaxRetainedJobs: &max},
		}
		jobs := make([]kubeopenv1alpha1.Job, 10)
		if !r.isAtRetainedLimit(cronJob, jobs) {
			t.Error("expected at limit with 10/10 jobs")
		}
	})

	t.Run("over limit", func(t *testing.T) {
		max := int32(10)
		cronJob := &kubeopenv1alpha1.CronJob{
			Spec: kubeopenv1alpha1.CronJobSpec{MaxRetainedJobs: &max},
		}
		jobs := make([]kubeopenv1alpha1.Job, 15)
		if !r.isAtRetainedLimit(cronJob, jobs) {
			t.Error("expected at limit with 15/10 jobs")
		}
	})
}

func TestCronJobReconcileTooManyMissedResetsLastScheduleTime(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeopenv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add scheme: %v", err)
	}

	longAgo := time.Now().Add(-200 * time.Minute)
	cj := &kubeopenv1alpha1.CronJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "test-cj",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(longAgo),
		},
		Spec: kubeopenv1alpha1.CronJobSpec{
			Schedule: "* * * * *",
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cj).
		WithStatusSubresource(cj).
		Build()

	r := &CronJobReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}

	before := time.Now()
	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "test-cj", Namespace: "default"},
	})
	if err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}

	var updated kubeopenv1alpha1.CronJob
	if err := c.Get(context.Background(), types.NamespacedName{Name: "test-cj", Namespace: "default"}, &updated); err != nil {
		t.Fatalf("failed to get updated CronJob: %v", err)
	}
	if updated.Status.LastScheduleTime == nil {
		t.Fatal("expected LastScheduleTime to be set after TooManyMissed reset, got nil")
	}
	if updated.Status.LastScheduleTime.Time.Before(before.Add(-time.Second)) {
		t.Errorf("expected LastScheduleTime >= %v, got %v", before, updated.Status.LastScheduleTime.Time)
	}
}

func TestUpdateLastSuccessfulTime(t *testing.T) {
	r := &CronJobReconciler{}
	t1 := metav1.NewTime(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))
	t2 := metav1.NewTime(time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC))

	t.Run("ignores failed/stopped completed jobs", func(t *testing.T) {
		cj := &kubeopenv1alpha1.CronJob{}
		j1 := &kubeopenv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job-succeeded"}}
		j1.Status.Phase = kubeopenv1alpha1.JobPhaseCompleted
		j1.Status.CompletionTime = &t1
		j1.Status.Conditions = []metav1.Condition{
			{Type: kubeopenv1alpha1.ConditionTypeSucceeded, Status: metav1.ConditionTrue},
		}
		j2 := &kubeopenv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job-failed"}}
		j2.Status.Phase = kubeopenv1alpha1.JobPhaseCompleted
		j2.Status.CompletionTime = &t2
		j2.Status.Conditions = []metav1.Condition{
			{Type: kubeopenv1alpha1.ConditionTypeSucceeded, Status: metav1.ConditionFalse},
		}
		r.updateLastSuccessfulTime(cj, []*kubeopenv1alpha1.Job{j1, j2})
		if cj.Status.LastSuccessfulTime == nil || !cj.Status.LastSuccessfulTime.Equal(&t1) {
			t.Fatalf("expected LastSuccessfulTime=%v, got %v", t1, cj.Status.LastSuccessfulTime)
		}
	})
}
