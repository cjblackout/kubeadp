// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakekubeadp "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
	"github.com/cjblackout/kubeadp/internal/teams"
	ctrl "sigs.k8s.io/controller-runtime"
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
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-team", Namespace: "default"},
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
		JobsetID:  "jobset-1",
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
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-team", Namespace: "default"},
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
	if got.Labels[teams.OriginLabel] != "session" || got.Labels[teams.TeamLabel] != "team" || got.Labels[teams.OriginSessionLabel] != "jobset-1" || got.Labels[AdoptionLabelApp] != "true" {
		t.Fatalf("unexpected labels %+v", got.Labels)
	}
	if got.Annotations[kubeadpv1alpha1.AnnotationAdoptedFrom] != "jobset-1" {
		t.Fatalf("unexpected adopted-from %q", got.Annotations[kubeadpv1alpha1.AnnotationAdoptedFrom])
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
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-team", Namespace: "default"},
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
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-team", Namespace: "default"},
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
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-team", Namespace: "default"},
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
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-team", Namespace: "default"},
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
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{URL: workerSrv.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-group-team", Namespace: "default"},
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
