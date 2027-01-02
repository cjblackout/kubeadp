// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// schedEnv is a fake cluster with one Agent and a fake worker that counts the retries it receives.
type schedEnv struct {
	t       *testing.T
	r       *JobReconciler
	cl      client.Client
	srv     *httptest.Server
	retries atomic.Int32
	limit   atomic.Bool // the worker answers parallel_limit
	mu      sync.Mutex
	calls   []string
}

func newSchedEnv(t *testing.T, maxJobs *int32, mod func(*kubeadpv1alpha1.Agent)) *schedEnv {
	t.Helper()
	e := &schedEnv{t: t}
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		e.mu.Lock()
		e.calls = append(e.calls, req.Method+" "+req.URL.Path)
		e.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(req.URL.Path, "/retry") {
			if e.limit.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "parallel_limit", "error": "Cannot start new job: 2 job(s) are already running, which reaches the max-parallel limit of 2."})
				return
			}
			e.retries.Add(1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	t.Cleanup(e.srv.Close)

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns"},
		Spec:       kubeadpv1alpha1.AgentSpec{MaxConcurrentJobs: maxJobs, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: e.srv.URL, Ready: true},
	}
	if mod != nil {
		mod(agent)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("ag"), Namespace: "ns"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	project := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "ns"},
		Spec: kubeadpv1alpha1.ProjectSpec{
			Repos: []kubeadpv1alpha1.ProjectRepo{{
				Name: "default",
				Git:  kubeadpv1alpha1.GitContext{Repository: "https://github.com/o/default.git"},
			}},
		},
	}
	e.cl = fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, project).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}, &kubeadpv1alpha1.Agent{}).Build()
	e.r = &JobReconciler{Client: e.cl, Scheme: scheme, Recorder: events.NewFakeRecorder(100)}
	return e
}

// job creates a Job of the Agent in the given phase.
func (e *schedEnv) job(name string, phase kubeadpv1alpha1.JobPhase, reqs ...kubeadpv1alpha1.JobActionRequest) *kubeadpv1alpha1.Job {
	e.t.Helper()
	j := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", Labels: map[string]string{AgentLabelKey: "ag"}},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "ag"}, ActionRequests: reqs},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: phase, JobID: "w-" + name, Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "done"}},
	}
	if err := e.cl.Create(context.Background(), j); err != nil {
		e.t.Fatal(err)
	}
	return j
}

func (e *schedEnv) get(name string) *kubeadpv1alpha1.Job {
	e.t.Helper()
	var j kubeadpv1alpha1.Job
	if err := e.cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: name}, &j); err != nil {
		e.t.Fatal(err)
	}
	return &j
}

// run reconciles the actions of the Job and stores the status, like the controller does.
func (e *schedEnv) run(name string) *kubeadpv1alpha1.Job {
	e.t.Helper()
	j := e.get(name)
	changed, err := e.r.reconcileJobActions(context.Background(), j)
	if err != nil {
		e.t.Fatal(err)
	}
	if changed {
		if err := e.cl.Status().Update(context.Background(), j); err != nil {
			e.t.Fatal(err)
		}
	}
	return e.get(name)
}

func (e *schedEnv) setPhase(name string, p kubeadpv1alpha1.JobPhase) {
	e.t.Helper()
	j := e.get(name)
	j.Status.Phase = p
	if err := e.cl.Status().Update(context.Background(), j); err != nil {
		e.t.Fatal(err)
	}
}

// waitingSince marks the Job as waiting (Queued phase or a waiting retry) since the given time.
func (e *schedEnv) waitingSince(name string, queuedPhase bool, since time.Time) {
	e.t.Helper()
	e.waitingSinceReason(name, queuedPhase, "x", since)
}

// waitingSinceReason is waitingSince with an explicit ActionQueued/Queued reason (used to
// distinguish the pointless waiting-for-agent waits from the busy waits).
func (e *schedEnv) waitingSinceReason(name string, queuedPhase bool, reason string, since time.Time) {
	e.t.Helper()
	j := e.get(name)
	typ := kubeadpv1alpha1.ConditionTypeActionQueued
	if queuedPhase {
		typ = kubeadpv1alpha1.ConditionTypeQueued
		j.Status.Phase = kubeadpv1alpha1.JobPhaseQueued
	}
	j.Status.Conditions = []metav1.Condition{{Type: typ, Status: metav1.ConditionTrue, Reason: reason, Message: "x", LastTransitionTime: metav1.NewTime(since)}}
	if err := e.cl.Status().Update(context.Background(), j); err != nil {
		e.t.Fatal(err)
	}
}

func retryReq(id string) kubeadpv1alpha1.JobActionRequest {
	return kubeadpv1alpha1.JobActionRequest{ID: id, Type: "retry", By: "t"}
}

func i32(v int32) *int32 { return &v }

func condition(j *kubeadpv1alpha1.Job) *metav1.Condition {
	return meta.FindStatusCondition(j.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued)
}

func recorded(j *kubeadpv1alpha1.Job, id string) *kubeadpv1alpha1.JobAction {
	for i := range j.Status.Actions {
		if j.Status.Actions[i].ID == id {
			return &j.Status.Actions[i]
		}
	}
	return nil
}

func TestRetryRunsWhenASlotIsFree(t *testing.T) {
	e := newSchedEnv(t, i32(2), nil)
	e.job("busy", kubeadpv1alpha1.JobPhaseRunning)
	e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
	j := e.run("done")
	if e.retries.Load() != 1 || j.Status.Phase != kubeadpv1alpha1.JobPhaseRunning || recorded(j, "r1") == nil || recorded(j, "r1").Error != "" {
		t.Fatalf("retries=%d phase=%s actions=%+v", e.retries.Load(), j.Status.Phase, j.Status.Actions)
	}
	if c := condition(j); c != nil && c.Status == metav1.ConditionTrue {
		t.Fatalf("nothing waits: %+v", c)
	}
}

// With n Jobs running a retry waits: nothing reaches the worker, no status.actions entry, the reason
// is visible and the Job is looked at again; when a Job finishes the retry runs.
func TestRetryWaitsAtCapacityAndRunsWhenASlotFrees(t *testing.T) {
	e := newSchedEnv(t, i32(2), nil)
	e.job("a", kubeadpv1alpha1.JobPhaseRunning)
	e.job("b", kubeadpv1alpha1.JobPhaseRunning)
	e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))

	j := e.run("done")
	if e.retries.Load() != 0 || recorded(j, "r1") != nil || j.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("the retry must wait: retries=%d actions=%+v phase=%s", e.retries.Load(), j.Status.Actions, j.Status.Phase)
	}
	c := condition(j)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != kubeadpv1alpha1.ReasonActionWaitingForCapacity || !strings.Contains(c.Message, "2 of 2") {
		t.Fatalf("condition = %+v", c)
	}
	if actionRequeueDelay(j) <= 0 {
		t.Fatal("a waiting retry must be looked at again")
	}

	e.setPhase("a", kubeadpv1alpha1.JobPhaseCompleted)
	j = e.run("done")
	if e.retries.Load() != 1 || recorded(j, "r1") == nil || j.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("the retry must run once a slot is free: retries=%d actions=%+v", e.retries.Load(), j.Status.Actions)
	}
	if c := condition(j); c == nil || c.Status != metav1.ConditionFalse {
		t.Fatalf("the waiting mark must be cleared: %+v", c)
	}
}

// One free slot, two waiting retries: the one that waited first goes first; the other keeps waiting.
func TestWaitingRetriesGoInTheOrderTheyWaited(t *testing.T) {
	e := newSchedEnv(t, i32(1), nil)
	e.job("runner", kubeadpv1alpha1.JobPhaseRunning)
	e.job("old", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r-old"))
	e.job("young", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r-young"))
	e.waitingSince("old", false, time.Now().Add(-10*time.Minute))
	e.waitingSince("young", false, time.Now().Add(-1*time.Minute))
	e.setPhase("runner", kubeadpv1alpha1.JobPhaseCompleted) // the slot frees

	young := e.run("young")
	if e.retries.Load() != 0 || recorded(young, "r-young") != nil {
		t.Fatalf("the younger retry must not overtake the older one: retries=%d", e.retries.Load())
	}
	old := e.run("old")
	if e.retries.Load() != 1 || recorded(old, "r-old") == nil {
		t.Fatalf("the older retry runs: retries=%d", e.retries.Load())
	}
	young = e.run("young")
	if e.retries.Load() != 1 || recorded(young, "r-young") != nil {
		t.Fatalf("the younger one waits for the next slot: retries=%d", e.retries.Load())
	}
}

// Two slots free, one waiter ahead: the second slot is not left unused.
func TestAFreeSlotIsNotLeftUnusedBehindAWaiter(t *testing.T) {
	e := newSchedEnv(t, i32(2), nil)
	e.job("old", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r-old"))
	e.waitingSince("old", false, time.Now().Add(-5*time.Minute))
	e.job("young", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r-young"))
	e.waitingSince("young", false, time.Now().Add(-1*time.Minute))
	young := e.run("young")
	if e.retries.Load() != 1 || recorded(young, "r-young") == nil {
		t.Fatalf("0 running + 1 ahead < 2: the younger retry may start: retries=%d", e.retries.Load())
	}
}

// A queued new Job that waited first keeps its place before a retry; a new Job does not jump a waiting retry.
func TestNewJobsAndRetriesShareOneQueue(t *testing.T) {
	e := newSchedEnv(t, i32(1), nil)
	e.job("queued", kubeadpv1alpha1.JobPhaseQueued)
	e.waitingSince("queued", true, time.Now().Add(-5*time.Minute))
	e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
	if j := e.run("done"); e.retries.Load() != 0 || recorded(j, "r1") != nil {
		t.Fatalf("the queued Job waited first: retries=%d", e.retries.Load())
	}

	// A new Job asks while a retry has waited longer.
	e2 := newSchedEnv(t, i32(1), nil)
	e2.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
	e2.waitingSince("done", false, time.Now().Add(-5*time.Minute))
	ok, err := e2.r.checkAgentCapacity(context.Background(), "ns", "ag", "new", time.Now(), time.Now(), 1)
	if err != nil || ok {
		t.Fatalf("a new Job must not jump the waiting retry: ok=%v err=%v", ok, err)
	}
	ok, err = e2.r.checkAgentCapacity(context.Background(), "ns", "ag", "new", time.Now(), time.Now(), 2)
	if err != nil || !ok {
		t.Fatalf("with a second slot the new Job starts: ok=%v err=%v", ok, err)
	}
}

// The worker's own max_parallel is reached: a wait (not recorded), then it runs.
func TestWorkerParallelLimitIsAWaitNotAFailure(t *testing.T) {
	e := newSchedEnv(t, nil, nil)
	e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
	e.limit.Store(true)
	j := e.run("done")
	c := condition(j)
	if recorded(j, "r1") != nil || c == nil || c.Reason != kubeadpv1alpha1.ReasonActionWaitingForWorker || j.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("actions=%+v cond=%+v phase=%s", j.Status.Actions, c, j.Status.Phase)
	}
	e.limit.Store(false)
	j = e.run("done")
	if recorded(j, "r1") == nil || recorded(j, "r1").Error != "" || e.retries.Load() != 1 {
		t.Fatalf("it must run when the worker has room: actions=%+v", j.Status.Actions)
	}
}

func TestRetryWaitsForTheQuotaAndCountsAsAStart(t *testing.T) {
	e := newSchedEnv(t, nil, func(a *kubeadpv1alpha1.Agent) {
		a.Spec.Quota = &kubeadpv1alpha1.QuotaConfig{MaxJobStarts: i32(1), WindowSeconds: i32(3600)}
		a.Status.JobStartHistory = []kubeadpv1alpha1.JobStartRecord{{JobName: "x", JobNamespace: "ns", StartTime: metav1.Now()}}
	})
	e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
	j := e.run("done")
	if c := condition(j); recorded(j, "r1") != nil || c == nil || c.Reason != kubeadpv1alpha1.ReasonActionWaitingForQuota {
		t.Fatalf("the retry waits for the quota: actions=%+v cond=%+v", j.Status.Actions, c)
	}
	if actionRequeueDelay(j) != DefaultQuotaRequeueDelay {
		t.Fatalf("requeue %s", actionRequeueDelay(j))
	}
	// The window passes: the start history is empty, the retry runs and is counted.
	var ag kubeadpv1alpha1.Agent
	_ = e.cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "ag"}, &ag)
	ag.Status.JobStartHistory = nil
	if err := e.cl.Status().Update(context.Background(), &ag); err != nil {
		t.Fatal(err)
	}
	j = e.run("done")
	if recorded(j, "r1") == nil || e.retries.Load() != 1 {
		t.Fatalf("the retry runs: %+v", j.Status.Actions)
	}
	_ = e.cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "ag"}, &ag)
	if len(ag.Status.JobStartHistory) != 1 || ag.Status.JobStartHistory[0].JobName != "done" {
		t.Fatalf("the retry is a start for the quota: %+v", ag.Status.JobStartHistory)
	}
}

func TestRetryWaitsForASuspendedAgent(t *testing.T) {
	e := newSchedEnv(t, nil, func(a *kubeadpv1alpha1.Agent) { a.Spec.Suspend = true })
	e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
	j := e.run("done")
	if c := condition(j); recorded(j, "r1") != nil || c == nil || c.Reason != kubeadpv1alpha1.ReasonActionWaitingForAgent {
		t.Fatalf("cond=%+v", c)
	}
	// A waiting retry counts as work: the standby logic wakes the Agent.
	ar := &AgentReconciler{Client: e.cl}
	n, err := ar.countActiveJobs(context.Background(), "ag", "ns")
	if err != nil || n != 1 {
		t.Fatalf("active jobs = %d, %v", n, err)
	}
}

// A kill cancels the retries that waited before it; a retry requested after the kill is a new request
// and waits for the Agent like any other.
func TestKillCancelsWaitingRetries(t *testing.T) {
	e := newSchedEnv(t, i32(1), nil)
	e.job("busy", kubeadpv1alpha1.JobPhaseRunning)
	e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"), kubeadpv1alpha1.JobActionRequest{ID: "k1", Type: "kill"}, retryReq("r2"))
	j := e.run("done")
	if a := recorded(j, "r1"); a == nil || !strings.Contains(a.Error, "cancelled") {
		t.Fatalf("r1 must be cancelled by the kill: %+v", j.Status.Actions)
	}
	if recorded(j, "k1") == nil || recorded(j, "r2") != nil || e.retries.Load() != 0 {
		t.Fatalf("the kill runs, the later retry waits: actions=%+v retries=%d", j.Status.Actions, e.retries.Load())
	}
	if c := condition(j); c == nil || c.Status != metav1.ConditionTrue || !strings.Contains(c.Message, "1 retry") {
		t.Fatalf("only r2 waits: %+v", c)
	}
}

func TestStoppedJobDoesNotStartARetry(t *testing.T) {
	e := newSchedEnv(t, nil, nil)
	j := e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
	j.Annotations = map[string]string{AnnotationStop: "true"}
	if err := e.cl.Update(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	got := e.run("done")
	if a := recorded(got, "r1"); a == nil || !strings.Contains(a.Error, "stopped") || e.retries.Load() != 0 {
		t.Fatalf("actions=%+v retries=%d", got.Status.Actions, e.retries.Load())
	}
}

// Stop, then Retry continues the Job: the stop mark goes away, or the new run would end at once.
func TestRetryAfterACarriedOutStopRunsTheJobAgain(t *testing.T) {
	e := newSchedEnv(t, nil, nil)
	j := e.job("stopped", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
	j.Status.Conditions = []metav1.Condition{{Type: kubeadpv1alpha1.ConditionTypeStopped, Status: metav1.ConditionTrue,
		Reason: kubeadpv1alpha1.ReasonUserStopped, LastTransitionTime: metav1.Now()}}
	if err := e.cl.Status().Update(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	j.Annotations = map[string]string{AnnotationStop: "true", "keep": "me"}
	if err := e.cl.Update(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	got := e.run("stopped")
	if a := recorded(got, "r1"); a == nil || a.Error != "" || e.retries.Load() != 1 {
		t.Fatalf("actions=%+v retries=%d", got.Status.Actions, e.retries.Load())
	}
	if isJobStoppedByUser(got) || got.Annotations["keep"] != "me" || got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("annotations=%v phase=%s", got.Annotations, got.Status.Phase)
	}
}

// A stop cancels the retry that waits for a slot, and does not refuse the next one.
func TestStopCancelsOnlyTheWaitingRetry(t *testing.T) {
	e := newSchedEnv(t, nil, nil)
	j := e.job("waits", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
	j.Annotations = map[string]string{AnnotationStop: "true"}
	if err := e.cl.Update(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	e.waitingSince("waits", false, time.Now())
	got := e.run("waits")
	if a := recorded(got, "r1"); a == nil || !strings.Contains(a.Error, "stopped") || isJobStoppedByUser(got) {
		t.Fatalf("actions=%+v annotations=%v", got.Status.Actions, got.Annotations)
	}
	got.Spec.ActionRequests = append(got.Spec.ActionRequests, retryReq("r2"))
	if err := e.cl.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	if got = e.run("waits"); recorded(got, "r2") == nil || recorded(got, "r2").Error != "" || e.retries.Load() != 1 {
		t.Fatalf("actions=%+v retries=%d", got.Status.Actions, e.retries.Load())
	}
}

// A retry is given up only for an Agent that has not run for actionQueueTimeout; the time it waited
// for a slot before does not count, and its place in the queue stays.
func TestWaitingRetryTimesOutOnlyWhenTheWaitIsPointless(t *testing.T) {
	old := actionQueueTimeout
	actionQueueTimeout = time.Minute
	defer func() { actionQueueTimeout = old }()

	waiting := time.Now().Add(-25 * time.Minute).Truncate(time.Second)
	down := func(since time.Duration) func(*kubeadpv1alpha1.Agent) {
		return func(a *kubeadpv1alpha1.Agent) {
			a.Spec.Suspend = true
			a.Status.Conditions = []metav1.Condition{{Type: AgentConditionServerReady, Status: metav1.ConditionFalse,
				Reason: "Suspended", LastTransitionTime: metav1.NewTime(time.Now().Add(-since))}}
		}
	}
	for name, tc := range map[string]struct {
		agent  func(*kubeadpv1alpha1.Agent)
		reason string
		drop   bool
	}{
		"busy Agent":                 {nil, kubeadpv1alpha1.ReasonActionWaitingForCapacity, false},
		"Agent down for a moment":    {down(10 * time.Second), kubeadpv1alpha1.ReasonActionWaitingForAgent, false},
		"Agent down for a long time": {down(2 * time.Minute), "", true},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSchedEnv(t, i32(1), tc.agent)
			e.job("busy", kubeadpv1alpha1.JobPhaseRunning)
			e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"))
			e.waitingSinceReason("done", false, kubeadpv1alpha1.ReasonActionWaitingForCapacity, waiting)
			e.run("done")
			j := e.run("done")
			if dropped := recorded(j, "r1") != nil; dropped != tc.drop {
				t.Fatalf("dropped=%v, want %v: %+v", dropped, tc.drop, j.Status.Actions)
			}
			if c := condition(j); !tc.drop && (c == nil || c.Reason != tc.reason || !c.LastTransitionTime.Time.Equal(waiting)) {
				t.Fatalf("the retry must keep its place and tell the reason %q: %+v", tc.reason, c)
			}
		})
	}
}

// A second retry of a Job whose first retry was just admitted needs no slot (the Job runs again) and
// is not queued: the worker answers it.
func TestSecondRetryAfterAdmissionIsNotQueued(t *testing.T) {
	e := newSchedEnv(t, i32(1), nil)
	e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"), retryReq("r2"))
	j := e.run("done")
	if recorded(j, "r1") == nil || recorded(j, "r2") == nil {
		t.Fatalf("both are decided: %+v", j.Status.Actions)
	}
	if c := condition(j); c != nil && c.Status == metav1.ConditionTrue {
		t.Fatalf("nothing waits: %+v", c)
	}
}

// Other actions are never held back by a waiting retry.
func TestOtherActionsAreNotHeldBehindAWaitingRetry(t *testing.T) {
	e := newSchedEnv(t, i32(1), nil)
	e.job("busy", kubeadpv1alpha1.JobPhaseRunning)
	e.job("done", kubeadpv1alpha1.JobPhaseCompleted, retryReq("r1"), kubeadpv1alpha1.JobActionRequest{ID: "c1", Type: "commit"})
	j := e.run("done")
	if recorded(j, "c1") == nil || recorded(j, "r1") != nil {
		t.Fatalf("commit runs, the retry waits: %+v", j.Status.Actions)
	}
}

func TestACleanupNeverDeletesAJobWithAWaitingRetry(t *testing.T) {
	j := &kubeadpv1alpha1.Job{Status: kubeadpv1alpha1.JobExecutionStatus{Conditions: []metav1.Condition{
		{Type: kubeadpv1alpha1.ConditionTypeActionQueued, Status: metav1.ConditionTrue, Reason: "r"}}}}
	if !actionQueued(j) || actionRequeueDelay(j) <= 0 {
		t.Fatal("a Job with a waiting retry is marked")
	}
}

func TestWorkerParallelLimitDetection(t *testing.T) {
	if !isWorkerAtParallelLimit(&kubeadp.APIError{Status: 400, Code: "parallel_limit", Message: "x"}) {
		t.Fatal("the worker's parallel_limit code")
	}
	if !isWorkerAtParallelLimit(errors.New("Cannot start new job: reaches the max-parallel limit of 3")) {
		t.Fatal("the worker's message")
	}
	if isWorkerAtParallelLimit(&kubeadp.APIError{Status: 409, Code: "conflict", Message: "running"}) || isWorkerAtParallelLimit(nil) {
		t.Fatal("other errors are failures")
	}
}

func TestRemovingRetryAnnotationClearsActionQueuedAndFreesSlot(t *testing.T) {
	e := newSchedEnv(t, i32(1), nil)
	e.job("busy", kubeadpv1alpha1.JobPhaseRunning)
	done := e.job("done", kubeadpv1alpha1.JobPhaseCompleted)
	done.Annotations = map[string]string{kubeadpv1alpha1.AnnotationRetryNonce: "n1"}
	if err := e.cl.Update(context.Background(), done); err != nil {
		t.Fatal(err)
	}

	j := e.run("done")
	if c := condition(j); c == nil || c.Status != metav1.ConditionTrue || c.Reason != kubeadpv1alpha1.ReasonActionWaitingForCapacity {
		t.Fatalf("expected ActionQueued=True, got %+v", c)
	}

	// Removing the annotation must clear ActionQueued so it no longer reserves a slot.
	delete(j.Annotations, kubeadpv1alpha1.AnnotationRetryNonce)
	if err := e.cl.Update(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	j = e.run("done")
	if c := condition(j); c == nil || c.Status != metav1.ConditionFalse {
		t.Fatalf("expected ActionQueued=False after removing annotation, got %+v", c)
	}
	if _, ok := waiterSince(j); ok {
		t.Fatal("job with cleared ActionQueued must not be a waiter")
	}
}
