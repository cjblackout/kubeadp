// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakekubeadp "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
	"github.com/cjblackout/kubeadp/internal/teams"
)

func ctrlRequest(name, namespace string) ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: namespace}}
}

func adoptionTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadpv1alpha1: %v", err)
	}
	return scheme
}

// adoptionFixtures builds an orchestrator + a grouped worker whose status URL
// points at the fake worker, plus the group Secret.
func adoptionFixtures(t *testing.T, jobs ...*kubeadp.Job) (*fakekubeadp.Worker, []client.Object) {
	t.Helper()
	workerSrv := fakekubeadp.New("team-token")
	t.Cleanup(workerSrv.Close)
	for _, j := range jobs {
		workerSrv.AddJob(j)
	}

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{
					Enabled: boolPtr(true), MaxActiveJobs: 200,
				},
			},
		},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "uid-worker"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}

	return workerSrv, []client.Object{orch, worker, secret}
}

func newAdoptionReconciler(t *testing.T, objs ...client.Object) *JobAdoptionReconciler {
	t.Helper()
	cl := fake.NewClientBuilder().WithScheme(adoptionTestScheme(t)).WithObjects(objs...).
		WithStatusSubresource(&kubeadpv1alpha1.Agent{}).Build()
	return &JobAdoptionReconciler{Client: cl, Scheme: adoptionTestScheme(t)}
}

func TestAdoptionCreatesJobCR(t *testing.T) {
	created := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	workerJob := &kubeadp.Job{
		JobID:     "4f2a1c09",
		Status:    "running",
		Project:   "default",
		Prompt:    "first line\nsecond line",
		CreatedAt: created,
		Origin:    "session",
	}
	workerSrv, _ := adoptionFixtures(t, workerJob)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: 200},
			},
		},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "uid-worker"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}

	r := newAdoptionReconciler(t, orch, worker, secret)
	ctx := context.Background()

	res, err := r.Reconcile(ctx, ctrlRequest("worker", "default"))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.RequeueAfter <= 0 {
		t.Fatalf("expected a periodic requeue, got %+v", res)
	}

	got := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "adopted-worker-4f2a1c09", Namespace: "default"}, got); err != nil {
		t.Fatalf("adopted Job not created: %v", err)
	}
	if got.Spec.Attach == nil || got.Spec.Attach.JobID != "4f2a1c09" {
		t.Fatalf("unexpected attach %+v", got.Spec.Attach)
	}
	if got.Spec.AgentRef == nil || got.Spec.AgentRef.Name != "worker" {
		t.Fatalf("unexpected agentRef %+v", got.Spec.AgentRef)
	}
	if got.Spec.Project != "web" || got.Spec.Repository != "" {
		t.Fatalf("a repository of no Project counts for the main Project, got %q/%q", got.Spec.Project, got.Spec.Repository)
	}
	if got.Labels[teams.OriginLabel] != "session" || got.Labels[teams.TeamLabel] != "team" || got.Labels[AdoptionLabelApp] != "true" {
		t.Fatalf("unexpected labels %+v", got.Labels)
	}
	if got.Annotations[kubeadpv1alpha1.AnnotationAdoptedPrompt] != "first line" {
		t.Fatalf("unexpected adopted-prompt %q", got.Annotations[kubeadpv1alpha1.AnnotationAdoptedPrompt])
	}
}

func TestAdoptionIdempotent(t *testing.T) {
	workerJob := &kubeadp.Job{JobID: "abc12345", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	workerSrv, _ := adoptionFixtures(t, workerJob)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: 200},
			},
		},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "uid-worker"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}
	r := newAdoptionReconciler(t, orch, worker, secret)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
			t.Fatalf("reconcile pass %d: %v", i, err)
		}
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(ctx, &list, client.InNamespace("default")); err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("expected exactly one adopted Job after repeated reconciles, got %d", len(list.Items))
	}
}

func TestAdoptionSkipsTombstoned(t *testing.T) {
	workerJob := &kubeadp.Job{JobID: "deadbeef", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	workerSrv, _ := adoptionFixtures(t, workerJob)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: 200},
			},
		},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "uid-worker"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}
	tombstone := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-adoption-tombstones", Namespace: "default"},
		Data:       map[string]string{"deadbeef": time.Now().UTC().Format(time.RFC3339)},
	}
	r := newAdoptionReconciler(t, orch, worker, secret, tombstone)
	ctx := context.Background()

	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(ctx, &list, client.InNamespace("default")); err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("expected tombstoned job not to be adopted, got %d Jobs", len(list.Items))
	}
}

func TestAdoptionCapPausesAndSetsCondition(t *testing.T) {
	// Two worker jobs pending adoption; cap of 1 -> one adopted, condition set.
	w1 := &kubeadp.Job{JobID: "aaa11111", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	w2 := &kubeadp.Job{JobID: "bbb22222", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	workerSrv, _ := adoptionFixtures(t, w1, w2)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: 1},
			},
		},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "uid-worker"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}
	r := newAdoptionReconciler(t, orch, worker, secret)
	ctx := context.Background()

	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(ctx, &list, client.InNamespace("default")); err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("expected 1 adopted Job under cap of 1, got %d", len(list.Items))
	}
	gotOrch := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "orch", Namespace: "default"}, gotOrch); err != nil {
		t.Fatalf("get orch: %v", err)
	}
	cond := findCondition(gotOrch.Status.Conditions, AdoptionConditionAdoptionCapped)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != AdoptionReasonCapReached {
		t.Fatalf("expected AdoptionCapped True/CapReached, got %+v", cond)
	}
}

func TestAdoptionSkipsFinishedOlderThanLookback(t *testing.T) {
	old := time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	workerJob := &kubeadp.Job{JobID: "old99999", Status: "done", CreatedAt: old}
	workerSrv, _ := adoptionFixtures(t, workerJob)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: 200},
			},
		},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "uid-worker"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}
	r := newAdoptionReconciler(t, orch, worker, secret)
	ctx := context.Background()

	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(ctx, &list, client.InNamespace("default")); err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("expected finished job older than lookback not adopted, got %d Jobs", len(list.Items))
	}
}

func TestAdoptionDisabled(t *testing.T) {
	workerJob := &kubeadp.Job{JobID: "ccc33333", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	workerSrv, _ := adoptionFixtures(t, workerJob)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(false), MaxActiveJobs: 200},
			},
		},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "uid-worker"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}
	r := newAdoptionReconciler(t, orch, worker, secret)
	ctx := context.Background()

	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(ctx, &list, client.InNamespace("default")); err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("expected no adoptions when disabled, got %d Jobs", len(list.Items))
	}
}

type captureLogSink struct {
	mu   sync.Mutex
	msgs []string
}

func (s *captureLogSink) Init(logr.RuntimeInfo) {}
func (s *captureLogSink) Enabled(level int) bool {
	return level == 0
}
func (s *captureLogSink) Info(level int, msg string, keysAndValues ...any) {
	if level != 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, msg)
}
func (s *captureLogSink) Error(_ error, msg string, _ ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, msg)
}
func (s *captureLogSink) WithValues(_ ...any) logr.LogSink { return s }
func (s *captureLogSink) WithName(_ string) logr.LogSink   { return s }

func (s *captureLogSink) messages() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.msgs))
	copy(out, s.msgs)
	return out
}

func TestAdoptionSkipsSuspendedWorker(t *testing.T) {
	workerJob := &kubeadp.Job{JobID: "sus11111", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	workerSrv, objs := adoptionFixtures(t, workerJob)
	worker := objs[1].(*kubeadpv1alpha1.Agent)
	worker.Spec.Suspend = true

	r := newAdoptionReconciler(t, objs...)
	res, err := r.Reconcile(context.Background(), ctrlRequest("worker", "default"))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected no periodic requeue for suspended worker, got %v", res.RequeueAfter)
	}
	if got := len(workerSrv.Requests()); got != 0 {
		t.Fatalf("expected suspended worker never to be called, got %d requests", got)
	}
}

func TestAdoptionSkipsUnreachableWorker(t *testing.T) {
	workerJob := &kubeadp.Job{JobID: "unr11111", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	workerSrv, objs := adoptionFixtures(t, workerJob)
	worker := objs[1].(*kubeadpv1alpha1.Agent)
	worker.Status.Conditions = []metav1.Condition{
		{
			Type:               kubeadpv1alpha1.ConditionTypeWorkerReachable,
			Status:             metav1.ConditionFalse,
			Reason:             "WorkerUnreachable",
			LastTransitionTime: metav1.Now(),
		},
	}

	r := newAdoptionReconciler(t, objs...)
	res, err := r.Reconcile(context.Background(), ctrlRequest("worker", "default"))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected no periodic requeue for unreachable worker, got %v", res.RequeueAfter)
	}
	if got := len(workerSrv.Requests()); got != 0 {
		t.Fatalf("expected unreachable worker never to be called, got %d requests", got)
	}
}

func TestAdoptionSkipsDeletingWorker(t *testing.T) {
	workerJob := &kubeadp.Job{JobID: "del11111", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	workerSrv, objs := adoptionFixtures(t, workerJob)
	worker := objs[1].(*kubeadpv1alpha1.Agent)
	now := metav1.Now()
	worker.DeletionTimestamp = &now
	worker.Finalizers = []string{"kubeadp.io/test-finalizer"}

	r := newAdoptionReconciler(t, objs...)
	res, err := r.Reconcile(context.Background(), ctrlRequest("worker", "default"))
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected no periodic requeue for deleting worker, got %v", res.RequeueAfter)
	}
	if got := len(workerSrv.Requests()); got != 0 {
		t.Fatalf("expected deleting worker never to be called, got %d requests", got)
	}
}

func TestAdoptionBurstBoundedByInterval(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	clk := &fakePassiveClock{now: t0}

	workerSrv, objs := adoptionFixtures(t)
	r := newAdoptionReconciler(t, objs...)
	r.Clock = clk
	ctx := context.Background()

	for i := 0; i < 10; i++ {
		res, err := r.Reconcile(ctx, ctrlRequest("worker", "default"))
		if err != nil {
			t.Fatalf("reconcile %d: %v", i, err)
		}
		if i == 0 && res.RequeueAfter != AdoptionDefaultInterval {
			t.Fatalf("expected full interval requeue on first poll, got %v", res.RequeueAfter)
		}
		clk.Step(time.Second)
	}
	if got := len(workerSrv.Requests()); got != 1 {
		t.Fatalf("expected burst of events within interval to call worker once, got %d", got)
	}

	// Advance past the remaining interval and ensure the next poll fires.
	clk.Step(AdoptionDefaultInterval)
	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile after interval: %v", err)
	}
	if got := len(workerSrv.Requests()); got != 2 {
		t.Fatalf("expected second poll after interval elapsed, got %d", got)
	}
}

func TestAdoptionResumePollsPromptly(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	clk := &fakePassiveClock{now: t0}

	workerSrv, objs := adoptionFixtures(t)
	r := newAdoptionReconciler(t, objs...)
	r.Clock = clk
	ctx := context.Background()

	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("initial reconcile: %v", err)
	}
	if got := len(workerSrv.Requests()); got != 1 {
		t.Fatalf("expected 1 request on initial poll, got %d", got)
	}

	// Suspend worker within the interval.
	clk.Step(5 * time.Second)
	worker := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "worker", Namespace: "default"}, worker); err != nil {
		t.Fatalf("get worker: %v", err)
	}
	worker.Spec.Suspend = true
	if err := r.Update(ctx, worker); err != nil {
		t.Fatalf("suspend worker: %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("suspended reconcile: %v", err)
	}
	if got := len(workerSrv.Requests()); got != 1 {
		t.Fatalf("expected suspended worker not to be called, got %d", got)
	}

	// Resume worker still well within the original 30s interval.
	clk.Step(5 * time.Second)
	worker.Spec.Suspend = false
	if err := r.Update(ctx, worker); err != nil {
		t.Fatalf("resume worker: %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("resumed reconcile: %v", err)
	}
	if got := len(workerSrv.Requests()); got != 2 {
		t.Fatalf("expected resumed worker to be polled promptly, got %d", got)
	}
}

func TestAdoptionWorkerReconcileDoesNotFanOut(t *testing.T) {
	srvA := fakekubeadp.New("team-token")
	t.Cleanup(srvA.Close)
	srvB := fakekubeadp.New("team-token")
	t.Cleanup(srvB.Close)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: 200},
			},
		},
	}
	workerA := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-a", Namespace: "default", UID: "uid-a"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: srvA.URL(), Ready: true},
	}
	workerB := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-b", Namespace: "default", UID: "uid-b"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: srvB.URL(), Ready: true},
	}
	secretA := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-a-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}
	secretB := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-b-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}

	r := newAdoptionReconciler(t, orch, workerA, workerB, secretA, secretB)
	if _, err := r.Reconcile(context.Background(), ctrlRequest("worker-a", "default")); err != nil {
		t.Fatalf("reconcile worker-a: %v", err)
	}
	if got := len(srvA.Requests()); got != 1 {
		t.Fatalf("expected worker-a to be called once, got %d", got)
	}
	if got := len(srvB.Requests()); got != 0 {
		t.Fatalf("expected worker-b not to be called when reconciling worker-a, got %d", got)
	}
}

func TestAdoptionHealthyWorkerAdoptedNextToBrokenWorker(t *testing.T) {
	healthySrv := fakekubeadp.New("team-token")
	t.Cleanup(healthySrv.Close)
	healthySrv.AddJob(&kubeadp.Job{
		JobID:     "ok123456",
		Status:    "running",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})

	brokenSrv := fakekubeadp.New("team-token")
	brokenURL := brokenSrv.URL()
	brokenSrv.Close()

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: 200},
			},
		},
	}
	brokenWorker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a-broken", Namespace: "default", UID: "uid-broken"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: brokenURL, Ready: true},
	}
	healthyWorker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "z-healthy", Namespace: "default", UID: "uid-healthy"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: healthySrv.URL(), Ready: true},
	}
	secretBroken := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "a-broken-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}
	secretHealthy := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "z-healthy-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}

	r := newAdoptionReconciler(t, orch, brokenWorker, healthyWorker, secretBroken, secretHealthy)
	ctx := context.Background()

	if _, err := r.Reconcile(ctx, ctrlRequest("orch", "default")); err != nil {
		t.Fatalf("reconcile orch: %v", err)
	}
	got := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "adopted-z-healthy-ok123456", Namespace: "default"}, got); err != nil {
		t.Fatalf("expected healthy worker job to be adopted despite broken sibling: %v", err)
	}
}

func TestAdoptionStateChangeLogging(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	clk := &fakePassiveClock{now: t0}

	workerSrv, objs := adoptionFixtures(t)
	workerSrv.InjectFailure("GET /api/v1/jobs", fakekubeadp.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})

	r := newAdoptionReconciler(t, objs...)
	r.Clock = clk
	sink := &captureLogSink{}
	ctx := ctrl.LoggerInto(context.Background(), logr.New(sink))

	// First failure: logs once.
	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile 1: %v", err)
	}
	if msgs := sink.messages(); len(msgs) != 1 || msgs[0] != "listing worker jobs failed; adoption deferred" {
		t.Fatalf("expected 1 failure log, got %v", msgs)
	}

	// Second failure after interval: no duplicate log.
	clk.Step(AdoptionDefaultInterval)
	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile 2: %v", err)
	}
	if msgs := sink.messages(); len(msgs) != 1 {
		t.Fatalf("expected no duplicate failure log on steady failing state, got %v", msgs)
	}

	// Recovery: logs once.
	workerSrv.ClearFailures()
	clk.Step(AdoptionDefaultInterval)
	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile 3: %v", err)
	}
	if msgs := sink.messages(); len(msgs) != 2 || msgs[1] != "listing worker jobs recovered" {
		t.Fatalf("expected recovery log on transition back to healthy, got %v", msgs)
	}
}

func TestAdoptionPredicates(t *testing.T) {
	ap := adoptionAgentPredicate()
	base := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "w", Namespace: "default", Generation: 1},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: "http://w:8002",
			Conditions: []metav1.Condition{
				{Type: kubeadpv1alpha1.ConditionTypeWorkerReachable, Status: metav1.ConditionTrue},
			},
		},
	}

	// Status-only noise (e.g. LastSyncTime or AdoptionCapped) is filtered out.
	noisy := base.DeepCopy()
	now := metav1.Now()
	noisy.Status.Worker = &kubeadpv1alpha1.WorkerStatus{LastSyncTime: &now}
	noisy.Status.Conditions = append(noisy.Status.Conditions, metav1.Condition{
		Type: AdoptionConditionAdoptionCapped, Status: metav1.ConditionFalse,
	})
	if ap.Update(event.UpdateEvent{ObjectOld: base, ObjectNew: noisy}) {
		t.Fatalf("expected status-only Agent update to be ignored")
	}

	// Generation change (e.g. spec.suspend) passes.
	resumed := base.DeepCopy()
	resumed.Generation = 2
	if !ap.Update(event.UpdateEvent{ObjectOld: base, ObjectNew: resumed}) {
		t.Fatalf("expected Generation change on Agent to pass")
	}

	// WorkerReachable flip passes.
	unreach := base.DeepCopy()
	unreach.Status.Conditions[0].Status = metav1.ConditionFalse
	if !ap.Update(event.UpdateEvent{ObjectOld: base, ObjectNew: unreach}) {
		t.Fatalf("expected WorkerReachable transition to pass")
	}

	jp := adoptionJobPredicate()
	jobBase := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "w"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "job-1"},
	}

	// Status noise on the same phase and job ID is filtered out.
	jobNoisy := jobBase.DeepCopy()
	jobNoisy.Status.Conditions = []metav1.Condition{{Type: "Progress", Status: metav1.ConditionTrue}}
	if jp.Update(event.UpdateEvent{ObjectOld: jobBase, ObjectNew: jobNoisy}) {
		t.Fatalf("expected noisy Job status update to be ignored")
	}

	// Phase becoming terminal passes.
	jobDone := jobBase.DeepCopy()
	jobDone.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	if !jp.Update(event.UpdateEvent{ObjectOld: jobBase, ObjectNew: jobDone}) {
		t.Fatalf("expected terminal Job phase transition to pass")
	}
}

// TestAdoptionSkipsJobOwnedByUID covers the race that produced duplicate Jobs: a
// submitted Job CR whose status.jobId has not been written yet, but whose UID
// the worker recorded as the idempotency key of the job it started. The
// adoption reconciler must NOT create a second, adopted Job object for it.
func TestAdoptionSkipsJobOwnedByUID(t *testing.T) {
	workerJob := &kubeadp.Job{
		JobID:          "aaa11111",
		Status:         "running",
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
		IdempotencyKey: "uid-submitted",
	}
	workerSrv, _ := adoptionFixtures(t, workerJob)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: 200},
			},
		},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "uid-worker"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}
	// The submitted Job CR: it knows its UID but has not written status.jobId yet.
	submitted := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "submitted", Namespace: "default", UID: "uid-submitted"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker"}},
	}
	r := newAdoptionReconciler(t, orch, worker, secret, submitted)

	if _, err := r.Reconcile(context.Background(), ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatalf("list: %v", err)
	}
	for i := range list.Items {
		if list.Items[i].Name == "adopted-worker-aaa11111" {
			t.Fatalf("a second, adopted Job was created for a worker job an existing Job already started")
		}
	}
	if len(list.Items) != 1 {
		t.Fatalf("expected only the submitted Job, got %d", len(list.Items))
	}
}

// TestAdoptionStillAdoptsGenuinelyForeignWorkerJob ensures the idempotency-key
// guard does not over-block: a worker job whose idempotency key matches no
// existing Job's UID (or has none) is still adopted as before.
func TestAdoptionStillAdoptsGenuinelyForeignWorkerJob(t *testing.T) {
	foreign := &kubeadp.Job{
		JobID:          "ccc33333",
		Status:         "running",
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
		IdempotencyKey: "uid-other-namespace",
	}
	noKey := &kubeadp.Job{
		JobID:     "ddd44444",
		Status:    "running",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	workerSrv, _ := adoptionFixtures(t, foreign, noKey)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default", UID: "uid-orch"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:    kubeadpv1alpha1.AgentRoleOrchestrator,
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{Enabled: boolPtr(true), MaxActiveJobs: 200},
			},
		},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default", UID: "uid-worker"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("team-token")},
	}
	r := newAdoptionReconciler(t, orch, worker, secret)

	if _, err := r.Reconcile(context.Background(), ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatalf("list: %v", err)
	}
	byName := map[string]*kubeadpv1alpha1.Job{}
	for i := range list.Items {
		byName[list.Items[i].Name] = &list.Items[i]
	}
	if j := byName["adopted-worker-ccc33333"]; j == nil || j.Spec.Attach == nil || j.Spec.Attach.JobID != "ccc33333" {
		t.Fatalf("foreign worker job (key matching no Job UID) should still be adopted: %+v", byName)
	}
	if j := byName["adopted-worker-ddd44444"]; j == nil || j.Spec.Attach == nil || j.Spec.Attach.JobID != "ddd44444" {
		t.Fatalf("worker job with no idempotency key should still be adopted: %+v", byName)
	}
}

// TestAdoptionRetriesA2AIdentityAfterCreate covers the case where the Job CR is
// created but attaching the A2A identity fails right after. The next pass must
// attach it, not just find the Job and stop.
func TestAdoptionRetriesA2AIdentityAfterCreate(t *testing.T) {
	workerJob := &kubeadp.Job{JobID: "idfail01", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	_, objs := adoptionFixtures(t, workerJob)

	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	// A recent CreationTimestamp keeps the pre-adopted identity out of the
	// orphan GC window, so the pass under test sees it.
	created := metav1.NewTime(t0.Add(-time.Minute))

	saName := a2a.JobSAName("idfail01")
	unadoptedSA := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name: saName, Namespace: "default",
			CreationTimestamp: created,
			Labels:            map[string]string{unadoptedJobLabel: "idfail01"},
		},
	}
	unadoptedSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: saName, Namespace: "default",
			CreationTimestamp: created,
			Labels:            map[string]string{unadoptedJobLabel: "idfail01"},
		},
	}

	var failSAUpdate atomic.Bool
	failSAUpdate.Store(true)
	cl := fake.NewClientBuilder().WithScheme(adoptionTestScheme(t)).WithObjects(objs...).
		WithObjects(unadoptedSA, unadoptedSecret).
		WithStatusSubresource(&kubeadpv1alpha1.Agent{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, isSA := obj.(*corev1.ServiceAccount); isSA && failSAUpdate.Load() {
					return errors.New("SA update failed")
				}
				return c.Update(ctx, obj, opts...)
			},
		}).Build()

	clk := &fakePassiveClock{now: t0}
	r := &JobAdoptionReconciler{Client: cl, Scheme: adoptionTestScheme(t), Clock: clk}
	ctx := context.Background()

	// First pass: the Job CR is created, the identity attachment fails.
	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err == nil {
		t.Fatalf("expected an error when the A2A identity attachment fails")
	}
	job := &kubeadpv1alpha1.Job{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "adopted-worker-idfail01", Namespace: "default"}, job); err != nil {
		t.Fatalf("expected the Job CR to be created: %v", err)
	}
	var sa corev1.ServiceAccount
	if err := cl.Get(ctx, types.NamespacedName{Name: saName, Namespace: "default"}, &sa); err != nil {
		t.Fatalf("get SA: %v", err)
	}
	if len(sa.OwnerReferences) != 0 {
		t.Fatalf("expected the SA to be unowned after the failed pass, got %+v", sa.OwnerReferences)
	}

	// Second pass: the identity must be attached even though the Job exists.
	failSAUpdate.Store(false)
	clk.Step(AdoptionDefaultInterval)
	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("expected the retry pass to succeed: %v", err)
	}
	if err := cl.Get(ctx, types.NamespacedName{Name: saName, Namespace: "default"}, &sa); err != nil {
		t.Fatalf("get SA after retry: %v", err)
	}
	if len(sa.OwnerReferences) != 1 || sa.OwnerReferences[0].UID != job.UID {
		t.Fatalf("expected the SA to be owned by the adopted Job, got %+v", sa.OwnerReferences)
	}
	if _, ok := sa.Labels[unadoptedJobLabel]; ok {
		t.Fatalf("expected the unadopted label to be cleared")
	}
}

// TestAdoptionCountListFailureBlocksAdoption ensures a failed count of adopted
// Jobs stops the pass instead of treating the cap as empty.
func TestAdoptionCountListFailureBlocksAdoption(t *testing.T) {
	workerJob := &kubeadp.Job{JobID: "count123", Status: "running", CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	_, objs := adoptionFixtures(t, workerJob)

	var jobLists atomic.Int32
	failCount := true
	cl := fake.NewClientBuilder().WithScheme(adoptionTestScheme(t)).WithObjects(objs...).
		WithStatusSubresource(&kubeadpv1alpha1.Agent{}).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
				if _, isJobs := list.(*kubeadpv1alpha1.JobList); isJobs {
					// The first JobList call is indexExistingJobs; the second is
					// the cap count, which this test fails.
					if failCount && jobLists.Add(1) == 2 {
						return errors.New("count list failed")
					}
				}
				return c.List(ctx, list, opts...)
			},
		}).Build()

	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	clk := &fakePassiveClock{now: t0}
	r := &JobAdoptionReconciler{Client: cl, Scheme: adoptionTestScheme(t), Clock: clk}
	ctx := context.Background()

	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err == nil {
		t.Fatalf("expected reconcile to fail when counting adopted Jobs fails")
	}
	var list kubeadpv1alpha1.JobList
	if err := cl.List(ctx, &list, client.InNamespace("default")); err != nil {
		t.Fatalf("list Jobs: %v", err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("expected no adoptions when the cap count fails, got %d Jobs", len(list.Items))
	}

	// Once the list works again, adoption proceeds.
	failCount = false
	clk.Step(AdoptionDefaultInterval)
	if _, err := r.Reconcile(ctx, ctrlRequest("worker", "default")); err != nil {
		t.Fatalf("reconcile after recovery: %v", err)
	}
	if err := cl.List(ctx, &list, client.InNamespace("default")); err != nil {
		t.Fatalf("list Jobs 2: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("expected the pending job to be adopted once the count works, got %d Jobs", len(list.Items))
	}
}
