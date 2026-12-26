// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// holdTestEnv wires a worker Agent through one full reconcile (Deployment
// created), marks the Deployment ready, and adds a running Job. The caller
// then changes the Agent image and reconciles again to exercise the hold.
type holdTestEnv struct {
	client     client.Client
	reconciler *AgentReconciler
	request    ctrl.Request
	depKey     types.NamespacedName
	agentName  string
}

func newHoldTestEnv(t *testing.T, agent *kubeadpv1alpha1.Agent) *holdTestEnv {
	t.Helper()
	scheme := newTestAgentReconcilerScheme(t)

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(
			agent,
			&kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: agent.Namespace}},
		).
		WithStatusSubresource(agent, &appsv1.Deployment{}, &kubeadpv1alpha1.Job{}).
		Build()

	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(20),
	}
	env := &holdTestEnv{
		client:     c,
		reconciler: r,
		request:    ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}},
		depKey:     types.NamespacedName{Name: ServerDeploymentName(agent.Name), Namespace: agent.Namespace},
		agentName:  agent.Name,
	}
	if _, err := r.Reconcile(context.Background(), env.request); err != nil {
		t.Fatalf("initial reconcile: %v", err)
	}
	if err := env.setReadyReplicas(1); err != nil {
		t.Fatalf("mark deployment ready: %v", err)
	}
	return env
}

func (e *holdTestEnv) setReadyReplicas(n int32) error {
	var dep appsv1.Deployment
	if err := e.client.Get(context.Background(), e.depKey, &dep); err != nil {
		return err
	}
	dep.Status.ReadyReplicas = n
	return e.client.Status().Update(context.Background(), &dep)
}

func (e *holdTestEnv) createRunningJob(t *testing.T, name string) *kubeadpv1alpha1.Job {
	t.Helper()
	ctx := context.Background()
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "default",
			Labels:    map[string]string{AgentLabelKey: e.agentName},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: e.agentName},
		},
	}
	if err := e.client.Create(ctx, job); err != nil {
		t.Fatalf("create job %s: %v", name, err)
	}
	job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning
	if err := e.client.Status().Update(ctx, job); err != nil {
		t.Fatalf("persist running phase for %s: %v", name, err)
	}
	return job
}

func (e *holdTestEnv) changeImage(t *testing.T, image string) {
	t.Helper()
	ctx := context.Background()
	var agent kubeadpv1alpha1.Agent
	if err := e.client.Get(ctx, e.request.NamespacedName, &agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.KubeadpImage = image
	if err := e.client.Update(ctx, &agent); err != nil {
		t.Fatalf("update agent image: %v", err)
	}
}

func (e *holdTestEnv) deploymentImage(t *testing.T) string {
	t.Helper()
	var dep appsv1.Deployment
	if err := e.client.Get(context.Background(), e.depKey, &dep); err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Image == "example.test/agent:v2" {
			return c.Image
		}
	}
	return ""
}

func (e *holdTestEnv) updatePendingCondition(t *testing.T) *metav1.Condition {
	t.Helper()
	var agent kubeadpv1alpha1.Agent
	if err := e.client.Get(context.Background(), e.request.NamespacedName, &agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	return apimeta.FindStatusCondition(agent.Status.Conditions, AgentConditionUpdatePending)
}

// TestUpdateHoldWaitsForRunningJobs covers the core hold: a pod-template change
// while a job runs is not applied; the Agent reports UpdatePending instead.
func TestUpdateHoldWaitsForRunningJobs(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-worker", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	env.createRunningJob(t, "hold-job-1")
	env.changeImage(t, "example.test/agent:v2")

	if _, err := env.reconciler.Reconcile(context.Background(), env.request); err != nil {
		t.Fatalf("reconcile with running job: %v", err)
	}

	if got := env.deploymentImage(t); got != "" {
		t.Fatalf("pod-template update was applied while a job ran: image=%q", got)
	}
	cond := env.updatePendingCondition(t)
	if cond == nil || cond.Status != metav1.ConditionTrue {
		t.Fatalf("expected UpdatePending True, got %+v", cond)
	}
	if cond.Reason != "JobsRunning" {
		t.Fatalf("expected reason JobsRunning, got %q", cond.Reason)
	}
	want := "An update waits for running jobs (1) to finish, at most 1h0m0s"
	if cond.Message != want {
		t.Fatalf("unexpected condition message: %q", cond.Message)
	}
}

// TestUpdateHoldAppliesAfterLastJobFinishes covers the release: once no job
// runs any more the held update is applied and the condition clears.
func TestUpdateHoldAppliesAfterLastJobFinishes(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-release", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	job := env.createRunningJob(t, "hold-job-2")
	env.changeImage(t, "example.test/agent:v2")

	if _, err := env.reconciler.Reconcile(context.Background(), env.request); err != nil {
		t.Fatalf("reconcile with running job: %v", err)
	}
	if got := env.deploymentImage(t); got != "" {
		t.Fatalf("update applied too early: image=%q", got)
	}

	ctx := context.Background()
	if err := env.client.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	if err := env.client.Status().Update(ctx, job); err != nil {
		t.Fatalf("complete job: %v", err)
	}

	if _, err := env.reconciler.Reconcile(ctx, env.request); err != nil {
		t.Fatalf("reconcile after job finished: %v", err)
	}

	if got := env.deploymentImage(t); got != "example.test/agent:v2" {
		t.Fatalf("held update not applied after the job finished: image=%q", got)
	}
	cond := env.updatePendingCondition(t)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "UpdateApplied" {
		t.Fatalf("expected UpdatePending False/UpdateApplied, got %+v", cond)
	}
}

// TestUpdateHoldAppliesAfterMaxWaitElapsed covers the limit: a hold older than
// maxWait ends even while jobs keep running.
func TestUpdateHoldAppliesAfterMaxWaitElapsed(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-limit", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	env.createRunningJob(t, "hold-job-3")
	env.changeImage(t, "example.test/agent:v2")

	if _, err := env.reconciler.Reconcile(context.Background(), env.request); err != nil {
		t.Fatalf("reconcile with running job: %v", err)
	}
	if got := env.deploymentImage(t); got != "" {
		t.Fatalf("update applied too early: image=%q", got)
	}

	// Age the UpdatePending condition past the default max wait.
	ctx := context.Background()
	var agentAfter kubeadpv1alpha1.Agent
	if err := env.client.Get(ctx, env.request.NamespacedName, &agentAfter); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	cond := apimeta.FindStatusCondition(agentAfter.Status.Conditions, AgentConditionUpdatePending)
	if cond == nil {
		t.Fatalf("expected UpdatePending condition after held reconcile")
	}
	cond.LastTransitionTime = metav1.NewTime(time.Now().Add(-2 * time.Hour))
	if err := env.client.Status().Update(ctx, &agentAfter); err != nil {
		t.Fatalf("backdate condition: %v", err)
	}

	if _, err := env.reconciler.Reconcile(ctx, env.request); err != nil {
		t.Fatalf("reconcile after max wait: %v", err)
	}

	if got := env.deploymentImage(t); got != "example.test/agent:v2" {
		t.Fatalf("held update not applied after max wait: image=%q", got)
	}
}

// TestUpdateHoldForcedByAnnotation covers the force path: the
// kubeadp.io/update-now annotation applies the update immediately and is
// removed once it took effect.
func TestUpdateHoldForcedByAnnotation(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-forced", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	env.createRunningJob(t, "hold-job-4")
	env.changeImage(t, "example.test/agent:v2")

	ctx := context.Background()
	if _, err := env.reconciler.Reconcile(ctx, env.request); err != nil {
		t.Fatalf("reconcile with running job: %v", err)
	}
	if got := env.deploymentImage(t); got != "" {
		t.Fatalf("update applied too early: image=%q", got)
	}

	var agentAfter kubeadpv1alpha1.Agent
	if err := env.client.Get(ctx, env.request.NamespacedName, &agentAfter); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if agentAfter.Annotations == nil {
		agentAfter.Annotations = map[string]string{}
	}
	agentAfter.Annotations[UpdateNowAnnotationKey] = "force"
	if err := env.client.Update(ctx, &agentAfter); err != nil {
		t.Fatalf("annotate agent: %v", err)
	}

	if _, err := env.reconciler.Reconcile(ctx, env.request); err != nil {
		t.Fatalf("reconcile with force annotation: %v", err)
	}

	if got := env.deploymentImage(t); got != "example.test/agent:v2" {
		t.Fatalf("forced update not applied: image=%q", got)
	}
	var agentFinal kubeadpv1alpha1.Agent
	if err := env.client.Get(ctx, env.request.NamespacedName, &agentFinal); err != nil {
		t.Fatalf("get agent after force: %v", err)
	}
	if _, still := agentFinal.Annotations[UpdateNowAnnotationKey]; still {
		t.Fatalf("force annotation was not removed after the update")
	}
}

// TestUpdateHoldAppliesWhenSuspendedDespiteRunningJobs covers the escape
// hatches that protect suspend/resume: a suspended Agent applies the update
// even though a job is (still) marked running.
func TestUpdateHoldAppliesWhenSuspendedDespiteRunningJobs(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-suspend", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	env.createRunningJob(t, "hold-job-5")
	env.changeImage(t, "example.test/agent:v2")

	ctx := context.Background()
	var agentAfter kubeadpv1alpha1.Agent
	if err := env.client.Get(ctx, env.request.NamespacedName, &agentAfter); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agentAfter.Spec.Suspend = true
	if err := env.client.Update(ctx, &agentAfter); err != nil {
		t.Fatalf("suspend agent: %v", err)
	}

	if _, err := env.reconciler.Reconcile(ctx, env.request); err != nil {
		t.Fatalf("reconcile suspended agent: %v", err)
	}

	if got := env.deploymentImage(t); got != "example.test/agent:v2" {
		t.Fatalf("update not applied for suspended agent: image=%q", got)
	}
}

// TestUpdateHoldZeroMaxWaitAppliesImmediately covers spec.updatePolicy.maxWait
// set to 0: updates are never held, even with jobs running.
func TestUpdateHoldZeroMaxWaitAppliesImmediately(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-zero", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
			UpdatePolicy: &kubeadpv1alpha1.UpdatePolicy{
				MaxWait: &metav1.Duration{},
			},
		},
	}
	env := newHoldTestEnv(t, agent)
	env.createRunningJob(t, "hold-job-6")
	env.changeImage(t, "example.test/agent:v2")

	if _, err := env.reconciler.Reconcile(context.Background(), env.request); err != nil {
		t.Fatalf("reconcile with maxWait=0: %v", err)
	}

	if got := env.deploymentImage(t); got != "example.test/agent:v2" {
		t.Fatalf("update not applied with maxWait=0: image=%q", got)
	}
	if cond := env.updatePendingCondition(t); cond != nil && cond.Status == metav1.ConditionTrue {
		t.Fatalf("UpdatePending must not be True with maxWait=0: %+v", cond)
	}
}

// TestUpdateHoldAppliesWhenSessionsHosted verifies that the update hold applies
// while jobs run even when the Agent also hosts sessions.
func TestUpdateHoldAppliesWhenSessionsHosted(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs, kubeadpv1alpha1.AgentHostSessions},
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	env.createRunningJob(t, "hold-job-7")
	env.changeImage(t, "example.test/agent:v2")

	if _, err := env.reconciler.Reconcile(context.Background(), env.request); err != nil {
		t.Fatalf("reconcile agent: %v", err)
	}

	if got := env.deploymentImage(t); got == "example.test/agent:v2" {
		t.Fatalf("expected update to be held while jobs run, got image=%q", got)
	}
}

// TestUpdateHoldCountsWorkerCapacity covers the running-count source: the
// worker's reported capacity is one source of the running count.
func TestUpdateHoldCountsWorkerCapacity(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-capacity", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	env.changeImage(t, "example.test/agent:v2")

	ctx := context.Background()
	var agentAfter kubeadpv1alpha1.Agent
	if err := env.client.Get(ctx, env.request.NamespacedName, &agentAfter); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agentAfter.Status.Worker = &kubeadpv1alpha1.WorkerStatus{
		Capacity: &kubeadpv1alpha1.WorkerCapacityStatus{Running: 2},
	}
	if err := env.client.Status().Update(ctx, &agentAfter); err != nil {
		t.Fatalf("set worker capacity: %v", err)
	}

	if _, err := env.reconciler.Reconcile(ctx, env.request); err != nil {
		t.Fatalf("reconcile with worker capacity: %v", err)
	}

	if got := env.deploymentImage(t); got != "" {
		t.Fatalf("update applied despite worker-reported running jobs: image=%q", got)
	}
	cond := env.updatePendingCondition(t)
	if cond == nil || cond.Status != metav1.ConditionTrue {
		t.Fatalf("expected UpdatePending True, got %+v", cond)
	}
	want := "An update waits for running jobs (2) to finish, at most 1h0m0s"
	if cond.Message != want {
		t.Fatalf("unexpected condition message: %q (want %q)", cond.Message, want)
	}
}

// TestUpdateHoldIdlePodAppliesImmediately covers the not-running shortcut: with
// no ready pods there is nothing to interrupt, so the update applies at once.
func TestUpdateHoldIdlePodAppliesImmediately(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-idle", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	env.createRunningJob(t, "hold-job-8")
	env.changeImage(t, "example.test/agent:v2")

	if err := env.setReadyReplicas(0); err != nil {
		t.Fatalf("mark deployment not ready: %v", err)
	}
	if _, err := env.reconciler.Reconcile(context.Background(), env.request); err != nil {
		t.Fatalf("reconcile idle agent: %v", err)
	}

	if got := env.deploymentImage(t); got != "example.test/agent:v2" {
		t.Fatalf("update not applied while pods are not running: image=%q", got)
	}
	if cond := env.updatePendingCondition(t); cond != nil && cond.Status == metav1.ConditionTrue {
		t.Fatalf("UpdatePending must not be True while pods are not running: %+v", cond)
	}
}

// Only a changed pod template waits: other Deployment changes, such as labels,
// do not restart anything. The stored template carries API-server defaults, so
// this must not depend on comparing it.
func TestUpdateHoldIgnoresChangesOutsideThePodTemplate(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-labels", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	env.createRunningJob(t, "hold-job-9")
	ctx := context.Background()
	var dep appsv1.Deployment
	if err := env.client.Get(ctx, env.depKey, &dep); err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	dep.Spec.Template.Spec.SchedulerName = "default-scheduler"
	dep.Annotations[DeploymentSpecHashAnnotationKey] = "older"
	if err := env.client.Update(ctx, &dep); err != nil {
		t.Fatalf("update deployment: %v", err)
	}

	if _, err := env.reconciler.Reconcile(ctx, env.request); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if cond := env.updatePendingCondition(t); cond != nil && cond.Status == metav1.ConditionTrue {
		t.Fatalf("a change outside the pod template must not wait: %+v", cond)
	}
}

// TestUpdateHoldAppliesWhenTokenRefused: an agent that refuses the token of its
// Secret restarts at once, or it would stay out of reach until maxWait.
func TestUpdateHoldAppliesWhenTokenRefused(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "hold-token", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	env := newHoldTestEnv(t, agent)
	env.createRunningJob(t, "hold-job-token")
	env.changeImage(t, "example.test/agent:v2")

	ctx := context.Background()
	var stored kubeadpv1alpha1.Agent
	if err := env.client.Get(ctx, env.request.NamespacedName, &stored); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	apimeta.SetStatusCondition(&stored.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeWorkerReachable,
		Status:  metav1.ConditionFalse,
		Reason:  workerTokenRefusedReason,
		Message: "refused",
	})
	if err := env.client.Status().Update(ctx, &stored); err != nil {
		t.Fatalf("store the condition: %v", err)
	}
	if _, err := env.reconciler.Reconcile(ctx, env.request); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if got := env.deploymentImage(t); got != "example.test/agent:v2" {
		t.Fatalf("the update still waits for the job: image=%q", got)
	}
}
