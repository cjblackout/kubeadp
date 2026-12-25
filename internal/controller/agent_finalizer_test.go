// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestReconcileAgentAddsFinalizer(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "finalizer-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
		WithStatusSubresource(agent).
		Build()

	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var got kubeadpv1alpha1.Agent
	if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if !controllerutil.ContainsFinalizer(&got, AgentFinalizer) {
		t.Fatalf("expected %s finalizer to be present, got %v", AgentFinalizer, got.Finalizers)
	}
}

func TestReconcileAgentDeletionEndsServerPodThenReleasesFinalizer(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "delete-agent",
			Namespace:         "default",
			Finalizers:        []string{AgentFinalizer},
			DeletionTimestamp: &metav1.Time{Time: time.Now()},
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerDeploymentName(agent.Name),
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(agent, kubeadpv1alpha1.GroupVersion.WithKind("Agent")),
			},
		},
	}
	// A ConfigMap owned by the Agent stayed after the pod is gone; it is left for
	// owner-reference garbage collection, not deleted by the finalizer.
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      agent.Name + "-worker-config",
			Namespace: "default",
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(agent, kubeadpv1alpha1.GroupVersion.WithKind("Agent")),
			},
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, dep, cm).
		WithStatusSubresource(agent).
		Build()

	rec := events.NewFakeRecorder(10)
	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: rec,
	}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	// The server Deployment (pod) is ended first.
	var depGot appsv1.Deployment
	if err := c.Get(context.Background(), types.NamespacedName{Name: dep.Name, Namespace: "default"}, &depGot); err == nil {
		t.Fatalf("expected server Deployment to be deleted, but it still exists")
	} else if !apierrors.IsNotFound(err) {
		t.Fatalf("get deployment after delete: %v", err)
	}

	// The finalizer is released, which lets the fake client finish the deletion:
	// the Agent no longer exists once the last finalizer is removed.
	var agentGot kubeadpv1alpha1.Agent
	agentErr := c.Get(context.Background(), req.NamespacedName, &agentGot)
	if agentErr == nil {
		t.Fatalf("expected Agent to be deleted after the finalizer was released, but it still exists with finalizers %v", agentGot.Finalizers)
	} else if !apierrors.IsNotFound(agentErr) {
		t.Fatalf("get agent after finalizer release: %v", agentErr)
	}

	// The owned ConfigMap is left for owner-reference GC (not explicitly deleted).
	var cmGot corev1.ConfigMap
	if err := c.Get(context.Background(), types.NamespacedName{Name: cm.Name, Namespace: "default"}, &cmGot); err != nil {
		t.Fatalf("expected owned ConfigMap to remain for GC, got error: %v", err)
	}
}

func TestReconcileAgentDeletionRetainEmitsEvent(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	retain := kubeadpv1alpha1.DeletionPolicyRetain
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "retain-agent",
			Namespace:         "default",
			UID:               types.UID("retain-agent-uid"),
			Finalizers:        []string{AgentFinalizer},
			DeletionTimestamp: &metav1.Time{Time: time.Now()},
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				DeletionPolicy: retain,
			},
		},
	}
	// One claim is still owned by the Agent, the other was created under the Retain
	// policy: the owner reference must go and the event must name both.
	sessionPVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerSessionPVCName(agent.Name),
			Namespace: "default",
			Labels:    getServerLabels(agent.Name),
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(agent, kubeadpv1alpha1.GroupVersion.WithKind("Agent")),
			},
		},
	}
	workspacePVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerWorkspacePVCName(agent.Name),
			Namespace: "default",
			Labels:    getServerLabels(agent.Name),
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, sessionPVC, workspacePVC).
		WithStatusSubresource(agent).
		Build()

	fr := events.NewFakeRecorder(10)
	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: fr,
	}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	// The claims must have lost their owner reference before the finalizer is released.
	for _, name := range []string{ServerSessionPVCName(agent.Name), ServerWorkspacePVCName(agent.Name)} {
		var pvc corev1.PersistentVolumeClaim
		if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &pvc); err != nil {
			t.Fatalf("expected retained PVC %s: %v", name, err)
		}
		if len(pvc.OwnerReferences) != 0 {
			t.Fatalf("expected owner reference removed from retained PVC %s, got %+v", name, pvc.OwnerReferences)
		}
	}

	select {
	case ev := <-fr.Events:
		if !strings.Contains(ev, "VolumesRetained") || !strings.Contains(ev, ServerSessionPVCName(agent.Name)) ||
			!strings.Contains(ev, ServerWorkspacePVCName(agent.Name)) {
			t.Fatalf("expected a VolumesRetained event naming both claims, got %q", ev)
		}
	default:
		t.Fatalf("expected a VolumesRetained event for a Retain-policy Agent deletion, but none was emitted")
	}
}

func TestReconcileAgentDeletionPerVolumeRetain(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "per-vol-retain-agent",
			Namespace:         "default",
			UID:               types.UID("per-vol-retain-uid"),
			Finalizers:        []string{AgentFinalizer},
			DeletionTimestamp: &metav1.Time{Time: time.Now()},
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions:  &kubeadpv1alpha1.VolumePersistence{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyRetain},
				Workspace: &kubeadpv1alpha1.VolumePersistence{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyRetain},
			},
		},
	}
	sessionPVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerSessionPVCName(agent.Name),
			Namespace: "default",
			Labels:    getServerLabels(agent.Name),
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(agent, kubeadpv1alpha1.GroupVersion.WithKind("Agent")),
			},
		},
	}
	workspacePVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerWorkspacePVCName(agent.Name),
			Namespace: "default",
			Labels:    getServerLabels(agent.Name),
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(agent, kubeadpv1alpha1.GroupVersion.WithKind("Agent")),
			},
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, sessionPVC, workspacePVC).
		WithStatusSubresource(agent).
		Build()

	fr := events.NewFakeRecorder(10)
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: fr}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	for _, name := range []string{ServerSessionPVCName(agent.Name), ServerWorkspacePVCName(agent.Name)} {
		var pvc corev1.PersistentVolumeClaim
		if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &pvc); err != nil {
			t.Fatalf("expected retained PVC %s: %v", name, err)
		}
		if len(pvc.OwnerReferences) != 0 {
			t.Fatalf("expected owner reference removed from retained PVC %s, got %+v", name, pvc.OwnerReferences)
		}
	}

	select {
	case ev := <-fr.Events:
		if !strings.Contains(ev, "VolumesRetained") || !strings.Contains(ev, ServerSessionPVCName(agent.Name)) ||
			!strings.Contains(ev, ServerWorkspacePVCName(agent.Name)) {
			t.Fatalf("expected a VolumesRetained event naming both claims, got %q", ev)
		}
	default:
		t.Fatalf("expected a VolumesRetained event, but none was emitted")
	}
}

func TestReconcileAgentDeletionMixedPolicies(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "mixed-policy-agent",
			Namespace:         "default",
			UID:               types.UID("mixed-policy-uid"),
			Finalizers:        []string{AgentFinalizer},
			DeletionTimestamp: &metav1.Time{Time: time.Now()},
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				// Deprecated top-level Retain is overridden by sessions: Delete.
				DeletionPolicy: kubeadpv1alpha1.DeletionPolicyRetain,
				Sessions:       &kubeadpv1alpha1.VolumePersistence{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyDelete},
			},
		},
	}
	sessionPVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerSessionPVCName(agent.Name),
			Namespace: "default",
			Labels:    getServerLabels(agent.Name),
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(agent, kubeadpv1alpha1.GroupVersion.WithKind("Agent")),
			},
		},
	}
	workspacePVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerWorkspacePVCName(agent.Name),
			Namespace: "default",
			Labels:    getServerLabels(agent.Name),
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(agent, kubeadpv1alpha1.GroupVersion.WithKind("Agent")),
			},
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, sessionPVC, workspacePVC).
		WithStatusSubresource(agent).
		Build()

	fr := events.NewFakeRecorder(10)
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: fr}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var gotSession corev1.PersistentVolumeClaim
	if err := c.Get(context.Background(), types.NamespacedName{Name: ServerSessionPVCName(agent.Name), Namespace: "default"}, &gotSession); err != nil {
		t.Fatalf("get session PVC: %v", err)
	}
	if len(gotSession.OwnerReferences) != 1 || gotSession.OwnerReferences[0].UID != agent.UID {
		t.Fatalf("expected session PVC to keep owner reference for Delete, got %+v", gotSession.OwnerReferences)
	}

	var gotWorkspace corev1.PersistentVolumeClaim
	if err := c.Get(context.Background(), types.NamespacedName{Name: ServerWorkspacePVCName(agent.Name), Namespace: "default"}, &gotWorkspace); err != nil {
		t.Fatalf("get workspace PVC: %v", err)
	}
	if len(gotWorkspace.OwnerReferences) != 0 {
		t.Fatalf("expected workspace PVC owner reference removed for Retain, got %+v", gotWorkspace.OwnerReferences)
	}

	select {
	case ev := <-fr.Events:
		if !strings.Contains(ev, ServerWorkspacePVCName(agent.Name)) || strings.Contains(ev, ServerSessionPVCName(agent.Name)) {
			t.Fatalf("expected VolumesRetained event naming only workspace PVC, got %q", ev)
		}
	default:
		t.Fatalf("expected a VolumesRetained event, but none was emitted")
	}
}

// TestReconcileAgentDeletionAgentOldRetainBeatsTemplateSessionDelete ensures that
// an Agent's deprecated top-level Retain beats a template's per-volume Delete.
func TestReconcileAgentDeletionAgentOldRetainBeatsTemplateSessionDelete(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	tmpl := &kubeadpv1alpha1.AgentTemplate{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "delete-sessions-tmpl",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentTemplateSpec{
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{DeletionPolicy: kubeadpv1alpha1.DeletionPolicyDelete},
			},
		},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "old-retain-agent",
			Namespace:         "default",
			UID:               types.UID("old-retain-uid"),
			Finalizers:        []string{AgentFinalizer},
			DeletionTimestamp: &metav1.Time{Time: time.Now()},
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TemplateRef:  &kubeadpv1alpha1.AgentTemplateReference{Name: tmpl.Name},
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				DeletionPolicy: kubeadpv1alpha1.DeletionPolicyRetain,
			},
		},
	}
	sessionPVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerSessionPVCName(agent.Name),
			Namespace: "default",
			Labels:    getServerLabels(agent.Name),
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(agent, kubeadpv1alpha1.GroupVersion.WithKind("Agent")),
			},
		},
	}
	workspacePVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ServerWorkspacePVCName(agent.Name),
			Namespace: "default",
			Labels:    getServerLabels(agent.Name),
			OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(agent, kubeadpv1alpha1.GroupVersion.WithKind("Agent")),
			},
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(tmpl, agent, sessionPVC, workspacePVC).
		WithStatusSubresource(agent).
		Build()

	fr := events.NewFakeRecorder(10)
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: fr}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	for _, name := range []string{ServerSessionPVCName(agent.Name), ServerWorkspacePVCName(agent.Name)} {
		var pvc corev1.PersistentVolumeClaim
		if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &pvc); err != nil {
			t.Fatalf("get PVC %s: %v", name, err)
		}
		if len(pvc.OwnerReferences) != 0 {
			t.Fatalf("expected owner reference removed from %s (agent Retain beats template Delete), got %+v", name, pvc.OwnerReferences)
		}
	}
}

// TestReconcileAgentDeletionWaitsForPod verifies that when the Agent's pod is still
// present the finalizer is NOT released, but the deletion is requeued; once the pod
// is gone the finalizer is released.
func TestReconcileAgentDeletionWaitsForPod(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	now := time.Now()
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "wait-agent",
			Namespace:         "default",
			Finalizers:        []string{AgentFinalizer},
			DeletionTimestamp: &metav1.Time{Time: now},
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "wait-agent-pod",
			Namespace: "default",
			Labels:    getServerLabels(agent.Name),
		},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, pod).
		WithStatusSubresource(agent).
		Build()

	fr := events.NewFakeRecorder(10)
	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: fr,
	}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}}
	res, err := r.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	// The pod is still present and within the deadline: the finalizer must NOT be
	// released and the deletion must be requeued.
	if res.RequeueAfter == 0 {
		t.Fatalf("expected the deletion to be requeued while the pod is still present, got %+v", res)
	}
	var agentGot kubeadpv1alpha1.Agent
	if err := c.Get(context.Background(), req.NamespacedName, &agentGot); err != nil {
		t.Fatalf("expected Agent to remain with a finalizer while its pod is present, got %v", err)
	}
	if !controllerutil.ContainsFinalizer(&agentGot, AgentFinalizer) {
		t.Fatalf("expected finalizer to still be present while the pod is present, got %v", agentGot.Finalizers)
	}

	// Remove the pod; the next reconcile releases the finalizer (and the Agent is gone).
	if err := c.Delete(context.Background(), pod); err != nil {
		t.Fatalf("delete pod: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile after pod gone: %v", err)
	}
	var agentAfter kubeadpv1alpha1.Agent
	agentErr := c.Get(context.Background(), req.NamespacedName, &agentAfter)
	if agentErr == nil {
		t.Fatalf("expected Agent to be deleted after the pod is gone and the finalizer released, but it still exists with finalizers %v", agentAfter.Finalizers)
	} else if !apierrors.IsNotFound(agentErr) {
		t.Fatalf("get agent after finalizer release: %v", agentErr)
	}
}

func TestAgentDeletionReleasesOnlyWhenThePodIsGone(t *testing.T) {
	pod := func(ns string, terminating bool) *corev1.Pod {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: ns, Labels: getServerLabels("a")}}
		if terminating {
			p.DeletionTimestamp = &metav1.Time{Time: time.Now()}
			p.Finalizers = []string{"test/hold"}
		}
		return p
	}
	for name, tc := range map[string]struct {
		pod      *corev1.Pod
		template string
		age      time.Duration
		released bool
		event    string
	}{
		"terminating pod":                   {pod: pod("default", true)},
		"terminating pod past the deadline": {pod: pod("default", true), age: agentDeletionTimeout + time.Second, released: true, event: "AgentDeletionDeadline"},
		"same name in another namespace":    {pod: pod("other", false), released: true},
		"template already deleted":          {pod: pod("other", false), template: "gone", released: true},
	} {
		t.Run(name, func(t *testing.T) {
			scheme := newTestAgentReconcilerScheme(t)
			agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{
				Name: "a", Namespace: "default", UID: "uid-a", Finalizers: []string{AgentFinalizer},
				DeletionTimestamp: &metav1.Time{Time: time.Now().Add(-tc.age)},
			}}
			if tc.template != "" {
				agent.Spec.TemplateRef = &kubeadpv1alpha1.AgentTemplateReference{Name: tc.template}
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, tc.pod).WithStatusSubresource(agent).Build()
			rec := events.NewFakeRecorder(10)
			r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: rec}
			key := types.NamespacedName{Name: "a", Namespace: "default"}
			if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatal(err)
			}
			err := c.Get(context.Background(), key, &kubeadpv1alpha1.Agent{})
			if released := apierrors.IsNotFound(err); released != tc.released {
				t.Fatalf("released = %v, want %v (%v)", released, tc.released, err)
			}
			got := ""
			if len(rec.Events) > 0 {
				got = <-rec.Events
			}
			if (tc.event == "") != (got == "") || !strings.Contains(got, tc.event) {
				t.Fatalf("event %q, want %q", got, tc.event)
			}
		})
	}
}
