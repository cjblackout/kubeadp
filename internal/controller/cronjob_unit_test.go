// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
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
		cronJob := &kubeadpv1alpha1.CronJob{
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
		cronJob := &kubeadpv1alpha1.CronJob{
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
		cronJob := &kubeadpv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				CreationTimestamp: metav1.NewTime(creation),
			},
			Status: kubeadpv1alpha1.CronJobStatus{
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
		cronJob := &kubeadpv1alpha1.CronJob{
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
	t.Run("nil maxRetainedJobs never limits", func(t *testing.T) {
		cronJob := &kubeadpv1alpha1.CronJob{}
		jobs := make([]kubeadpv1alpha1.Job, 100)
		if IsAtRetainedLimit(cronJob, jobs) {
			t.Error("expected no limit when maxRetainedJobs is nil")
		}
	})

	t.Run("under limit", func(t *testing.T) {
		max := int32(10)
		cronJob := &kubeadpv1alpha1.CronJob{
			Spec: kubeadpv1alpha1.CronJobSpec{MaxRetainedJobs: &max},
		}
		jobs := make([]kubeadpv1alpha1.Job, 5)
		if IsAtRetainedLimit(cronJob, jobs) {
			t.Error("expected not at limit with 5/10 jobs")
		}
	})

	t.Run("at limit", func(t *testing.T) {
		max := int32(10)
		cronJob := &kubeadpv1alpha1.CronJob{
			Spec: kubeadpv1alpha1.CronJobSpec{MaxRetainedJobs: &max},
		}
		jobs := make([]kubeadpv1alpha1.Job, 10)
		if !IsAtRetainedLimit(cronJob, jobs) {
			t.Error("expected at limit with 10/10 jobs")
		}
	})

	t.Run("over limit", func(t *testing.T) {
		max := int32(10)
		cronJob := &kubeadpv1alpha1.CronJob{
			Spec: kubeadpv1alpha1.CronJobSpec{MaxRetainedJobs: &max},
		}
		jobs := make([]kubeadpv1alpha1.Job, 15)
		if !IsAtRetainedLimit(cronJob, jobs) {
			t.Error("expected at limit with 15/10 jobs")
		}
	})
}

func testCronJobForUnit(name, policy string) *kubeadpv1alpha1.CronJob {
	description := "test"
	spec := kubeadpv1alpha1.CronJobSpec{
		Schedule: "0 0 1 1 *",
		JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
			Spec: kubeadpv1alpha1.JobSpec{
				AgentRef:    &kubeadpv1alpha1.AgentReference{Name: "a"},
				Description: &description,
			},
		},
	}
	if policy != "" {
		spec.ConcurrencyPolicy = kubeadpv1alpha1.ConcurrencyPolicy(policy)
	}
	return &kubeadpv1alpha1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec:       spec,
	}
}

func testChildJobForUnit(cronJobName, name string, phase kubeadpv1alpha1.JobPhase) *kubeadpv1alpha1.Job {
	return &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "default",
			Labels:    map[string]string{kubeadpv1alpha1.CronJobLabelKey: cronJobName},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: phase},
	}
}

func TestCreateJobSameSecondCollision(t *testing.T) {
	cj := testCronJobForUnit("col", "")
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add scheme: %v", err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cj).Build()
	r := &CronJobReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(16)}
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	base := fmt.Sprintf("col-%d", now.Unix())

	created, err := r.createJob(ctx, cj, now, true)
	if err != nil || !created {
		t.Fatalf("first createJob = (%v, %v), want (true, nil)", created, err)
	}
	// A second trigger in the same second must still create a Job, with a
	// distinct name.
	created, err = r.createJob(ctx, cj, now, true)
	if err != nil || !created {
		t.Fatalf("second createJob = (%v, %v), want (true, nil)", created, err)
	}

	var jobs kubeadpv1alpha1.JobList
	if err := c.List(ctx, &jobs); err != nil {
		t.Fatalf("list Jobs: %v", err)
	}
	if len(jobs.Items) != 2 {
		t.Fatalf("got %d child Jobs, want 2", len(jobs.Items))
	}
	seen := map[string]bool{}
	for _, j := range jobs.Items {
		if !strings.HasPrefix(j.Name, base) {
			t.Errorf("child %q does not have prefix %q", j.Name, base)
		}
		if seen[j.Name] {
			t.Errorf("duplicate child Job name %q", j.Name)
		}
		seen[j.Name] = true
	}
}

func TestCreateJobScheduledCollisionSkips(t *testing.T) {
	cj := testCronJobForUnit("sched", "")
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add scheme: %v", err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cj).Build()
	r := &CronJobReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(16)}
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	created, err := r.createJob(ctx, cj, now, false)
	if err != nil || !created {
		t.Fatalf("first createJob = (%v, %v), want (true, nil)", created, err)
	}
	// The scheduled path treats a same-tick collision as already created
	// (idempotency), so no second Job and no error.
	created, err = r.createJob(ctx, cj, now, false)
	if err != nil {
		t.Fatalf("second createJob returned error: %v", err)
	}
	if created {
		t.Fatal("second createJob = true, want false (collision is a skip)")
	}
}

func TestTriggerPrecheck(t *testing.T) {
	suspended := true
	one := int32(1)
	tests := []struct {
		name       string
		suspend    *bool
		retained   *int32
		policy     string
		children   []kubeadpv1alpha1.JobPhase
		wantReason string
	}{
		{"clean trigger", nil, nil, "", nil, ""},
		{"allow with active child", nil, nil, "Allow", []kubeadpv1alpha1.JobPhase{kubeadpv1alpha1.JobPhaseRunning}, ""},
		{"replace with active child", nil, nil, "Replace", []kubeadpv1alpha1.JobPhase{kubeadpv1alpha1.JobPhaseRunning}, ""},
		{"forbid with active child", nil, nil, "Forbid", []kubeadpv1alpha1.JobPhase{kubeadpv1alpha1.JobPhaseRunning}, "ActiveJobExists"},
		{"empty policy defaults to forbid", nil, nil, "", []kubeadpv1alpha1.JobPhase{kubeadpv1alpha1.JobPhaseRunning}, "ActiveJobExists"},
		{"forbid with finished child", nil, nil, "Forbid", []kubeadpv1alpha1.JobPhase{kubeadpv1alpha1.JobPhaseCompleted}, ""},
		{"suspended", &suspended, nil, "", nil, "Suspended"},
		{"retained limit", nil, &one, "", []kubeadpv1alpha1.JobPhase{kubeadpv1alpha1.JobPhaseCompleted}, "MaxRetainedJobsReached"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cj := testCronJobForUnit("pre", tt.policy)
			cj.Spec.Suspend = tt.suspend
			cj.Spec.MaxRetainedJobs = tt.retained
			objs := []runtime.Object{cj}
			for i, phase := range tt.children {
				objs = append(objs, testChildJobForUnit("pre", fmt.Sprintf("pre-child-%d", i), phase))
			}
			scheme := runtime.NewScheme()
			if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
				t.Fatalf("failed to add scheme: %v", err)
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()
			reason, message, err := TriggerPrecheck(context.Background(), c, cj)
			if err != nil {
				t.Fatalf("TriggerPrecheck returned error: %v", err)
			}
			if reason != tt.wantReason {
				t.Fatalf("TriggerPrecheck reason = %q (message %q), want %q", reason, message, tt.wantReason)
			}
			if reason != "" && message == "" {
				t.Error("expected a non-empty message with the skip reason")
			}
		})
	}
}

func TestCronJobReconcileTooManyMissedResetsLastScheduleTime(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add scheme: %v", err)
	}

	longAgo := time.Now().Add(-200 * time.Minute)
	cj := &kubeadpv1alpha1.CronJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "test-cj",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(longAgo),
		},
		Spec: kubeadpv1alpha1.CronJobSpec{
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

	var updated kubeadpv1alpha1.CronJob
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
		cj := &kubeadpv1alpha1.CronJob{}
		j1 := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job-succeeded"}}
		j1.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
		j1.Status.CompletionTime = &t1
		j1.Status.Conditions = []metav1.Condition{
			{Type: kubeadpv1alpha1.ConditionTypeSucceeded, Status: metav1.ConditionTrue},
		}
		j2 := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job-failed"}}
		j2.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
		j2.Status.CompletionTime = &t2
		j2.Status.Conditions = []metav1.Condition{
			{Type: kubeadpv1alpha1.ConditionTypeSucceeded, Status: metav1.ConditionFalse},
		}
		r.updateLastSuccessfulTime(cj, []*kubeadpv1alpha1.Job{j1, j2})
		if cj.Status.LastSuccessfulTime == nil || !cj.Status.LastSuccessfulTime.Equal(&t1) {
			t.Fatalf("expected LastSuccessfulTime=%v, got %v", t1, cj.Status.LastSuccessfulTime)
		}
	})
}

func TestReconcilePreservesBlockingConditionAfterSkippedTrigger(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	now := metav1.Now()
	one := int32(1)

	t.Run("ActiveJobExists persists until active job finishes", func(t *testing.T) {
		cj := &kubeadpv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "forbid-cj",
				Namespace:   "default",
				Annotations: map[string]string{kubeadpv1alpha1.CronJobTriggerAnnotation: "true"},
			},
			Spec: kubeadpv1alpha1.CronJobSpec{
				Schedule:          "0 * * * *",
				ConcurrencyPolicy: kubeadpv1alpha1.ForbidConcurrent,
				JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
					},
				},
			},
			Status: kubeadpv1alpha1.CronJobStatus{
				LastScheduleTime: &now,
			},
		}
		activeJob := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "forbid-cj-1",
				Namespace: "default",
				Labels:    map[string]string{kubeadpv1alpha1.CronJobLabelKey: "forbid-cj"},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
		}

		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(cj, activeJob).
			WithStatusSubresource(cj, activeJob).
			Build()
		r := &CronJobReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
		req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "forbid-cj", Namespace: "default"}}

		// Reconcile 1: consumes trigger annotation, sets ActiveJobExists.
		if _, err := r.Reconcile(context.Background(), req); err != nil {
			t.Fatalf("reconcile 1: %v", err)
		}
		// Reconcile 2: annotation gone, no schedule due; ActiveJobExists must stay.
		if _, err := r.Reconcile(context.Background(), req); err != nil {
			t.Fatalf("reconcile 2: %v", err)
		}
		var got kubeadpv1alpha1.CronJob
		if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
			t.Fatalf("get: %v", err)
		}
		cond := meta.FindStatusCondition(got.Status.Conditions, ConditionReady)
		if cond == nil || cond.Reason != "ActiveJobExists" {
			t.Fatalf("expected Ready reason ActiveJobExists while job active, got %+v", cond)
		}

		// Complete the active job, then Reconcile 3: block clears -> Scheduled.
		activeJob.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
		if err := c.Status().Update(context.Background(), activeJob); err != nil {
			t.Fatalf("update job: %v", err)
		}
		if _, err := r.Reconcile(context.Background(), req); err != nil {
			t.Fatalf("reconcile 3: %v", err)
		}
		if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
			t.Fatalf("get after completion: %v", err)
		}
		cond = meta.FindStatusCondition(got.Status.Conditions, ConditionReady)
		if cond == nil || cond.Reason != "Scheduled" {
			t.Fatalf("expected Ready reason Scheduled after block cleared, got %+v", cond)
		}
	})

	t.Run("MaxRetainedJobsReached persists until retained job is deleted", func(t *testing.T) {
		cj := &kubeadpv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "retained-cj",
				Namespace:   "default",
				Annotations: map[string]string{kubeadpv1alpha1.CronJobTriggerAnnotation: "true"},
			},
			Spec: kubeadpv1alpha1.CronJobSpec{
				Schedule:        "0 * * * *",
				MaxRetainedJobs: &one,
				JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
					},
				},
			},
			Status: kubeadpv1alpha1.CronJobStatus{
				LastScheduleTime: &now,
			},
		}
		retainedJob := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "retained-cj-1",
				Namespace: "default",
				Labels:    map[string]string{kubeadpv1alpha1.CronJobLabelKey: "retained-cj"},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted},
		}

		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(cj, retainedJob).
			WithStatusSubresource(cj, retainedJob).
			Build()
		r := &CronJobReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
		req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "retained-cj", Namespace: "default"}}

		// Reconcile 1 + 2: MaxRetainedJobsReached must persist.
		if _, err := r.Reconcile(context.Background(), req); err != nil {
			t.Fatalf("reconcile 1: %v", err)
		}
		if _, err := r.Reconcile(context.Background(), req); err != nil {
			t.Fatalf("reconcile 2: %v", err)
		}
		var got kubeadpv1alpha1.CronJob
		if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
			t.Fatalf("get: %v", err)
		}
		cond := meta.FindStatusCondition(got.Status.Conditions, ConditionReady)
		if cond == nil || cond.Reason != "MaxRetainedJobsReached" || cond.Status != metav1.ConditionFalse {
			t.Fatalf("expected Ready=False MaxRetainedJobsReached, got %+v", cond)
		}

		// Delete the retained job, then Reconcile 3: block clears -> Scheduled.
		if err := c.Delete(context.Background(), retainedJob); err != nil {
			t.Fatalf("delete job: %v", err)
		}
		if _, err := r.Reconcile(context.Background(), req); err != nil {
			t.Fatalf("reconcile 3: %v", err)
		}
		if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
			t.Fatalf("get after delete: %v", err)
		}
		cond = meta.FindStatusCondition(got.Status.Conditions, ConditionReady)
		if cond == nil || cond.Reason != "Scheduled" || cond.Status != metav1.ConditionTrue {
			t.Fatalf("expected Ready=True Scheduled after block cleared, got %+v", cond)
		}
	})
}

func TestReconcileTriggerConsumptionKeepsComputedStatus(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	stale := metav1.NewTime(time.Now().Add(-1 * time.Hour))
	cj := &kubeadpv1alpha1.CronJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "trigger-cj",
			Namespace:   "default",
			Annotations: map[string]string{kubeadpv1alpha1.CronJobTriggerAnnotation: "true"},
		},
		Spec: kubeadpv1alpha1.CronJobSpec{
			Schedule: "* * * * *",
			JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
				Spec: kubeadpv1alpha1.JobSpec{
					AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
				},
			},
		},
		Status: kubeadpv1alpha1.CronJobStatus{
			NextScheduleTime: &stale,
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(cj).
		WithStatusSubresource(cj).
		Build()
	r := &CronJobReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "trigger-cj", Namespace: "default"}}

	before := time.Now()
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var got kubeadpv1alpha1.CronJob
	if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatalf("get: %v", err)
	}
	if _, ok := got.Annotations[kubeadpv1alpha1.CronJobTriggerAnnotation]; ok {
		t.Error("expected the trigger annotation to be consumed")
	}
	if got.Status.TotalExecutions != 1 {
		t.Fatalf("expected the trigger to create one Job (TotalExecutions=1), got %d", got.Status.TotalExecutions)
	}
	if got.Status.NextScheduleTime == nil {
		t.Fatal("expected NextScheduleTime to be set, got nil")
	}
	if !got.Status.NextScheduleTime.Time.After(stale.Time) {
		t.Errorf("expected a freshly computed NextScheduleTime after %v, got %v", stale.Time, got.Status.NextScheduleTime.Time)
	}
	if !got.Status.NextScheduleTime.Time.After(before.Add(-time.Second)) {
		t.Errorf("expected NextScheduleTime near now (%v), got %v", before, got.Status.NextScheduleTime.Time)
	}
}
