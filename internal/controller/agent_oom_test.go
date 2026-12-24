// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func oomTermination(finishedAt time.Time) corev1.ContainerStateTerminated {
	return corev1.ContainerStateTerminated{
		Reason:     "OOMKilled",
		ExitCode:   137,
		FinishedAt: metav1.Time{Time: finishedAt},
	}
}

func oomTerminationPtr(finishedAt time.Time) *corev1.ContainerStateTerminated {
	t := oomTermination(finishedAt)
	return &t
}

func serverPodWithContainer(status corev1.ContainerStatus) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "agent-server-0",
			Namespace: "default",
			Labels:    getServerLabels("agent"),
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{status},
		},
	}
}

func TestObserveServerContainerOOM(t *testing.T) {
	killAt := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	restartAt := killAt.Add(30 * time.Second)

	t.Run("running container restarted past the kill is not active", func(t *testing.T) {
		pod := serverPodWithContainer(corev1.ContainerStatus{
			Name:                 ServerContainerName,
			State:                corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Time{Time: restartAt}}},
			LastTerminationState: corev1.ContainerState{Terminated: oomTerminationPtr(killAt)},
			RestartCount:         1,
		})
		obs := observeServerContainerOOM(pod)
		if obs.Active {
			t.Error("a healthy restart must not report an active OOM kill")
		}
		if obs.FinishedAt.Time != killAt || obs.ExitCode != 137 {
			t.Errorf("observation = %+v, want the kill's time and exit code", obs)
		}
	})

	t.Run("terminated container is active", func(t *testing.T) {
		pod := serverPodWithContainer(corev1.ContainerStatus{
			Name:  ServerContainerName,
			State: corev1.ContainerState{Terminated: oomTerminationPtr(killAt)},
		})
		if !observeServerContainerOOM(pod).Active {
			t.Error("a container dead from an OOM kill must report active")
		}
	})

	t.Run("crash-looping container is active", func(t *testing.T) {
		pod := serverPodWithContainer(corev1.ContainerStatus{
			Name: ServerContainerName,
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
				Reason: "CrashLoopBackOff",
			}},
			LastTerminationState: corev1.ContainerState{Terminated: oomTerminationPtr(killAt)},
		})
		if !observeServerContainerOOM(pod).Active {
			t.Error("a crash-looping container must report an active OOM kill")
		}
	})

	t.Run("no OOM kill is reported", func(t *testing.T) {
		pod := serverPodWithContainer(corev1.ContainerStatus{
			Name:  ServerContainerName,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Time{Time: killAt}}},
		})
		obs := observeServerContainerOOM(pod)
		if obs.Active || !obs.FinishedAt.IsZero() {
			t.Errorf("observation = %+v, want an empty report", obs)
		}
	})

	t.Run("other containers are ignored", func(t *testing.T) {
		pod := serverPodWithContainer(corev1.ContainerStatus{
			Name:  "sidecar",
			State: corev1.ContainerState{Terminated: oomTerminationPtr(killAt)},
		})
		if obs := observeServerContainerOOM(pod); obs.Active || !obs.FinishedAt.IsZero() {
			t.Errorf("observation = %+v, want an empty report", obs)
		}
	})
}

func TestObserveServerOOMRecordsDistinctKills(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	killAt := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	laterKill := killAt.Add(5 * time.Minute)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "default"},
	}
	pod := serverPodWithContainer(corev1.ContainerStatus{
		Name: ServerContainerName,
		// Crash-looping after the kill: the observation is active.
		State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: oomTerminationPtr(killAt)},
		RestartCount:         1,
	})
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, pod).Build()
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}

	// First observation records the kill.
	obs := r.observeServerOOM(context.Background(), agent)
	if !obs.Active || agent.Status.Worker == nil || agent.Status.Worker.OOMKillCount != 1 {
		t.Fatalf("first observation = %+v, worker = %+v, want one recorded kill", obs, agent.Status.Worker)
	}
	if !agent.Status.Worker.LastOOMKillAt.Time.Equal(killAt) {
		t.Errorf("LastOOMKillAt = %v, want %v", agent.Status.Worker.LastOOMKillAt, killAt)
	}

	// The same kill is not recorded twice.
	agent.Status.Worker.LastOOMKillAt = &metav1.Time{Time: killAt}
	r.observeServerOOM(context.Background(), agent)
	if agent.Status.Worker.OOMKillCount != 1 {
		t.Errorf("OOMKillCount = %d after a repeated observation, want 1", agent.Status.Worker.OOMKillCount)
	}

	// A newer kill is recorded again (a fresh client carries the pod with the
	// newer termination; the agent keeps the previously recorded kill).
	pod2 := serverPodWithContainer(corev1.ContainerStatus{
		Name: ServerContainerName,
		// Crash-looping after the kill: the observation is active.
		State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: oomTerminationPtr(laterKill)},
		RestartCount:         2,
	})
	c2 := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, pod2).Build()
	r2 := &AgentReconciler{Client: c2, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	r2.observeServerOOM(context.Background(), agent)
	if agent.Status.Worker.OOMKillCount != 2 || !agent.Status.Worker.LastOOMKillAt.Time.Equal(laterKill) {
		t.Fatalf("worker = %+v, want two kills with the newer time", agent.Status.Worker)
	}
}
