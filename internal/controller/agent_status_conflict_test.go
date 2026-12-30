// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// A Conflict on the Agent status write is not returned as a reconcile error:
// updateAgentStatus reports it via errStatusConflict so callers requeue quietly.
func TestUpdateAgentStatusConflictIsAMarker(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", ResourceVersion: "1"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
		WithStatusSubresource(agent).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				return apierrors.NewConflict(schema.GroupResource{Group: "kubeadp.io", Resource: "agents"}, obj.GetName(), errors.New("conflict"))
			},
		}).
		Build()
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	err := r.updateAgentStatus(context.Background(), agent, nil)
	if !errors.Is(err, errStatusConflict) {
		t.Fatalf("expected errStatusConflict, got %v", err)
	}
}

// A Conflict on a validation status write is swallowed by the caller paths, so
// only errStatusConflict escapes updateAgentStatus; other errors keep their wrap.
func TestUpdateAgentStatusOtherErrorsKeepContext(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", ResourceVersion: "1"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
		WithStatusSubresource(agent).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				return apierrors.NewForbidden(schema.GroupResource{Group: "kubeadp.io", Resource: "agents"}, obj.GetName(), errors.New("denied"))
			},
		}).
		Build()
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	err := r.updateAgentStatus(context.Background(), agent, nil)
	if err == nil || errors.Is(err, errStatusConflict) {
		t.Fatalf("expected a wrapped non-conflict error, got %v", err)
	}
	if !apierrors.IsForbidden(errors.Unwrap(err)) && !apierrors.IsForbidden(err) {
		t.Fatalf("expected the underlying Forbidden error, got %v", err)
	}
}

// confirmMissingReader re-checks a NotFound against the direct reader.
func TestConfirmMissingReaderFallsBackToAPIReader(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	missing := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cm", Namespace: "ns"}}
	cached := fake.NewClientBuilder().WithScheme(scheme).Build()
	direct := fake.NewClientBuilder().WithScheme(scheme).WithObjects(missing).Build()
	r := confirmMissingReader{Client: cached, APIReader: direct}

	var got corev1.ConfigMap
	if err := r.Get(context.Background(), client.ObjectKey{Name: "cm", Namespace: "ns"}, &got); err != nil {
		t.Fatalf("expected the APIReader fallback to find the object: %v", err)
	}
	if err := r.Get(context.Background(), client.ObjectKey{Name: "nope", Namespace: "ns"}, &got); !apierrors.IsNotFound(err) {
		t.Fatalf("expected NotFound when both readers miss, got %v", err)
	}
	// A cache-only reader (APIReader nil) keeps returning NotFound.
	cacheOnly := confirmMissingReader{Client: cached}
	if err := cacheOnly.Get(context.Background(), client.ObjectKey{Name: "cm", Namespace: "ns"}, &got); !apierrors.IsNotFound(err) {
		t.Fatalf("expected NotFound without APIReader, got %v", err)
	}
}

// TestUpdateAgentStatusSecondWriteSkipped verifies that after the first write
// updateAgentStatus updates the base to what was stored, so a second call in
// the same reconcile that recomputes the same status does not write again.
func TestUpdateAgentStatusSecondWriteSkipped(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", ResourceVersion: "1"},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
			// A jobs-only host is not an orchestrator, so the orchestrator's
			// moving ObservedAt heartbeat is not part of the recompute and the
			// status of an unchanged agent is bit-for-bit reproducible.
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
		},
	}
	writes := 0
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
		WithStatusSubresource(agent).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				writes++
				return cl.Status().Update(ctx, obj, opts...)
			},
		}).
		Build()
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}

	base := agent.Status.DeepCopy()
	if err := r.updateAgentStatus(context.Background(), agent, base); err != nil {
		t.Fatalf("first update failed: %v", err)
	}
	if writes != 1 {
		t.Fatalf("want 1 status write after the first call, got %d", writes)
	}
	// The second call recomputes the same status on top of what the first call
	// already produced; base now tracks the stored value, so the write is
	// skipped instead of comparing against the pre-write snapshot and writing
	// again.
	if err := r.updateAgentStatus(context.Background(), agent, base); err != nil {
		t.Fatalf("second update failed: %v", err)
	}
	if writes != 1 {
		t.Fatalf("want no second status write for an identical recomputation, got %d writes", writes)
	}
}
