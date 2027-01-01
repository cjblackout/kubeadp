// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeworker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestSessionConfigHashCanonical(t *testing.T) {
	s := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef:   kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			MaxCrashes: ptr.To(int32(3)),
		},
	}
	h := SessionConfigHash(nil, s, "/workspace")
	if len(h) != 64 {
		t.Fatalf("expected 64-char sha256 hex, got len %d (%q)", len(h), h)
	}
	if h != SessionConfigHash(nil, s, "/workspace") {
		t.Fatalf("SessionConfigHash is not deterministic")
	}
}

func TestClassifySessionChange(t *testing.T) {
	base := &kubeadpv1alpha1.AgentSession{
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			MaxCrashes: ptr.To(int32(3)),
			Repo:       &kubeadpv1alpha1.SessionRepo{URL: "https://example.com/repo.git"},
		},
	}
	liveChanged := base.DeepCopy()
	liveChanged.Spec.MaxCrashes = ptr.To(int32(5))

	repoChanged := base.DeepCopy()
	repoChanged.Spec.Repo.URL = "https://example.com/other.git"

	instrChanged := base.DeepCopy()
	instrChanged.Spec.Instructions = &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "cm"}, Key: "k"}

	tests := []struct {
		name            string
		oldSess         *kubeadpv1alpha1.AgentSession
		newSess         *kubeadpv1alpha1.AgentSession
		wantLive        bool
		wantRequiresRol bool
	}{
		{"live model change", base, liveChanged, true, false},
		{"repo change requires roll", base, repoChanged, false, true},
		{"instructions change requires roll", base, instrChanged, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifySessionChange(tc.oldSess, tc.newSess)
			if got.Live != tc.wantLive || got.RequiresPodRoll != tc.wantRequiresRol {
				t.Fatalf("ClassifySessionChange() = %+v, want live=%v roll=%v", got, tc.wantLive, tc.wantRequiresRol)
			}
		})
	}
}

func TestRenderOrchestratorConfigWithSessionsApply(t *testing.T) {
	sessions := []kubeadpv1alpha1.AgentSession{
		{ObjectMeta: metav1.ObjectMeta{Name: "alpha"}, Status: kubeadpv1alpha1.AgentSessionStatus{WorkDir: "/workspace/sessions/alpha"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "without-folder"}},
	}
	oldAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}},
	}
	var oldCfg struct {
		Sessions []json.RawMessage `json:"sessions"`
	}
	if err := json.Unmarshal(RenderOrchestratorConfig(oldAgent, sessions, "/workspace"), &oldCfg); err != nil {
		t.Fatalf("unmarshal old config: %v", err)
	}
	if len(oldCfg.Sessions) != 1 {
		t.Fatalf("expected only the session with a decided folder without sessions.apply, got %d", len(oldCfg.Sessions))
	}

	newAgent := oldAgent.DeepCopy()
	newAgent.Status.Worker = &kubeadpv1alpha1.WorkerStatus{
		Features: []string{kubeadp.FeatureSessionsApply},
	}
	var newCfg struct {
		Sessions []json.RawMessage `json:"sessions"`
	}
	if err := json.Unmarshal(RenderOrchestratorConfig(newAgent, sessions, "/workspace"), &newCfg); err != nil {
		t.Fatalf("unmarshal new config: %v", err)
	}
	if len(newCfg.Sessions) != 0 {
		t.Fatalf("expected 0 sessions with sessions.apply, got %d", len(newCfg.Sessions))
	}
}

func newTestSessionReconcileSetup(t *testing.T, features []string) (*fakeworker.Worker, *kubeadpv1alpha1.Agent, *corev1.Secret) {
	t.Helper()
	w := fakeworker.New("")
	if len(features) > 0 {
		w.SetFeatures(features)
	}
	u, err := url.Parse(w.URL())
	if err != nil {
		t.Fatalf("parse fake worker URL: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse fake worker port: %v", err)
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			WorkspaceDir: "/workspace",
			Port:         int32(port),
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:         w.URL(),
			ServiceName: u.Hostname(),
			Worker: &kubeadpv1alpha1.WorkerStatus{
				Features: features,
			},
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretNameFor(agent), Namespace: "default"},
		Data:       map[string][]byte{"token": []byte("test-token")},
	}
	return w, agent, secret
}

func TestAgentSessionReconcileLiveApply(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	w, agent, secret := newTestSessionReconcileSetup(t, []string{kubeadp.FeatureSessionsApply, runSettingsFeature})
	defer w.Close()

	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef:   kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			MaxCrashes: ptr.To(int32(3)),
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{WorkDir: "/workspace/sessions/alpha"},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&kubeadpv1alpha1.AgentSession{}).
		WithObjects(agent, secret, session).
		Build()
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Client: cl, Scheme: scheme, Recorder: rec}
	ctx := context.Background()
	nn := types.NamespacedName{Namespace: "default", Name: "alpha"}

	// 1. Create -> live apply
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: nn}); err != nil {
		t.Fatalf("reconcile create failed: %v", err)
	}
	var got kubeadpv1alpha1.AgentSession
	if err := cl.Get(ctx, nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	if !controllerutil.ContainsFinalizer(&got, kubeadpv1alpha1.AgentSessionFinalizer) {
		t.Fatalf("expected finalizer %s (conditions: %+v)", kubeadpv1alpha1.AgentSessionFinalizer, got.Status.Conditions)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, SessionConditionApplied)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != SessionReasonApplied {
		t.Fatalf("expected Applied=True, got %+v", cond)
	}
	if got.Status.Source != "api" || got.Status.AppliedAt == nil || len(got.Status.ConfigHash) != 64 {
		t.Fatalf("unexpected status: %+v", got.Status)
	}
	firstHash := got.Status.ConfigHash

	// An unchanged session is not applied again; changed contexts are.
	applies := func() int {
		n := 0
		for _, req := range w.Requests() {
			if req.Method == http.MethodPut && req.Path == "/api/v1/sessions/alpha" {
				n++
			}
		}
		return n
	}
	reconcileTwice := func() {
		t.Helper()
		for range 2 {
			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: nn}); err != nil {
				t.Fatalf("reconcile failed: %v", err)
			}
		}
		if err := cl.Get(ctx, nn, &got); err != nil {
			t.Fatalf("get session: %v", err)
		}
	}
	reconcileTwice()
	if n := applies(); n != 1 {
		t.Fatalf("an unchanged session was applied %d times, want 1", n)
	}
	got.Spec.Contexts = []kubeadpv1alpha1.ContextItem{{Type: kubeadpv1alpha1.ContextTypeText, Text: "rules", MountPath: "rules.md"}}
	if err := cl.Update(ctx, &got); err != nil {
		t.Fatalf("update contexts: %v", err)
	}
	reconcileTwice()
	if n := applies(); n != 2 {
		t.Fatalf("changed contexts led to %d applies in total, want 2", n)
	}

	// A context without a path reaches the session with its instructions.
	got.Spec.Contexts = append(got.Spec.Contexts, kubeadpv1alpha1.ContextItem{Type: kubeadpv1alpha1.ContextTypeText, Text: "always answer in rhymes"})
	if err := cl.Update(ctx, &got); err != nil {
		t.Fatalf("update contexts: %v", err)
	}
	reconcileTwice()
	delivered := 0
	for _, req := range w.Requests() {
		if req.Method == http.MethodPut && strings.Contains(string(req.Body), "always answer in rhymes") {
			delivered++
		}
	}
	if delivered != 1 {
		t.Fatalf("the text of the context was delivered %d times, want 1", delivered)
	}

	// 2. Live change -> hash updates
	got.Spec.MaxCrashes = ptr.To(int32(5))
	if err := cl.Update(ctx, &got); err != nil {
		t.Fatalf("update session: %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: nn}); err != nil {
		t.Fatalf("reconcile live change failed: %v", err)
	}
	if err := cl.Get(ctx, nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	if got.Status.ConfigHash == firstHash {
		t.Fatalf("expected ConfigHash to change after live spec update")
	}

	// 3. Migration: file-defined session -> AppliedPendingRestart, then Applied after file cleared
	w.SetFileSession("migrating", "old-hash")
	mig := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "migrating", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"}},
	}
	if err := cl.Create(ctx, mig); err != nil {
		t.Fatalf("create migrating session: %v", err)
	}
	mig.Status.WorkDir = "/workspace/sessions/migrating"
	if err := cl.Status().Update(ctx, mig); err != nil {
		t.Fatal(err)
	}
	migNN := types.NamespacedName{Namespace: "default", Name: "migrating"}
	res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: migNN})
	if err != nil || res.RequeueAfter == 0 {
		t.Fatalf("expected requeue for AppliedPendingRestart, got res=%+v err=%v", res, err)
	}
	if err := cl.Get(ctx, migNN, mig); err != nil {
		t.Fatalf("get migrating: %v", err)
	}
	migCond := meta.FindStatusCondition(mig.Status.Conditions, SessionConditionApplied)
	if migCond == nil || migCond.Reason != SessionReasonAppliedPendingRestart {
		t.Fatalf("expected AppliedPendingRestart, got %+v", migCond)
	}
	w.ClearFileSession("migrating")
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: migNN}); err != nil {
		t.Fatalf("reconcile migrating after clear failed: %v", err)
	}
	if err := cl.Get(ctx, migNN, mig); err != nil {
		t.Fatalf("get migrating: %v", err)
	}
	migCond = meta.FindStatusCondition(mig.Status.Conditions, SessionConditionApplied)
	if migCond == nil || migCond.Status != metav1.ConditionTrue {
		t.Fatalf("expected Applied=True after migration, got %+v", migCond)
	}

	// 4. Delete -> removes session from daemon and removes finalizer
	if err := cl.Delete(ctx, &got); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: nn}); err != nil {
		t.Fatalf("reconcile delete failed: %v", err)
	}
	if err := cl.Get(ctx, nn, &got); err == nil {
		t.Fatalf("expected session to be deleted after finalizer removal")
	}

	// 5. Daemon down at delete -> the session stays Pending until the agent
	// confirms the removal; no timeout releases it.
	w.Close()
	if err := cl.Delete(ctx, mig); err != nil {
		t.Fatalf("delete migrating: %v", err)
	}
	res, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: migNN})
	if err != nil {
		t.Fatalf("reconcile delete failed: %v", err)
	}
	if res.RequeueAfter != sessionDeleteWaitRequeue {
		t.Fatalf("expected requeue after %s while waiting for the agent, got %+v", sessionDeleteWaitRequeue, res)
	}
	if err := cl.Get(ctx, migNN, mig); err != nil {
		t.Fatalf("session must remain while the daemon cannot confirm the removal, got: %v", err)
	}
	if !controllerutil.ContainsFinalizer(mig, kubeadpv1alpha1.AgentSessionFinalizer) {
		t.Fatalf("finalizer must remain while the deletion waits")
	}
	if mig.Status.Phase != kubeadpv1alpha1.AgentSessionPhasePending {
		t.Fatalf("expected phase Pending while the deletion waits, got %s", mig.Status.Phase)
	}
	waitCond := meta.FindStatusCondition(mig.Status.Conditions, SessionConditionSupervised)
	if waitCond == nil || waitCond.Status != metav1.ConditionFalse || waitCond.Reason != SessionReasonDeleteWaitingForAgent {
		t.Fatalf("expected Supervised=False DeleteWaitingForAgent, got %+v", waitCond)
	}
	select {
	case ev := <-rec.Events:
		if !strings.Contains(ev, "SessionDeleteWaiting") || !strings.Contains(ev, "waits for agent") {
			t.Fatalf("expected SessionDeleteWaiting event, got %q", ev)
		}
	default:
		t.Fatalf("expected SessionDeleteWaiting event")
	}
}

// TestAgentSessionDeletionWaitsForAgent covers the removal of a session while
// its agent cannot confirm it: the session stays in phase Pending until the
// agent answers again, and is released at once when the agent is deleted or
// gone.
func TestAgentSessionDeletionWaitsForAgent(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	ctx := context.Background()
	nn := types.NamespacedName{Namespace: "default", Name: "alpha"}
	agentNN := types.NamespacedName{Namespace: "default", Name: "orch"}

	condFalse := metav1.ConditionFalse
	condTrue := metav1.ConditionTrue

	// newSetup builds an agent with the sessions.apply feature, a session with
	// the session finalizer, and reconciler; the agent carries the given
	// suspend state and WorkerReachable condition (nil: absent).
	newSetup := func(t *testing.T, suspend bool, reachable *metav1.ConditionStatus, agentFinalized, daemonDown bool) (*fakeworker.Worker, client.Client, *events.FakeRecorder, *AgentSessionReconciler) {
		t.Helper()
		w, agent, secret := newTestSessionReconcileSetup(t, []string{kubeadp.FeatureSessionsApply})
		if daemonDown {
			w.Close()
		} else {
			t.Cleanup(w.Close)
		}
		agent.Spec.Suspend = suspend
		if reachable != nil {
			agent.Status.Conditions = append(agent.Status.Conditions, metav1.Condition{
				Type:    kubeadpv1alpha1.ConditionTypeWorkerReachable,
				Status:  *reachable,
				Reason:  "WorkerReachable",
				Message: "test",
			})
		}
		if agentFinalized {
			agent.Finalizers = append(agent.Finalizers, "test/finalizer")
		}
		session := &kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{
				Name:       "alpha",
				Namespace:  "default",
				Finalizers: []string{kubeadpv1alpha1.AgentSessionFinalizer},
			},
			Spec: kubeadpv1alpha1.AgentSessionSpec{
				AgentRef:   kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
				MaxCrashes: ptr.To(int32(3)),
			},
			Status: kubeadpv1alpha1.AgentSessionStatus{
				Phase:   kubeadpv1alpha1.AgentSessionPhaseRunning,
				WorkDir: "/workspace/sessions/alpha",
			},
		}
		cl := fake.NewClientBuilder().
			WithScheme(scheme).
			WithStatusSubresource(&kubeadpv1alpha1.AgentSession{}).
			WithObjects(agent, secret, session).
			Build()
		rec := events.NewFakeRecorder(10)
		return w, cl, rec, &AgentSessionReconciler{Client: cl, Scheme: scheme, Recorder: rec}
	}

	startDeletion := func(t *testing.T, cl client.Client, r *AgentSessionReconciler) (ctrl.Result, error) {
		t.Helper()
		var session kubeadpv1alpha1.AgentSession
		if err := cl.Get(ctx, nn, &session); err != nil {
			t.Fatalf("get session: %v", err)
		}
		if err := cl.Delete(ctx, &session); err != nil {
			t.Fatalf("delete session: %v", err)
		}
		return r.Reconcile(ctx, ctrl.Request{NamespacedName: nn})
	}

	assertWaiting := func(t *testing.T, cl client.Client, eventsRec *events.FakeRecorder, wantRequeue bool) {
		t.Helper()
		var session kubeadpv1alpha1.AgentSession
		if err := cl.Get(ctx, nn, &session); err != nil {
			t.Fatalf("session must remain while the deletion waits, got: %v", err)
		}
		if !controllerutil.ContainsFinalizer(&session, kubeadpv1alpha1.AgentSessionFinalizer) {
			t.Fatalf("finalizer must remain while the deletion waits")
		}
		if session.Status.Phase != kubeadpv1alpha1.AgentSessionPhasePending {
			t.Fatalf("expected phase Pending while the deletion waits, got %s", session.Status.Phase)
		}
		cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionSupervised)
		if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != SessionReasonDeleteWaitingForAgent {
			t.Fatalf("expected Supervised=False DeleteWaitingForAgent, got %+v", cond)
		}
		if wantRequeue {
			select {
			case ev := <-eventsRec.Events:
				if !strings.Contains(ev, "SessionDeleteWaiting") {
					t.Fatalf("expected SessionDeleteWaiting event, got %q", ev)
				}
			default:
				t.Fatalf("expected SessionDeleteWaiting event")
			}
		}
	}

	assertGone := func(t *testing.T, cl client.Client) {
		t.Helper()
		var session kubeadpv1alpha1.AgentSession
		if err := cl.Get(ctx, nn, &session); err == nil {
			t.Fatalf("expected the session to be gone")
		}
	}

	deleteRequests := func(w *fakeworker.Worker) int {
		n := 0
		for _, req := range w.Requests() {
			if req.Method == http.MethodDelete {
				n++
			}
		}
		return n
	}

	t.Run("suspended agent waits", func(t *testing.T) {
		// A suspended agent's worker is down and reported unreachable.
		_, cl, rec, r := newSetup(t, true, &condFalse, false, true)
		res, err := startDeletion(t, cl, r)
		if err != nil {
			t.Fatalf("reconcile delete failed: %v", err)
		}
		if res.RequeueAfter != sessionDeleteWaitRequeue {
			t.Fatalf("expected requeue after %s while waiting for the agent, got %+v", sessionDeleteWaitRequeue, res)
		}
		assertWaiting(t, cl, rec, true)
		// Reconciling the same wait again does not emit a second event.
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: nn}); err != nil {
			t.Fatalf("reconcile wait failed: %v", err)
		}
		select {
		case ev := <-rec.Events:
			t.Fatalf("unexpected second event %q", ev)
		default:
		}
	})

	t.Run("unreachable worker waits without a delete call", func(t *testing.T) {
		// The worker is up, but the agent reports it unreachable; the daemon
		// must not be asked at all while it is known to be down.
		w, cl, rec, r := newSetup(t, false, &condFalse, false, false)
		if _, err := startDeletion(t, cl, r); err != nil {
			t.Fatalf("reconcile delete failed: %v", err)
		}
		assertWaiting(t, cl, rec, true)
		if n := deleteRequests(w); n != 0 {
			t.Fatalf("expected no DELETE requests while the worker is unreachable, got %d", n)
		}
	})

	t.Run("removed once the agent answers again", func(t *testing.T) {
		w, cl, rec, r := newSetup(t, false, &condFalse, false, false)
		if _, err := startDeletion(t, cl, r); err != nil {
			t.Fatalf("reconcile delete failed: %v", err)
		}
		assertWaiting(t, cl, rec, true)
		// The agent's worker is back: the condition flips to True and the
		// deletion is confirmed on the next reconcile.
		var agent kubeadpv1alpha1.Agent
		if err := cl.Get(ctx, agentNN, &agent); err != nil {
			t.Fatalf("get agent: %v", err)
		}
		for i, cond := range agent.Status.Conditions {
			if cond.Type == kubeadpv1alpha1.ConditionTypeWorkerReachable {
				agent.Status.Conditions[i].Status = metav1.ConditionTrue
			}
		}
		if err := cl.Update(ctx, &agent); err != nil {
			t.Fatalf("update agent: %v", err)
		}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: nn}); err != nil {
			t.Fatalf("reconcile after agent returned failed: %v", err)
		}
		assertGone(t, cl)
		if n := deleteRequests(w); n != 1 {
			t.Fatalf("expected exactly one DELETE request to confirm the removal, got %d", n)
		}
	})

	t.Run("agent being deleted releases the session", func(t *testing.T) {
		// The agent still exists but is terminating (DeletionTimestamp set);
		// its sessions must go with it at once.
		w, cl, rec, r := newSetup(t, false, &condTrue, true, false)
		var agent kubeadpv1alpha1.Agent
		if err := cl.Get(ctx, agentNN, &agent); err != nil {
			t.Fatalf("get agent: %v", err)
		}
		if err := cl.Delete(ctx, &agent); err != nil {
			t.Fatalf("delete agent: %v", err)
		}
		res, err := startDeletion(t, cl, r)
		if err != nil {
			t.Fatalf("reconcile delete failed: %v", err)
		}
		if res.RequeueAfter != 0 || res.Requeue {
			t.Fatalf("expected no requeue for a released session, got %+v", res)
		}
		assertGone(t, cl)
		if n := deleteRequests(w); n != 0 {
			t.Fatalf("expected no DELETE requests for a session released with its agent, got %d", n)
		}
		select {
		case ev := <-rec.Events:
			t.Fatalf("unexpected event %q", ev)
		default:
		}
	})

	t.Run("agent gone releases the session", func(t *testing.T) {
		// The namespace (and with it the agent) is terminating and the agent is
		// already gone; the fake client cannot hold it with a
		// DeletionTimestamp without a finalizer, so its absence covers the same
		// path: the session is released at once.
		_, cl, rec, r := newSetup(t, false, &condTrue, false, false)
		var agent kubeadpv1alpha1.Agent
		if err := cl.Get(ctx, agentNN, &agent); err != nil {
			t.Fatalf("get agent: %v", err)
		}
		if err := cl.Delete(ctx, &agent); err != nil {
			t.Fatalf("delete agent: %v", err)
		}
		if _, err := startDeletion(t, cl, r); err != nil {
			t.Fatalf("reconcile delete failed: %v", err)
		}
		assertGone(t, cl)
		select {
		case ev := <-rec.Events:
			t.Fatalf("unexpected event %q", ev)
		default:
		}
	})
}

func TestAgentSessionReconcileOldDaemonFallback(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	w, agent, secret := newTestSessionReconcileSetup(t, nil)
	defer w.Close()

	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"}},
	}
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&kubeadpv1alpha1.AgentSession{}).
		WithObjects(agent, secret, session).
		Build()
	r := &AgentSessionReconciler{Client: cl, Scheme: scheme}
	nn := types.NamespacedName{Namespace: "default", Name: "legacy"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn}); err != nil {
		t.Fatalf("reconcile old daemon failed: %v", err)
	}
	var got kubeadpv1alpha1.AgentSession
	if err := cl.Get(context.Background(), nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	if controllerutil.ContainsFinalizer(&got, kubeadpv1alpha1.AgentSessionFinalizer) {
		t.Fatalf("did not expect finalizer on old daemon without sessions.apply")
	}
}

func TestOrchestratorPodHasCloneInit(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
	}
	oldPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orch-old",
			Namespace: "default",
			Labels:    map[string]string{"kubeadp.io/agent": "orch"},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "server", Image: "img"}},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, oldPod).Build()
	r := &AgentSessionReconciler{Client: cl, Scheme: scheme}

	has, err := r.orchestratorPodHasCloneInit(context.Background(), agent, "session-clone-repo-sess")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if has {
		t.Fatalf("expected false when pod lacks session-clone init container")
	}

	newPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orch-new",
			Namespace: "default",
			Labels:    map[string]string{"kubeadp.io/agent": "orch"},
		},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "session-clone-repo-sess", Image: "img"}},
			Containers:     []corev1.Container{{Name: "server", Image: "img"}},
		},
	}
	if err := cl.Create(context.Background(), newPod); err != nil {
		t.Fatalf("create newPod: %v", err)
	}

	has, err = r.orchestratorPodHasCloneInit(context.Background(), agent, "session-clone-repo-sess")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !has {
		t.Fatalf("expected true when pod has session-clone init container")
	}
}

func TestSessionRepoChangeSurfacesRequiresPodRollUntilPodRolls(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = appsv1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	w, agent, secret := newTestSessionReconcileSetup(t, []string{kubeadp.FeatureSessionsApply, runSettingsFeature})
	defer w.Close()

	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "repo-sess", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef:   kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			MaxCrashes: ptr.To(int32(3)),
			Repo:       &kubeadpv1alpha1.SessionRepo{URL: "https://example.com/repo.git", Ref: "main"},
		},
	}
	buildDeploy := func(url string) *appsv1.Deployment {
		return &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: ServerDeploymentName(agent.Name), Namespace: "default"},
			Spec: appsv1.DeploymentSpec{
				Template: corev1.PodTemplateSpec{
					Spec: corev1.PodSpec{
						InitContainers: []corev1.Container{{
							Name:    "session-clone-repo-sess",
							Image:   "img",
							Command: []string{"sh", "-c", "true"},
							Env: []corev1.EnvVar{
								{Name: "SESSION_DIR", Value: "/workspace/sessions/repo-sess"},
								{Name: "REPO_URL", Value: url},
								{Name: "REPO_REF", Value: "main"},
							},
						}},
						Containers: []corev1.Container{{Name: "server", Image: "img"}},
					},
				},
			},
		}
	}
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&kubeadpv1alpha1.AgentSession{}).
		WithObjects(agent, secret, session, buildDeploy("https://example.com/repo.git")).
		Build()
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Client: cl, Scheme: scheme, Recorder: rec}
	nn := types.NamespacedName{Namespace: "default", Name: "repo-sess"}

	// First reconcile: the Deployment template carries the matching clone init,
	// so live apply succeeds and the rolled spec is recorded.
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn}); err != nil {
		t.Fatalf("reconcile create failed: %v", err)
	}
	var got kubeadpv1alpha1.AgentSession
	if err := cl.Get(context.Background(), nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, SessionConditionApplied); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("expected Applied=True after initial roll, got %+v", c)
	}
	if got.Status.LastAppliedRepo == "" {
		t.Fatalf("expected LastAppliedRepo recorded on first apply")
	}

	// Change the repo URL in the live session (Deployment template not rolled yet):
	// the change must surface RequiresPodRoll.
	got.Spec.Repo.URL = "https://example.com/changed.git"
	if err := cl.Update(context.Background(), &got); err != nil {
		t.Fatalf("update session: %v", err)
	}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn})
	if err != nil {
		t.Fatalf("reconcile repo change failed: %v", err)
	}
	if res.RequeueAfter != sessionMinBackoff {
		t.Fatalf("expected %v requeue while waiting for pod roll, got %v", sessionMinBackoff, res.RequeueAfter)
	}
	if err := cl.Get(context.Background(), nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, SessionConditionApplied); c == nil || c.Status != metav1.ConditionFalse || c.Reason != SessionReasonRequiresPodRoll {
		t.Fatalf("expected Applied=False RequiresPodRoll while template has old clone, got %+v", c)
	}

	// The Agent reconciler rolls the Deployment template with the new repo URL,
	// then live apply proceeds.
	var realDep appsv1.Deployment
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: ServerDeploymentName(agent.Name)}, &realDep); err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	realDep.Spec.Template.Spec.InitContainers[0].Env[1].Value = "https://example.com/changed.git"
	if err := cl.Update(context.Background(), &realDep); err != nil {
		t.Fatalf("update rolled deployment: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn}); err != nil {
		t.Fatalf("reconcile after roll failed: %v", err)
	}
	if err := cl.Get(context.Background(), nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, SessionConditionApplied); c == nil || c.Status != metav1.ConditionTrue || c.Reason != SessionReasonApplied {
		t.Fatalf("expected Applied=True after pod rolled with new repo, got %+v", c)
	}
}

func TestSessionInstructionsChangeSurfacesRequiresPodRollUntilDeploymentRolls(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = appsv1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	w, agent, secret := newTestSessionReconcileSetup(t, []string{kubeadp.FeatureSessionsApply, runSettingsFeature})
	defer w.Close()

	instrCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "instr-cm", Namespace: "default"},
		Data:       map[string]string{"prompt.md": "v1", "prompt2.md": "v2"},
	}

	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "instr-sess", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef:     kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			MaxCrashes:   ptr.To(int32(3)),
			Instructions: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "instr-cm"}, Key: "prompt.md"},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{WorkDir: "/workspace/sessions/instr-sess"},
	}
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&kubeadpv1alpha1.AgentSession{}).
		WithObjects(agent, secret, session, instrCM).
		Build()
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Client: cl, Scheme: scheme, Recorder: rec}
	nn := types.NamespacedName{Namespace: "default", Name: "instr-sess"}

	// First apply: no repo so no clone check; live apply succeeds and records the
	// rolled instructions selector.
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn}); err != nil {
		t.Fatalf("reconcile create failed: %v", err)
	}
	var got kubeadpv1alpha1.AgentSession
	if err := cl.Get(context.Background(), nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, SessionConditionApplied); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("expected Applied=True for initial instructions apply, got %+v", c)
	}

	// Change the instructions selector to another key. No orchestrator Deployment
	// has the updated instructions hash yet, so the change must surface RequiresPodRoll.
	got.Spec.Instructions.Key = "prompt2.md"
	if err := cl.Update(context.Background(), &got); err != nil {
		t.Fatalf("update session: %v", err)
	}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn})
	if err != nil {
		t.Fatalf("reconcile instructions change failed: %v", err)
	}
	if res.RequeueAfter != sessionMinBackoff {
		t.Fatalf("expected %v requeue while waiting for roll, got %v", sessionMinBackoff, res.RequeueAfter)
	}
	if err := cl.Get(context.Background(), nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, SessionConditionApplied); c == nil || c.Status != metav1.ConditionFalse || c.Reason != SessionReasonRequiresPodRoll {
		t.Fatalf("expected Applied=False RequiresPodRoll before deployment roll, got %+v", c)
	}

	// The Agent reconciler rolls the Deployment pod template with the updated
	// instructions hash; then live apply proceeds.
	desired, err := computeInstructionsHash(context.Background(), cl, agent, []kubeadpv1alpha1.AgentSession{got})
	if err != nil {
		t.Fatalf("computeInstructionsHash: %v", err)
	}
	if desired == "" {
		t.Fatalf("expected a non-empty instructions hash")
	}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: ServerDeploymentName(agent.Name), Namespace: "default"},
		Spec: appsv1.DeploymentSpec{
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
					InstructionsHashAnnotationKey: desired,
				}},
			},
		},
	}
	if err := cl.Create(context.Background(), dep); err != nil {
		t.Fatalf("create deployment: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn}); err != nil {
		t.Fatalf("reconcile after deployment roll failed: %v", err)
	}
	if err := cl.Get(context.Background(), nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, SessionConditionApplied); c == nil || c.Status != metav1.ConditionTrue || c.Reason != SessionReasonApplied {
		t.Fatalf("expected Applied=True after deployment rolled instructions, got %+v", c)
	}
}

func TestAgentSessionDeferstoWorkerReachableCondition(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	w, agent, secret := newTestSessionReconcileSetup(t, []string{kubeadp.FeatureSessionsApply, runSettingsFeature})
	defer w.Close()
	agent.Status.Conditions = []metav1.Condition{
		{
			Type:               kubeadpv1alpha1.ConditionTypeWorkerReachable,
			Status:             metav1.ConditionFalse,
			Reason:             kubeadpv1alpha1.ReasonWorkerUnreachable,
			LastTransitionTime: metav1.NewTime(time.Now().Add(-time.Minute)),
		},
	}

	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "gated", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"}},
	}
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&kubeadpv1alpha1.AgentSession{}).
		WithObjects(agent, secret, session).
		Build()
	r := &AgentSessionReconciler{Client: cl, Scheme: scheme}
	nn := types.NamespacedName{Namespace: "default", Name: "gated"}

	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: nn})
	if err != nil {
		t.Fatalf("reconcile error: %v", err)
	}
	if res.RequeueAfter != 10*time.Second {
		t.Fatalf("expected 10s requeue while worker unreachable, got %v", res.RequeueAfter)
	}
	var got kubeadpv1alpha1.AgentSession
	if err := cl.Get(context.Background(), nn, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	c := meta.FindStatusCondition(got.Status.Conditions, SessionConditionSupervised)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != kubeadpv1alpha1.ReasonWorkerUnreachable {
		t.Fatalf("expected Supervised=False WorkerUnreachable, got %+v", c)
	}
}

func TestEncodeDecodeSessionRollSpecRoundTrip(t *testing.T) {
	tests := []struct {
		name         string
		repo         *kubeadpv1alpha1.SessionRepo
		instructions *corev1.ConfigMapKeySelector
	}{
		{
			name:         "bare session",
			repo:         nil,
			instructions: nil,
		},
		{
			name:         "repo only",
			repo:         &kubeadpv1alpha1.SessionRepo{URL: "https://example.com/repo.git", Ref: "main"},
			instructions: nil,
		},
		{
			name: "values containing the legacy separator",
			repo: &kubeadpv1alpha1.SessionRepo{
				URL:       "https://example.com/repo|mirror.git",
				Ref:       "main",
				SecretRef: &kubeadpv1alpha1.GitSecretReference{Name: "git|cred"},
			},
			instructions: &corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "instr|cm"},
				Key:                  "session|md",
				Optional:             ptr.To(true),
			},
		},
		{
			name: "instructions optional false",
			repo: nil,
			instructions: &corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "cm"},
				Key:                  "k",
				Optional:             ptr.To(false),
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repoStr, instructionsStr := encodeSessionRollSpec(tc.repo, tc.instructions)
			gotRepo, gotInstructions := decodeSessionRollSpec(repoStr, instructionsStr)
			if !reflect.DeepEqual(gotRepo, tc.repo) {
				t.Errorf("repo round trip = %+v, want %+v", gotRepo, tc.repo)
			}
			if !reflect.DeepEqual(gotInstructions, tc.instructions) {
				t.Errorf("instructions round trip = %+v, want %+v", gotInstructions, tc.instructions)
			}
		})
	}
}

// TestDecodeSessionRollSpecLegacyForm pins the pre-JSON status strings written
// by older controllers: a controller update must not read them as a spec change
// and roll the orchestrator pod.
func TestDecodeSessionRollSpecLegacyForm(t *testing.T) {
	repo, instructions := decodeSessionRollSpec("https://example.com/repo.git|main|git-cred", "cm|key|1")
	wantRepo := &kubeadpv1alpha1.SessionRepo{
		URL:       "https://example.com/repo.git",
		Ref:       "main",
		SecretRef: &kubeadpv1alpha1.GitSecretReference{Name: "git-cred"},
	}
	wantInstructions := &corev1.ConfigMapKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "cm"},
		Key:                  "key",
		Optional:             ptr.To(true),
	}
	if !reflect.DeepEqual(repo, wantRepo) {
		t.Errorf("legacy repo = %+v, want %+v", repo, wantRepo)
	}
	if !reflect.DeepEqual(instructions, wantInstructions) {
		t.Errorf("legacy instructions = %+v, want %+v", instructions, wantInstructions)
	}

	repo, instructions = decodeSessionRollSpec("https://example.com/repo.git|main|", "cm|key|")
	wantRepo = &kubeadpv1alpha1.SessionRepo{URL: "https://example.com/repo.git", Ref: "main"}
	wantInstructions = &corev1.ConfigMapKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: "cm"},
		Key:                  "key",
		Optional:             ptr.To(false),
	}
	if !reflect.DeepEqual(repo, wantRepo) {
		t.Errorf("legacy repo without secret = %+v, want %+v", repo, wantRepo)
	}
	if !reflect.DeepEqual(instructions, wantInstructions) {
		t.Errorf("legacy instructions without flag = %+v, want %+v", instructions, wantInstructions)
	}
}

// failingStatusClient wraps a client and makes every status write fail, to prove
// that a failed status update is surfaced instead of dropped.
type failingStatusClient struct {
	client.Client
}

func (c *failingStatusClient) Status() client.SubResourceWriter {
	return failingStatusWriter{}
}

type failingStatusWriter struct{}

func (failingStatusWriter) Create(ctx context.Context, obj client.Object, subResource client.Object, opts ...client.SubResourceCreateOption) error {
	return errors.New("simulated status update failure")
}
func (failingStatusWriter) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	return errors.New("simulated status update failure")
}
func (failingStatusWriter) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
	return errors.New("simulated status update failure")
}
func (failingStatusWriter) Apply(ctx context.Context, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
	return errors.New("simulated status update failure")
}

func TestSessionLiveApplySurfacesStatusUpdateError(t *testing.T) {
	fw := fakeworker.New("tok")
	defer fw.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL()},
	}
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			Repo:     &kubeadpv1alpha1.SessionRepo{URL: "https://example.com/repo.git", Ref: "main"},
		},
	}

	base := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, session).WithStatusSubresource(&kubeadpv1alpha1.AgentSession{}).Build()
	cl := &failingStatusClient{Client: base}

	workerClient, err := kubeadp.New(fw.URL(), "tok")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}

	r := &AgentSessionReconciler{Client: cl, Scheme: scheme}
	_, _, handled, err := r.reconcileSessionLiveApply(context.Background(), session, agent, workerClient, "/workspace", nil)
	if !handled {
		t.Fatalf("expected handled=true, got false")
	}
	if err == nil || !strings.Contains(err.Error(), "simulated status update failure") {
		t.Fatalf("expected the status update error to be surfaced, got: %v", err)
	}
}
