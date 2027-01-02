// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// captureSink records emitted lines for the init-failure test.
type initFailureSink struct {
	lines int
}

func (s *initFailureSink) Init(logr.RuntimeInfo)          {}
func (s *initFailureSink) Enabled(int) bool               { return true }
func (s *initFailureSink) Info(int, string, ...any)       { s.lines++ }
func (s *initFailureSink) Error(error, string, ...any)    { s.lines++ }
func (s *initFailureSink) WithValues(...any) logr.LogSink { return s }
func (s *initFailureSink) WithName(string) logr.LogSink   { return s }

// TestObserveInitContainerFailure picks the newest failed init container and
// TestReportInitFailure shows the condition.
func TestObserveInitContainerFailure(t *testing.T) {
	old := time.Unix(1700000000, 0)
	newer := old.Add(time.Minute)
	pod := &corev1.Pod{Status: corev1.PodStatus{
		InitContainerStatuses: []corev1.ContainerStatus{
			{
				Name: "repo-sync",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 1, FinishedAt: metav1.Time{Time: old}, Message: "clone failed",
				}},
			},
			{
				Name: "url-fetch",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 2, FinishedAt: metav1.Time{Time: newer}, Message: "fetch refused",
				}},
			},
			{
				Name: "context-init",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					ExitCode: 0, FinishedAt: metav1.Time{Time: newer.Add(time.Minute)},
				}},
			},
		},
	}}
	obs := observeInitContainerFailure(pod)
	if obs.ContainerName != "url-fetch" {
		t.Errorf("container = %q, want the newest failed one", obs.ContainerName)
	}
	if obs.ExitCode != 2 || obs.Message != "fetch refused" {
		t.Errorf("observation = %+v, want exit 2 and the termination message", obs)
	}
	if o := observeInitContainerFailure(&corev1.Pod{}); o.ContainerName != "" {
		t.Errorf("a healthy pod must report no failure, got %q", o.ContainerName)
	}
}

func TestReportInitFailureSetsConditionAndWarns(t *testing.T) {
	sink := &initFailureSink{}
	logger := logr.New(sink)
	oldBase := logging.Base()
	logging.SetBase(logger)
	defer func() { logging.SetBase(oldBase) }()

	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns1"}}
	obs := initFailureObservation{
		ContainerName: "url-fetch",
		Message:       "Get \"https://example.com/a.txt\": dial refused\nsecond line",
		ExitCode:      2,
	}
	reportInitFailure(logf.IntoContext(context.Background(), logger), agent, obs)

	cond := findAgentCondition(agent, "Ready")
	if cond == nil {
		t.Fatal("the Ready condition must report the init failure")
	}
	if cond.Reason != "InitFailed" {
		t.Errorf("reason = %q, want InitFailed", cond.Reason)
	}
	if !strings.Contains(cond.Message, "url-fetch") || !strings.Contains(cond.Message, "dial refused") {
		t.Errorf("message = %q, want the container name and the termination text", cond.Message)
	}
	if strings.Contains(cond.Message, "\n") {
		t.Error("the condition message must be a single line")
	}
	if agent.Status.Ready {
		t.Error("an agent with a failed init container must not be ready")
	}
	if sink.lines != 1 {
		t.Errorf("warn lines = %d, want 1", sink.lines)
	}

	// A healthy observation clears nothing and logs nothing.
	before := sink.lines
	reportInitFailure(context.Background(), agent, initFailureObservation{})
	if sink.lines != before {
		t.Error("a healthy pod must not log")
	}
}

func TestObserveInitContainerFailureStaleRecovery(t *testing.T) {
	failedAt := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	// status builds a container that failed at failedAt (its last termination)
	// and is now in the given state.
	status := func(name string, state corev1.ContainerState) corev1.ContainerStatus {
		return corev1.ContainerStatus{
			Name:  name,
			State: state,
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: 1, FinishedAt: metav1.Time{Time: failedAt}, Message: "clone failed",
			}},
		}
	}

	t.Run("init container running again after the failure is not counted", func(t *testing.T) {
		cs := status("repo-sync", corev1.ContainerState{Running: &corev1.ContainerStateRunning{
			StartedAt: metav1.Time{Time: failedAt.Add(30 * time.Second)},
		}})
		obs := observeInitContainerFailure(&corev1.Pod{Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{cs},
		}})
		if obs.ContainerName != "" {
			t.Errorf("observation = %+v, want none: the failure is stale", obs)
		}
	})

	t.Run("init container running since before the failure is still counted", func(t *testing.T) {
		cs := status("repo-sync", corev1.ContainerState{Running: &corev1.ContainerStateRunning{
			StartedAt: metav1.Time{Time: failedAt.Add(-time.Minute)},
		}})
		obs := observeInitContainerFailure(&corev1.Pod{Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{cs},
		}})
		if obs.ContainerName != "repo-sync" || obs.ExitCode != 1 {
			t.Errorf("observation = %+v, want the failure of %q", obs, "repo-sync")
		}
	})
}

func serverPodWithInitStatus(name string, createdAt time.Time, terminating bool, statuses ...corev1.ContainerStatus) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         "default",
			Labels:            getServerLabels("agent"),
			CreationTimestamp: metav1.Time{Time: createdAt},
		},
		Status: corev1.PodStatus{InitContainerStatuses: statuses},
	}
	if terminating {
		now := metav1.Now()
		pod.DeletionTimestamp = &now
		pod.Finalizers = []string{"test/finalizer"}
	}
	return pod
}

func initFailureStatus() corev1.ContainerStatus {
	return corev1.ContainerStatus{
		Name: "repo-sync",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 1, FinishedAt: metav1.Now(), Message: "clone failed",
		}},
	}
}

func TestObserveServerInitFailureIgnoresStalePods(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default"}}
	older := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	newer := older.Add(time.Hour)

	observe := func(t *testing.T, objs ...client.Object) initFailureObservation {
		t.Helper()
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
		r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
		pod := r.currentServerPod(context.Background(), agent)
		if pod == nil {
			return initFailureObservation{}
		}
		return observeInitContainerFailure(pod)
	}

	t.Run("failure of a replaced pod does not count", func(t *testing.T) {
		obs := observe(t, agent,
			serverPodWithInitStatus("agent-server-old", older, false, initFailureStatus()),
			serverPodWithInitStatus("agent-server-new", newer, false))
		if obs.ContainerName != "" {
			t.Errorf("observation = %+v, want none: the pod with the failure is replaced", obs)
		}
	})

	t.Run("failure of a terminating pod does not count", func(t *testing.T) {
		obs := observe(t, agent,
			serverPodWithInitStatus("agent-server-old", older, true, initFailureStatus()),
			serverPodWithInitStatus("agent-server-new", newer, false))
		if obs.ContainerName != "" {
			t.Errorf("observation = %+v, want none: the pod with the failure is terminating", obs)
		}
	})

	t.Run("failure of the current pod counts", func(t *testing.T) {
		obs := observe(t, agent,
			serverPodWithInitStatus("agent-server-0", older, false, initFailureStatus()))
		if obs.ContainerName != "repo-sync" || obs.ExitCode != 1 {
			t.Errorf("observation = %+v, want the failure of the current pod", obs)
		}
	})

	t.Run("only terminating pods report nothing", func(t *testing.T) {
		obs := observe(t, agent,
			serverPodWithInitStatus("agent-server-0", older, true, initFailureStatus()))
		if obs.ContainerName != "" {
			t.Errorf("observation = %+v, want none: no current pod", obs)
		}
	})

	t.Run("tied creation time falls back to the UID", func(t *testing.T) {
		obs := observe(t, agent,
			serverPodWithInitStatus("agent-server-a", older, false, initFailureStatus()),
			func() *corev1.Pod {
				pod := serverPodWithInitStatus("agent-server-b", older, false)
				pod.UID = types.UID("zzz")
				return pod
			}())
		if obs.ContainerName != "" {
			t.Errorf("observation = %+v, want none: the newer UID pod is current", obs)
		}
	})
}

func TestPodStartProblem(t *testing.T) {
	waiting := func(reason, message string) []corev1.ContainerStatus {
		return []corev1.ContainerStatus{{Name: "kubeadp-agent", Image: "registry.example/agent:wrong",
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: message}}}}
	}
	cases := []struct {
		name string
		pod  *corev1.Pod
		want []string
	}{
		{"no pod", nil, nil},
		{"starting", &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: waiting("ContainerCreating", "")}}, nil},
		{"waits for its init containers", &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: waiting("PodInitializing", "")}}, nil},
		{"running", &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "kubeadp-agent", Ready: true}}}}, nil},
		{"wrong image", &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: waiting("ImagePullBackOff", "Back-off pulling image")}},
			[]string{"kubeadp-agent", "registry.example/agent:wrong", "ImagePullBackOff", "Back-off pulling image"}},
		{"wrong image of an init container", &corev1.Pod{Status: corev1.PodStatus{
			InitContainerStatuses: waiting("ErrImagePull", "not found"), ContainerStatuses: waiting("PodInitializing", "")}},
			[]string{"ErrImagePull", "not found"}},
		{"missing Secret", &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: waiting("CreateContainerConfigError", `secret "login" not found`)}},
			[]string{`secret "login" not found`}},
		{"no node", &corev1.Pod{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled,
			Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/3 nodes are available: 3 Insufficient memory."}}}},
			[]string{"not scheduled", "Insufficient memory"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := podStartProblem(tc.pod)
			if len(tc.want) == 0 && got != "" {
				t.Errorf("problem = %q, want none", got)
			}
			for _, part := range tc.want {
				if !strings.Contains(got, part) {
					t.Errorf("problem = %q, want it to contain %q", got, part)
				}
			}
		})
	}
}

func TestReadyConditionFor(t *testing.T) {
	cases := []struct {
		name          string
		ready, deploy bool
		worker        bool
		problem       string
		wantStatus    metav1.ConditionStatus
		wantReason    string
		wantInMessage string
	}{
		{"ready", true, true, true, "", metav1.ConditionTrue, "Ready", "ready"},
		{"deployment rolling out", false, false, true, "", metav1.ConditionFalse, "DeploymentNotReady", "deployment"},
		{"worker not ready", false, true, false, "", metav1.ConditionFalse, "WorkerNotReady", "worker"},
		{"neither ready", false, false, false, "", metav1.ConditionFalse, "DeploymentNotReady", "deployment"},
		{"pod cannot start", false, false, false, "container x: ImagePullBackOff", metav1.ConditionFalse, "DeploymentNotReady", "imagepullbackoff"},
		{"old pod serves while the new one cannot start", true, true, true, "container x: ImagePullBackOff", metav1.ConditionTrue, "Ready", "ready"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, reason, message := readyConditionFor(tc.ready, tc.deploy, tc.worker, tc.problem)
			if status != tc.wantStatus || reason != tc.wantReason {
				t.Errorf("got (%v, %q), want (%v, %q)", status, reason, tc.wantStatus, tc.wantReason)
			}
			if !strings.Contains(strings.ToLower(message), tc.wantInMessage) {
				t.Errorf("message = %q, want it to mention %q", message, tc.wantInMessage)
			}
		})
	}
}

func findAgentCondition(agent *kubeadpv1alpha1.Agent, condType string) *metav1.Condition {
	for i := range agent.Status.Conditions {
		if agent.Status.Conditions[i].Type == condType {
			return &agent.Status.Conditions[i]
		}
	}
	return nil
}

func TestInitContainerTerminationPolicyAndMissingSecretMessage(t *testing.T) {
	c := buildRepoSyncContainer("--once", "/usr/local/bin/kubeadp-agent", "img:1", &repoSyncPlan{}, "/workspace", nil, agentConfig{})
	if c.TerminationMessagePolicy != corev1.TerminationMessageFallbackToLogsOnError {
		t.Fatalf("repo-sync-init TerminationMessagePolicy = %q, want %q", c.TerminationMessagePolicy, corev1.TerminationMessageFallbackToLogsOnError)
	}

	opt := true
	pod := &corev1.Pod{
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{
				{
					Name: "repo-sync-init",
					Env: []corev1.EnvVar{
						{
							Name: "GIT_TOKEN_GITHUB_COM",
							ValueFrom: &corev1.EnvVarSource{
								SecretKeyRef: &corev1.SecretKeySelector{
									LocalObjectReference: corev1.LocalObjectReference{Name: "missing-git-secret"},
									Key:                  "password",
									Optional:             &opt,
								},
							},
						},
					},
				},
			},
		},
		Status: corev1.PodStatus{
			InitContainerStatuses: []corev1.ContainerStatus{
				{
					Name: "repo-sync-init",
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							ExitCode:   1,
							FinishedAt: metav1.Now(),
							Message:    "repo-sync: repo 'app' token_env names environment variable 'GIT_TOKEN_GITHUB_COM' which is not set",
						},
					},
				},
			},
		},
	}

	obs := observeInitContainerFailure(pod)
	for _, want := range []string{"missing-git-secret", "password"} {
		if !strings.Contains(obs.Message, want) {
			t.Fatalf("expected %q in init failure message %q", want, obs.Message)
		}
	}

	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "ns"}}
	reportInitFailure(context.Background(), agent, initFailureObservation{
		ContainerName: "repo-sync-init",
		ExitCode:      1,
		Message:       "",
	})
	cond := findAgentCondition(agent, AgentConditionReady)
	if cond == nil || strings.HasSuffix(cond.Message, ": ") {
		t.Fatalf("empty termination message must not leave a trailing colon: %+v", cond)
	}
}
