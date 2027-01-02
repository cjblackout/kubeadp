// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// freshJob creates a brand-new Job (no status) of the Agent with the given
// creation time.
func (e *schedEnv) freshJob(name string, created time.Time) *kubeadpv1alpha1.Job {
	e.t.Helper()
	j := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         "ns",
			Labels:            map[string]string{AgentLabelKey: "ag"},
			CreationTimestamp: metav1.NewTime(created),
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "ag"}, Project: "default"},
	}
	if err := e.cl.Create(context.Background(), j); err != nil {
		e.t.Fatal(err)
	}
	return e.get(name)
}

// rec reconciles the Job through the full reconcileJob path.
func (e *schedEnv) rec(name string) *kubeadpv1alpha1.Job {
	e.t.Helper()
	j := e.get(name)
	if _, err := e.r.reconcileJob(context.Background(), j); err != nil {
		e.t.Fatal(err)
	}
	return e.get(name)
}

func queuedCondition(j *kubeadpv1alpha1.Job) *metav1.Condition {
	return meta.FindStatusCondition(j.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued)
}

// The timeline the queue must keep: the server is not ready when p1 is created
// and p2 shortly after, so p1 is queued for the server while p2 queues behind
// it at capacity. When the server becomes ready, p1 must keep its place and
// run; p2 must wait for p1's whole run.
func TestQueuedJobsRunFirstInFirstOut(t *testing.T) {
	e := newSchedEnv(t, i32(1), func(a *kubeadpv1alpha1.Agent) { a.Status.Ready = false })

	t0 := time.Now().Truncate(time.Second)
	e.freshJob("p1", t0.Add(-12*time.Second))
	e.freshJob("p2", t0.Add(-11*time.Second))

	// p1 is queued while the server is not ready.
	p1 := e.rec("p1")
	if p1.Status.Phase != kubeadpv1alpha1.JobPhaseQueued || p1.Status.QueuedAt == nil {
		t.Fatalf("p1 = %+v", p1.Status)
	}
	if c := queuedCondition(p1); c == nil || c.Status != metav1.ConditionTrue || c.Reason != kubeadpv1alpha1.ReasonAgentServerNotReady {
		t.Fatalf("p1 condition = %+v", c)
	}
	queuedAtP1 := p1.Status.QueuedAt

	// The server becomes ready; p2 then queues at capacity, behind p1.
	var ag kubeadpv1alpha1.Agent
	if err := e.cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "ag"}, &ag); err != nil {
		t.Fatal(err)
	}
	ag.Status.Ready = true
	if err := e.cl.Status().Update(context.Background(), &ag); err != nil {
		t.Fatal(err)
	}
	p2 := e.rec("p2")
	if p2.Status.Phase != kubeadpv1alpha1.JobPhaseQueued || p2.Status.QueuedAt == nil {
		t.Fatalf("p2 = %+v", p2.Status)
	}
	if c := queuedCondition(p2); c == nil || c.Status != metav1.ConditionTrue || c.Reason != kubeadpv1alpha1.ReasonAgentAtCapacity {
		t.Fatalf("p2 condition = %+v", c)
	}
	if p2.Status.QueuedAt.Before(p1.Status.QueuedAt) {
		t.Fatalf("p2 must not be ahead of p1: p1=%v p2=%v", p1.Status.QueuedAt, p2.Status.QueuedAt)
	}

	// Give the queue some real time to pass, like the server rollout on the
	// cluster: p2's wait start must then still not push p1 back.
	time.Sleep(1100 * time.Millisecond)

	// The slot is free: p1, the first in line, is admitted — and keeps its
	// place through the admission round trip instead of being re-queued
	// behind p2.
	p1 = e.rec("p1")
	if p1.Status.Phase != "" {
		t.Fatalf("p1 must be admitted: phase=%s cond=%+v", p1.Status.Phase, queuedCondition(p1))
	}
	if p1.Status.QueuedAt == nil || !p1.Status.QueuedAt.Equal(queuedAtP1) {
		t.Fatalf("p1's queue place must survive the admission: was=%v now=%v", queuedAtP1, p1.Status.QueuedAt)
	}

	p1 = e.rec("p1")
	if p1.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("p1 must start: phase=%s", p1.Status.Phase)
	}
	if p1.Status.QueuedAt != nil {
		t.Fatalf("p1's queue place must be cleared once it runs: %v", p1.Status.QueuedAt)
	}

	// p2 keeps waiting for p1's run.
	p2 = e.rec("p2")
	if p2.Status.Phase != kubeadpv1alpha1.JobPhaseQueued {
		t.Fatalf("p2 must wait for p1: phase=%s cond=%+v", p2.Status.Phase, queuedCondition(p2))
	}
}

// waitsBehind orders by wait start first, then creation time, then name.
func TestWaitsBehindTieBreaksByCreationTimeThenName(t *testing.T) {
	t0 := time.Now().Truncate(time.Second)
	c1 := t0
	c2 := t0.Add(time.Second)

	if !waitsBehind(t0.Add(-time.Second), c2, "z", t0, c1, "a") {
		t.Fatal("an earlier wait start wins over a later creation and a worse name")
	}
	if waitsBehind(t0, c2, "z", t0, c1, "a") {
		t.Fatal("an earlier creation wins over a later one within the same second")
	}
	if !waitsBehind(t0, c1, "z", t0, c2, "a") {
		t.Fatal("the earlier-created Job goes first even with a worse name")
	}
	if !waitsBehind(t0, c1, "a", t0, c1, "b") {
		t.Fatal("same wait start and creation: the name breaks the tie")
	}
	if waitsBehind(t0, c1, "b", t0, c1, "a") {
		t.Fatal("the same Job is never behind itself or overtaken by its name")
	}
}

// A Job that has just been admitted (phase reset to empty by the dequeue)
// still holds its slot: it counts as a waiter until it is pre-occupied.
func TestAnAdmittedJobHoldsItsSlotWhileInitializing(t *testing.T) {
	e := newSchedEnv(t, i32(1), nil)
	other := e.job("other", kubeadpv1alpha1.JobPhaseQueued)
	at := time.Now().Add(-10 * time.Minute)
	e.waitingSince("other", true, at)

	// The admission round trip: phase reset to empty, the wait start kept.
	other = e.get("other")
	other.Status.Phase = ""
	other.Status.QueuedAt = &metav1.Time{Time: at}
	if err := e.cl.Status().Update(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if s, ok := waiterSince(other); !ok {
		t.Fatal("an admitted Job still counts as a waiter")
	} else if s.IsZero() {
		t.Fatal("the admitted Job's wait start must not be lost")
	}

	ok, err := e.r.checkAgentCapacity(context.Background(), "ns", "ag", "new", time.Now(), time.Now(), 1)
	if err != nil || ok {
		t.Fatalf("the slot is still held by the initializing Job: ok=%v err=%v", ok, err)
	}
	ok, err = e.r.checkAgentCapacity(context.Background(), "ns", "ag", "new", time.Now(), time.Now(), 2)
	if err != nil || !ok {
		t.Fatalf("with a second slot a new Job starts: ok=%v err=%v", ok, err)
	}
}

// waiterSince must not report stale waiters: a Job that never waited (empty
// phase, no queuedAt) and a finished Job with a leftover queuedAt.
func TestWaiterSinceIgnoresNonWaitingJobs(t *testing.T) {
	fresh := &kubeadpv1alpha1.Job{}
	if _, ok := waiterSince(fresh); ok {
		t.Fatal("a Job with no status does not wait")
	}

	done := &kubeadpv1alpha1.Job{}
	done.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	at := metav1.NewTime(time.Now().Add(-time.Hour))
	done.Status.QueuedAt = &at
	if _, ok := waiterSince(done); ok {
		t.Fatal("a finished Job with a leftover queuedAt does not wait")
	}

	queued := &kubeadpv1alpha1.Job{}
	queued.Status.Phase = kubeadpv1alpha1.JobPhaseQueued
	queued.Status.QueuedAt = &at
	if s, ok := waiterSince(queued); !ok || !s.Equal(at.Time) {
		t.Fatalf("a queued Job waits since its queuedAt: %v %v", s, ok)
	}
}

// A kill of a Job that waits for a slot ends it at once; it never starts.
func TestKillOfAQueuedJobEndsIt(t *testing.T) {
	e := newSchedEnv(t, i32(1), func(a *kubeadpv1alpha1.Agent) { a.Status.Ready = false })
	e.freshJob("waits", time.Now().Truncate(time.Second).Add(-10*time.Second))
	job := e.rec("waits")
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseQueued {
		t.Fatalf("phase before the kill = %q, want Queued", job.Status.Phase)
	}
	job.Spec.ActionRequests = []kubeadpv1alpha1.JobActionRequest{{ID: "k1", Type: "kill", By: "user"}}
	if err := e.cl.Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second pass must not repeat the kill
		job = e.rec("waits")
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted || job.Status.JobID != "" {
		t.Errorf("after the kill: phase %q, worker job %q, want Completed and none", job.Status.Phase, job.Status.JobID)
	}
	if !meta.IsStatusConditionTrue(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeStopped) {
		t.Error("the Stopped condition is missing")
	}
	if len(job.Status.Actions) != 1 || job.Status.Actions[0].ID != "k1" || job.Status.Actions[0].Result != "killed" {
		t.Errorf("recorded actions = %+v, want the one kill", job.Status.Actions)
	}
}
