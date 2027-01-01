// Copyright Contributors to the kubeadp project

package controller

import (
	"reflect"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

func repoNoteSession(t *testing.T, ref, url string) *kubeadpv1alpha1.AgentSession {
	t.Helper()
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Generation: 1},
	}
	session.Spec.Repo = &kubeadpv1alpha1.SessionRepo{URL: url, Ref: ref}
	return session
}

func repoNoteCondition(t *testing.T, session *kubeadpv1alpha1.AgentSession) *metav1.Condition {
	t.Helper()
	cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionRepositoryInSync)
	if cond == nil {
		t.Fatalf("no %s condition in %+v", SessionConditionRepositoryInSync, session.Status.Conditions)
	}
	return cond
}

// Two reconciles in a row with the same note give one event and no status
// write, and the real reason of the Supervised condition is not hidden.
func TestApplySessionRepoNoteStableAcrossReconciles(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "", "https://git.example/b.git")
	note := "moved-aside /workspace/sessions/s1.kept.20270101T000000-1 https://git.example/a.git"
	wSession := &kubeadp.Session{Name: "s1", Status: "restarting", RepoNote: &note}

	r.mirrorSessionStatus(session, wSession)
	cond := repoNoteCondition(t, session)
	if cond.Status != metav1.ConditionTrue || cond.Reason != SessionReasonRepoMovedAside {
		t.Fatalf("condition = %+v, want True/%s", cond, SessionReasonRepoMovedAside)
	}
	if !strings.Contains(cond.Message, "s1.kept.20270101T000000-1") {
		t.Fatalf("message %q does not name the kept folder", cond.Message)
	}
	if sup := meta.FindStatusCondition(session.Status.Conditions, SessionConditionSupervised); sup == nil ||
		sup.Status != metav1.ConditionTrue || sup.Reason != "Restarting" {
		t.Fatalf("Supervised = %+v, want True/Restarting (the note must not hide it)", sup)
	}
	ev, ok := <-rec.Events
	if !ok || !strings.Contains(ev, "MovedAside") || !strings.Contains(ev, "s1.kept.20270101T000000-1") {
		t.Fatalf("event = %q", ev)
	}
	for len(rec.Events) > 0 {
		t.Fatalf("extra event: %q", <-rec.Events)
	}

	// The second reconcile writes nothing and adds no event.
	first := session.Status.DeepCopy()
	r.mirrorSessionStatus(session, wSession)
	if !reflect.DeepEqual(first.Conditions, session.Status.Conditions) {
		t.Fatalf("a second reconcile changed the conditions:\n%+v\nvs\n%+v", first.Conditions, session.Status.Conditions)
	}
	select {
	case ev := <-rec.Events:
		t.Fatalf("duplicate event: %q", ev)
	default:
	}
}

// A blocked ref change keeps the condition false with the reason and the way
// out, and one warning event; the Applied condition is left alone.
func TestApplySessionRepoNoteRefBlocked(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "feat", "https://git.example/a.git")
	meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
		Type: SessionConditionApplied, Status: metav1.ConditionTrue, Reason: SessionReasonApplied,
		ObservedGeneration: 1,
	})
	note := "ref-blocked feat: uncommitted changes or untracked files | way out: commit or discard the changes, push or drop the commits, then reapply the repository (change spec.repo.ref to another value and back)"

	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})

	cond := repoNoteCondition(t, session)
	if cond.Status != metav1.ConditionFalse || cond.Reason != SessionReasonRefChangeBlocked {
		t.Fatalf("condition = %+v, want False/%s", cond, SessionReasonRefChangeBlocked)
	}
	if !strings.Contains(cond.Message, "uncommitted changes or untracked files") || !strings.Contains(cond.Message, "way out:") {
		t.Fatalf("message %q does not name the reason and the way out", cond.Message)
	}
	if app := meta.FindStatusCondition(session.Status.Conditions, SessionConditionApplied); app == nil ||
		app.Status != metav1.ConditionTrue || app.Reason != SessionReasonApplied {
		t.Fatalf("Applied = %+v, want untouched (True/%s)", app, SessionReasonApplied)
	}
	ev, ok := <-rec.Events
	if !ok || !strings.Contains(ev, "RefChangeBlocked") {
		t.Fatalf("event = %q", ev)
	}
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})
	select {
	case ev := <-rec.Events:
		t.Fatalf("duplicate event: %q", ev)
	default:
	}
}

// A blocked note only counts while it refers to the ref the session still
// asks for; a note of an older ref leaves the condition in sync.
func TestApplySessionRepoNoteIgnoresOtherRef(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "main", "https://git.example/a.git")
	note := "ref-blocked feat: uncommitted changes or untracked files | way out: ..."
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})

	cond := repoNoteCondition(t, session)
	if cond.Status != metav1.ConditionTrue || cond.Reason != SessionReasonRepoInSync {
		t.Fatalf("condition = %+v, want True/%s", cond, SessionReasonRepoInSync)
	}
	select {
	case ev := <-rec.Events:
		t.Fatalf("unexpected event: %q", ev)
	default:
	}
}

// A note without a repository in the spec (the repository was removed)
// removes the condition.
func TestApplySessionRepoNoteIgnoresRemovedRepo(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "feat", "https://git.example/a.git")
	session.Spec.Repo = nil
	note := "ref-blocked feat: uncommitted changes or untracked files | way out: ..."
	meta.SetStatusCondition(&session.Status.Conditions, metav1.Condition{
		Type: SessionConditionRepositoryInSync, Status: metav1.ConditionFalse, Reason: SessionReasonRefChangeBlocked,
		ObservedGeneration: 1,
	})

	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})

	if cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionRepositoryInSync); cond != nil {
		t.Fatalf("condition = %+v, want none", cond)
	}
}

// The note carries several facts separated by "; ": a blocked ref change
// wins over the moved-aside record; an applied ref change leaves the
// moved-aside record standing.
func TestApplySessionRepoNoteCombined(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "feat", "https://git.example/b.git")
	note := "moved-aside /workspace/sessions/s1.kept.20270101T000000-1 https://git.example/a.git; ref-blocked feat: commits that no remote branch has | way out: push or drop the commits, then reapply the repository"
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})

	cond := repoNoteCondition(t, session)
	if cond.Status != metav1.ConditionFalse || cond.Reason != SessionReasonRefChangeBlocked ||
		!strings.Contains(cond.Message, "commits that no remote branch has") {
		t.Fatalf("condition = %+v", cond)
	}

	note = "moved-aside /workspace/sessions/s1.kept.20270101T000000-1 https://git.example/a.git; ref-applied feat"
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})
	cond = repoNoteCondition(t, session)
	if cond.Status != metav1.ConditionTrue || cond.Reason != SessionReasonRepoMovedAside ||
		!strings.Contains(cond.Message, "s1.kept.20270101T000000-1") {
		t.Fatalf("condition = %+v, want True/%s naming the kept folder", cond, SessionReasonRepoMovedAside)
	}
}

// A session in step with its repository reports True/InSync: without a note
// and after an applied ref change. No event is raised.
func TestApplySessionRepoNoteInSync(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "feat", "https://git.example/a.git")

	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running"})
	cond := repoNoteCondition(t, session)
	if cond.Status != metav1.ConditionTrue || cond.Reason != SessionReasonRepoInSync {
		t.Fatalf("condition = %+v, want True/%s", cond, SessionReasonRepoInSync)
	}

	note := "ref-applied feat"
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})
	cond = repoNoteCondition(t, session)
	if cond.Status != metav1.ConditionTrue || cond.Reason != SessionReasonRepoInSync {
		t.Fatalf("condition = %+v, want True/%s", cond, SessionReasonRepoInSync)
	}
	for len(rec.Events) > 0 {
		t.Fatalf("unexpected event: %q", <-rec.Events)
	}
}
