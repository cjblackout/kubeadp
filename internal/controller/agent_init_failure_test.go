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

func findAgentCondition(agent *kubeadpv1alpha1.Agent, condType string) *metav1.Condition {
	for i := range agent.Status.Conditions {
		if agent.Status.Conditions[i].Type == condType {
			return &agent.Status.Conditions[i]
		}
	}
	return nil
}
