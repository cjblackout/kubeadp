// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

func TestMirrorSessionStatus(t *testing.T) {
	r := &AgentSessionReconciler{}
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "test-session",
			Namespace:  "default",
			Generation: 1,
		},
	}

	pid := 1234
	engine := "claude-code"
	engineReady := true
	wSession := &kubeadp.Session{
		Name:             "test-session",
		Status:           "running",
		PID:              &pid,
		StartTime:        "2026-11-28T12:00:00Z",
		UptimeSecs:       42,
		RestartCount:     2,
		LastExitReason:   "SIGTERM",
		LastHealthResult: "ok",
		Paused:           false,
		Controlled:       true,
		Engine:           &engine,
		EngineReady:      &engineReady,
	}

	r.mirrorSessionStatus(session, wSession)

	if session.Status.Phase != kubeadpv1alpha1.AgentSessionPhaseRunning {
		t.Errorf("expected phase Running, got %s", session.Status.Phase)
	}
	if session.Status.PID == nil || *session.Status.PID != 1234 {
		t.Errorf("expected PID 1234, got %v", session.Status.PID)
	}
	if session.Status.UptimeSecs != 42 {
		t.Errorf("expected uptime 42, got %d", session.Status.UptimeSecs)
	}
	if session.Status.RestartCount != 2 {
		t.Errorf("expected restarts 2, got %d", session.Status.RestartCount)
	}
	if session.Status.Engine != "claude-code" {
		t.Errorf("expected engine claude-code, got %s", session.Status.Engine)
	}
	if session.Status.EngineReady == nil || !*session.Status.EngineReady {
		t.Errorf("expected engineReady true")
	}
	if session.Status.StartTime == nil {
		t.Errorf("expected non-nil startTime")
	} else if session.Status.StartTime.Time.Format(time.RFC3339) != "2026-11-28T12:00:00Z" {
		t.Errorf("unexpected startTime: %v", session.Status.StartTime.Time)
	}
}

func TestBuildWorkerClientForAgentSecretReadError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: "http://127.0.0.1:4096",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Secret); ok {
					return errors.New("simulated secret read failure")
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	_, err := buildWorkerClientForAgent(context.Background(), cl, agent)
	if err == nil || !strings.Contains(err.Error(), "simulated secret read failure") {
		t.Fatalf("expected the secret read error to be returned, got: %v", err)
	}
}

func TestBuildWorkerClientForAgentSecretNotFound(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: "http://127.0.0.1:4096",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
		Build()

	_, err := buildWorkerClientForAgent(context.Background(), cl, agent)
	if err == nil {
		t.Fatalf("expected an error for a missing secret, got nil")
	}
}
