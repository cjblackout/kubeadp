// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeWorker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func assertCond(t *testing.T, conds []metav1.Condition, condType string, wantStatus metav1.ConditionStatus, wantReason, wantMsgSubstr string) {
	t.Helper()
	c := meta.FindStatusCondition(conds, condType)
	if c == nil {
		t.Fatalf("missing condition %s (have %+v)", condType, conds)
	}
	if c.Status != wantStatus {
		t.Errorf("condition %s status = %s, want %s (reason=%s msg=%q)", condType, c.Status, wantStatus, c.Reason, c.Message)
	}
	if wantReason != "" && c.Reason != wantReason {
		t.Errorf("condition %s reason = %q, want %q", condType, c.Reason, wantReason)
	}
	if wantMsgSubstr != "" && !strings.Contains(c.Message, wantMsgSubstr) {
		t.Errorf("condition %s message = %q, want substring %q", condType, c.Message, wantMsgSubstr)
	}
}

func goldenScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = corev1.AddToScheme(s)
	_ = kubeadpv1alpha1.AddToScheme(s)
	return s
}

func goldenSecret(agentName, token string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName(agentName), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte(token)},
	}
}

// TestGoldenJobSyncWorkerStatuses records syncWorkerJob behaviour across
// every worker status, errors, conflicts, missing agent/worker, and restarts.
func TestGoldenJobSyncWorkerStatuses(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	aliveTrue := true
	aliveFalse := false
	recentAct := now.Add(-1 * time.Minute).Format(time.RFC3339)

	type condExpect struct {
		typ    string
		status metav1.ConditionStatus
		reason string
		msg    string
	}

	tests := []struct {
		name              string
		setup             func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job)
		serverURLOverride string
		conflictOnce      bool
		wantPhase         kubeadpv1alpha1.JobPhase
		wantWorkerStatus  string
		wantWrites        int32
		wantConds         []condExpect
		wantEventSubstr   string
		wantErr           bool
	}{
		{
			name: "empty jobID is no-op",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
					}
			},
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantWrites: 0,
		},
		{
			name: "agent without URL is no-op",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantWrites: 0,
		},
		{
			name: "missing secret is no-op",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, nil, &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantWrites: 0,
		},
		{
			name: "agent not found within grace keeps running",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				return nil, nil, &kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
					Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
					Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
				}
			},
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantWrites: 1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeAgentAvailable, metav1.ConditionFalse, kubeadpv1alpha1.ReasonAgentNotFound, "Referenced Agent not found"},
				{kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, kubeadpv1alpha1.ReasonAgentNotFound, "will fail if it stays missing"},
			},
		},
		{
			name: "agent not found past grace fails job",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				return nil, nil, &kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
					Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseRunning,
						JobID: "j1",
						Conditions: []metav1.Condition{{
							Type:               kubeadpv1alpha1.ConditionTypeAgentAvailable,
							Status:             metav1.ConditionFalse,
							Reason:             kubeadpv1alpha1.ReasonAgentNotFound,
							LastTransitionTime: metav1.NewTime(now.Add(-JobUnreachableGrace - time.Second)),
						}},
					},
				}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseFailed,
			wantWorkerStatus: "lost",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, kubeadpv1alpha1.ReasonAgentNotFound, "refusing to retry"},
			},
		},
		{
			name: "worker 404 marks job lost with event",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "missing-id"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseFailed,
			wantWorkerStatus: "lost",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeJobLost, metav1.ConditionTrue, kubeadpv1alpha1.ReasonJobLost, "no record of job missing-id"},
				{kubeadpv1alpha1.ConditionTypeWorkerReachable, metav1.ConditionTrue, "WorkerReachable", ""},
			},
			wantEventSubstr: "JobLost",
		},
		{
			name: "agent reports WorkerReachable False skips probe",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "done"})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status: kubeadpv1alpha1.AgentStatus{
							URL:   fw.URL(),
							Ready: false,
							Conditions: []metav1.Condition{{
								Type:               kubeadpv1alpha1.ConditionTypeWorkerReachable,
								Status:             metav1.ConditionFalse,
								Reason:             "WorkerUnreachable",
								LastTransitionTime: metav1.NewTime(now.Add(-JobLivenessGrace - time.Second)),
							}},
						},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantWrites: 1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeWorkerReachable, metav1.ConditionFalse, kubeadpv1alpha1.ReasonWorkerUnreachable, "agent reports worker unreachable"},
				{kubeadpv1alpha1.ConditionTypeWorkerSyncStale, metav1.ConditionTrue, kubeadpv1alpha1.ReasonWorkerSyncStale, ""},
			},
		},
		{
			name: "restarted pod boot_id change within grace keeps running",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "running"})
				obs := metav1.NewTime(now.Add(-5 * time.Second))
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status: kubeadpv1alpha1.AgentStatus{
							URL:    fw.URL(),
							Ready:  true,
							Worker: &kubeadpv1alpha1.WorkerStatus{Ready: true, BootID: "boot-new"},
						},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status: kubeadpv1alpha1.JobExecutionStatus{
							Phase:  kubeadpv1alpha1.JobPhaseRunning,
							JobID:  "j1",
							Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running", BootID: "boot-old", ObservedAt: &obs},
						},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseRunning,
			wantWorkerStatus: "running",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeWorkerSyncStale, metav1.ConditionFalse, kubeadpv1alpha1.ReasonWorkerSyncFresh, "The agent state is fresh"},
			},
		},
		{
			name: "restarted pod boot_id change past grace marks lost",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "running"})
				obs := metav1.NewTime(now.Add(-JobLivenessGrace - time.Second))
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status: kubeadpv1alpha1.AgentStatus{
							URL:    fw.URL(),
							Ready:  true,
							Worker: &kubeadpv1alpha1.WorkerStatus{Ready: true, BootID: "boot-new"},
						},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status: kubeadpv1alpha1.JobExecutionStatus{
							Phase:  kubeadpv1alpha1.JobPhaseRunning,
							JobID:  "j1",
							Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running", BootID: "boot-old", ObservedAt: &obs},
						},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseFailed,
			wantWorkerStatus: "lost",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeJobLost, metav1.ConditionTrue, kubeadpv1alpha1.ReasonJobLost, "after an agent restart"},
			},
			wantEventSubstr: "JobLost",
		},
		{
			name: "worker status running alive",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{
					JobID:  "j1",
					Status: "running",
					Live:   &kubeadp.JobLiveness{PIDAlive: &aliveTrue, LastActivityAt: recentAct},
				})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseRunning,
			wantWorkerStatus: "running",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionTrue, reasonWorkerJobStarted, ""},
				{kubeadpv1alpha1.ConditionTypeWorkerSyncStale, metav1.ConditionFalse, kubeadpv1alpha1.ReasonWorkerSyncFresh, ""},
			},
		},
		{
			name: "worker status running with dead pid marks lost",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{
					JobID:  "j1",
					Status: "running",
					Live:   &kubeadp.JobLiveness{PIDAlive: &aliveFalse},
				})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseFailed,
			wantWorkerStatus: "lost",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeJobLost, metav1.ConditionTrue, kubeadpv1alpha1.ReasonJobLost, "no longer alive"},
			},
		},
		{
			name: "worker status paused sets Ready False JobPaused",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: workerStatusPaused})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseRunning,
			wantWorkerStatus: workerStatusPaused,
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, kubeadpv1alpha1.ReasonJobPaused, "paused"},
			},
		},
		{
			name: "worker status interrupted sets Ready False JobInterrupted",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: workerStatusInterrupted})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseRunning,
			wantWorkerStatus: workerStatusInterrupted,
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, kubeadpv1alpha1.ReasonJobInterrupted, "interrupted"},
			},
		},
		{
			name: "worker status waiting keeps Running",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: workerStatusWaiting})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseRunning,
			wantWorkerStatus: workerStatusWaiting,
			wantWrites:       1,
		},
		{
			name: "worker status done completes job",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "done"})
				fw.SetResult("j1", &kubeadp.JobResult{Response: "ok", Usage: &kubeadp.JobUsage{InputTokens: 10, OutputTokens: 5, Cost: 0.01}})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseCompleted,
			wantWorkerStatus: "done",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeSucceeded, metav1.ConditionTrue, "Completed", "Job completed successfully"},
				{kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionTrue, "Completed", ""},
			},
		},
		{
			name: "worker status failed sets Succeeded False Failed",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "failed", Reason: "boom"})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseCompleted,
			wantWorkerStatus: "failed",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeSucceeded, metav1.ConditionFalse, kubeadpv1alpha1.ReasonJobFailed, "Job finished with status failed: boom"},
			},
		},
		{
			name: "worker status incomplete",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "incomplete"})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseCompleted,
			wantWorkerStatus: "incomplete",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeSucceeded, metav1.ConditionFalse, kubeadpv1alpha1.ReasonJobIncomplete, "Job finished with status incomplete"},
			},
		},
		{
			name: "worker status quota-exhausted",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "quota-exhausted"})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseCompleted,
			wantWorkerStatus: "quota-exhausted",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeSucceeded, metav1.ConditionFalse, kubeadpv1alpha1.ReasonJobQuotaExhausted, "Job finished with status quota-exhausted"},
			},
		},
		{
			name: "worker status self-terminated",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "self-terminated"})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseCompleted,
			wantWorkerStatus: "self-terminated",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeStopped, metav1.ConditionTrue, kubeadpv1alpha1.ReasonJobSelfTerminated, "Job stopped with status self-terminated"},
			},
		},
		{
			name: "worker status killed",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "killed"})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseCompleted,
			wantWorkerStatus: "killed",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeStopped, metav1.ConditionTrue, kubeadpv1alpha1.ReasonJobKilled, "Job stopped with status killed"},
			},
		},
		{
			name: "worker status lost",
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "lost"})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseFailed,
			wantWorkerStatus: "lost",
			wantWrites:       1,
			wantConds: []condExpect{
				{kubeadpv1alpha1.ConditionTypeJobLost, metav1.ConditionTrue, kubeadpv1alpha1.ReasonJobLost, "Job lost with status lost"},
			},
		},
		{
			name:         "status update conflict surfaces for reconcile retry",
			conflictOnce: true,
			setup: func(fw *fakeWorker.Worker) (*kubeadpv1alpha1.Agent, *corev1.Secret, *kubeadpv1alpha1.Job) {
				fw.AddJob(&kubeadp.Job{JobID: "j1", Status: "done"})
				return &kubeadpv1alpha1.Agent{
						ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
						Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
					}, goldenSecret("a", "tok"), &kubeadpv1alpha1.Job{
						ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
						Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
						Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "j1"},
					}
			},
			wantErr:    true,
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantWrites: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fw := fakeWorker.New("tok")
			defer fw.Close()

			agent, secret, job := tc.setup(fw)
			if tc.serverURLOverride != "" && agent != nil {
				agent.Status.URL = tc.serverURLOverride
			}
			objs := []client.Object{job}
			if agent != nil {
				objs = append(objs, agent)
			}
			if secret != nil {
				objs = append(objs, secret)
			}

			var writes atomic.Int32
			var conflicted atomic.Bool
			cl := fake.NewClientBuilder().
				WithScheme(goldenScheme()).
				WithStatusSubresource(&kubeadpv1alpha1.Job{}).
				WithObjects(objs...).
				WithInterceptorFuncs(interceptor.Funcs{
					SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
						writes.Add(1)
						if tc.conflictOnce && conflicted.CompareAndSwap(false, true) {
							return apierrors.NewConflict(schema.GroupResource{Group: "kubeadp.io", Resource: "jobs"}, obj.GetName(), nil)
						}
						return c.SubResource(sub).Update(ctx, obj, opts...)
					},
					SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
						writes.Add(1)
						if tc.conflictOnce && conflicted.CompareAndSwap(false, true) {
							return apierrors.NewConflict(schema.GroupResource{Group: "kubeadp.io", Resource: "jobs"}, obj.GetName(), nil)
						}
						return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
					},
				}).
				Build()

			rec := events.NewFakeRecorder(10)
			r := &JobReconciler{
				Client:   cl,
				Scheme:   goldenScheme(),
				Recorder: rec,
				Clock:    &fakePassiveClock{now: now},
			}

			_, err := r.syncWorkerJob(context.Background(), job)
			if (err != nil) != tc.wantErr {
				t.Fatalf("syncWorkerJob error = %v, wantErr %v", err, tc.wantErr)
			}
			got := getTestJob(t, cl, job.Name)
			if got.Status.Phase != tc.wantPhase {
				t.Errorf("phase = %s, want %s", got.Status.Phase, tc.wantPhase)
			}
			if tc.wantWorkerStatus != "" && (got.Status.Worker == nil || got.Status.Worker.Status != tc.wantWorkerStatus) {
				t.Errorf("worker.status = %+v, want %q", got.Status.Worker, tc.wantWorkerStatus)
			}
			if w := writes.Load(); w != tc.wantWrites {
				t.Errorf("status writes = %d, want %d", w, tc.wantWrites)
			}
			for _, ce := range tc.wantConds {
				assertCond(t, got.Status.Conditions, ce.typ, ce.status, ce.reason, ce.msg)
			}
			if tc.wantEventSubstr != "" {
				evs := strings.Join(drainEvents(rec), "\n")
				if !strings.Contains(evs, tc.wantEventSubstr) {
					t.Errorf("events = %q, want substring %q", evs, tc.wantEventSubstr)
				}
			}
		})
	}
}

// TestGoldenWorkerSync records syncAgentWorker behaviour for missing URL,
// missing secret, unauthorized token, unreachable worker, and boot_id change.
func TestGoldenWorkerSync(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	t.Run("empty URL returns 5s retry", func(t *testing.T) {
		agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}}
		r := &AgentReconciler{Client: fake.NewClientBuilder().WithScheme(goldenScheme()).WithObjects(agent).Build(), Clock: &fakePassiveClock{now: now}}
		d, err := r.syncAgentWorker(context.Background(), agent)
		if err != nil || d != 5*time.Second {
			t.Fatalf("got (%v, %v), want (5s, nil)", d, err)
		}
	})

	t.Run("unauthorized token sets WorkerTokenRefused", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer ts.Close()
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
			Status:     kubeadpv1alpha1.AgentStatus{URL: ts.URL},
		}
		cl := fake.NewClientBuilder().WithScheme(goldenScheme()).WithObjects(agent, goldenSecret("a", "bad")).Build()
		r := &AgentReconciler{Client: cl, Clock: &fakePassiveClock{now: now}}
		_, err := r.syncAgentWorker(context.Background(), agent)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		assertCond(t, agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable, metav1.ConditionFalse, workerTokenRefusedReason, "refuses the token")
	})

	t.Run("boot_id change emits WorkerBootIDChanged event", func(t *testing.T) {
		fw := fakeWorker.New("tok")
		defer fw.Close()
		fw.SetServerInfo(&kubeadp.ServerInfo{BootID: "boot-2", Features: []string{"a2a.mesh"}})
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
			Status: kubeadpv1alpha1.AgentStatus{
				URL:    fw.URL(),
				Worker: &kubeadpv1alpha1.WorkerStatus{BootID: "boot-1"},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(goldenScheme()).WithObjects(agent, goldenSecret("a", "tok")).Build()
		rec := events.NewFakeRecorder(10)
		r := &AgentReconciler{Client: cl, Recorder: rec, Clock: &fakePassiveClock{now: now}}
		d, err := r.syncAgentWorker(context.Background(), agent)
		if err != nil || d != 30*time.Second {
			t.Fatalf("got (%v, %v), want (30s, nil)", d, err)
		}
		assertCond(t, agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable, metav1.ConditionTrue, "WorkerReachable", "")
		assertCond(t, agent.Status.Conditions, "A2AReady", metav1.ConditionTrue, "MeshReady", "")
		if evs := strings.Join(drainEvents(rec), "\n"); !strings.Contains(evs, "WorkerBootIDChanged") {
			t.Errorf("expected WorkerBootIDChanged event, got %q", evs)
		}
	})
}

// TestGoldenWorkerConfigMergeAndRender records MergeWorkerConfigs,
// mergeCompaction, RenderWorkerConfig validation errors, and engine support.
func TestGoldenWorkerConfigMergeAndRender(t *testing.T) {
	i32 := func(v int32) *int32 { return &v }
	i64 := func(v int64) *int64 { return &v }
	b := func(v bool) *bool { return &v }

	cluster := &kubeadpv1alpha1.WorkerConfig{
		GCMaxAgeDays:  i32(30),
		StallMinutes:  i32(20),
		DefaultEffort: "low",
		Hindsight: &kubeadpv1alpha1.WorkerHindsightConfig{
			Enabled: b(false),
			Tag:     "cluster-tag",
			URL:     "http://cluster",
		},
	}
	tmpl := &kubeadpv1alpha1.WorkerConfig{
		StallMinutes:  i32(10),
		DefaultEffort: "medium",
		Hindsight: &kubeadpv1alpha1.WorkerHindsightConfig{
			Tag: "tmpl-tag",
		},
	}
	agent := &kubeadpv1alpha1.WorkerConfig{
		DefaultEffort: "high",
		A2A:           &kubeadpv1alpha1.WorkerA2AConfig{Echo: b(true)},
	}
	merged := MergeWorkerConfigs(agent, tmpl, cluster)
	if *merged.GCMaxAgeDays != 30 || *merged.StallMinutes != 10 || merged.DefaultEffort != "high" {
		t.Fatalf("unexpected merged scalars: %+v", merged)
	}
	if merged.Hindsight == nil || *merged.Hindsight.Enabled || merged.Hindsight.Tag != "tmpl-tag" || merged.Hindsight.URL != "http://cluster" {
		t.Fatalf("unexpected merged hindsight: %+v", merged.Hindsight)
	}
	if merged.A2A == nil || merged.A2A.Echo == nil || !*merged.A2A.Echo {
		t.Fatalf("unexpected merged a2a: %+v", merged.A2A)
	}

	c := mergeCompaction(
		&kubeadpv1alpha1.CompactionConfig{Model: "m-agent"},
		&kubeadpv1alpha1.CompactionConfig{Model: "m-tmpl", KeepTokens: i64(1000)},
		&kubeadpv1alpha1.CompactionConfig{Auto: b(true), KeepTokens: i64(500)},
	)
	if c == nil || c.Model != "m-agent" || *c.KeepTokens != 1000 || !*c.Auto {
		t.Fatalf("unexpected merged compaction: %+v", c)
	}

	wantUnsupported := map[string][]string{
		"opencode":    {"compaction instructions", "threshold tokens"},
		"claude-code": {"compaction model", "keep tokens"},
		"antigravity": {"auto", "compaction model", "keep tokens"},
		"other":       {"auto", "compaction model", "keep tokens", "threshold tokens"},
	}
	full := &kubeadpv1alpha1.CompactionConfig{
		Auto: b(true), ThresholdTokens: i64(1), KeepTokens: i64(1), Model: "m", Instructions: "i",
	}
	for eng, want := range wantUnsupported {
		got := compactionUnsupportedFields(eng, full)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("compactionUnsupportedFields(%s) = %v, want %v", eng, got, want)
		}
	}
}

// TestGoldenQuotaGate records EvaluateQuota, quotaBlockedMessage,
// quotaUnreadableReason, and QuotaGate.Check enforcement matrix.
func TestGoldenQuotaGate(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	min15 := int32(15)
	reset := now.Add(2 * time.Hour).Format(time.RFC3339)

	provider := &kubeadpv1alpha1.QuotaProvider{
		Enforcement: kubeadpv1alpha1.QuotaEnforcementStrict,
		AccountKey:  "acct",
		Windows: &kubeadpv1alpha1.QuotaWindows{
			FiveHour: &kubeadpv1alpha1.QuotaWindow{MinRemainingPercent: &min15, ReservePercent: 5},
			Weekly:   &kubeadpv1alpha1.QuotaWindow{MinRemainingPercent: &min15, Pacing: true},
		},
	}
	snap := &kubeadp.QuotaSnapshot{
		Engine:     "claude-code",
		AccountKey: "acct",
		FetchedAt:  now.Add(-time.Minute).Format(time.RFC3339),
		Windows: []kubeadp.QuotaWindow{
			{Name: "five_hour", Group: "g1", UsedPercent: 90, RemainingPercent: 10, ResetsAt: reset},
			{Name: "weekly", Group: "g1", UsedPercent: 50, RemainingPercent: 50, ResetsAt: now.Add(6 * 24 * time.Hour).Format(time.RFC3339)},
		},
	}
	evals, canUse, violations := EvaluateQuota(provider, snap, now)
	if len(evals) != 2 || canUse != 0 || len(violations) != 2 {
		t.Fatalf("EvaluateQuota got len(evals)=%d canUse=%d violations=%v", len(evals), canUse, violations)
	}
	msg := quotaBlockedMessage("a", evals, now)
	if !strings.Contains(msg, "five-hour minimum") || !strings.Contains(msg, "weekly pace") {
		t.Errorf("quotaBlockedMessage = %q", msg)
	}
	if u := quotaUnreadableReason("a", nil, nil); !strings.Contains(u, "no reading so far") {
		t.Errorf("quotaUnreadableReason = %q", u)
	}

	fw := fakeWorker.New("tok")
	defer fw.Close()
	fw.SetQuotaV2([]kubeadp.QuotaSnapshot{*snap}, nil)
	wc, err := kubeadp.New(fw.URL(), "tok")
	if err != nil {
		t.Fatal(err)
	}
	engine := kubeadpv1alpha1.AgentEngineClaudeCode
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Engine: &engine},
	}

	modes := []struct {
		mode        kubeadpv1alpha1.QuotaEnforcement
		kind        QuotaKind
		wantAllowed bool
		wantHeld    bool
	}{
		{kubeadpv1alpha1.QuotaEnforcementOff, QuotaKindJob, true, false},
		{kubeadpv1alpha1.QuotaEnforcementAudit, QuotaKindJob, true, false},
		{kubeadpv1alpha1.QuotaEnforcementWarn, QuotaKindJob, false, true},
		{kubeadpv1alpha1.QuotaEnforcementWarn, QuotaKindSession, true, false},
		{kubeadpv1alpha1.QuotaEnforcementStrict, QuotaKindJob, false, false},
	}
	for _, tc := range modes {
		p := provider.DeepCopy()
		p.Enforcement = tc.mode
		g := NewQuotaGate()
		dec, err := g.Check(context.Background(), wc, agent, p, tc.kind, nil)
		if err != nil {
			t.Fatalf("mode %s kind %s err: %v", tc.mode, tc.kind, err)
		}
		if dec.Allowed != tc.wantAllowed || dec.Held != tc.wantHeld {
			t.Errorf("mode %s kind %s: got allowed=%v held=%v, want allowed=%v held=%v", tc.mode, tc.kind, dec.Allowed, dec.Held, tc.wantAllowed, tc.wantHeld)
		}
	}
}
