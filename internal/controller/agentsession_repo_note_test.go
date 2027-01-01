// Copyright Contributors to the kubeadp project

package controller

import (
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

func TestApplySessionRepoNoteMovedAside(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "", "https://git.example/b.git")
	note := "moved-aside /workspace/sessions/s1.kept.20270101T000000-1 https://git.example/a.git"
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})

	cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionSupervised)
	if cond == nil || cond.Status != "True" || cond.Reason != SessionReasonRepoMovedAside {
		t.Fatalf("Supervised = %+v, want True/%s", cond, SessionReasonRepoMovedAside)
	}
	if !strings.Contains(cond.Message, "s1.kept.20270101T000000-1") || !strings.Contains(cond.Message, "a.git") {
		t.Fatalf("message %q does not name the kept folder and the old url", cond.Message)
	}
	ev, ok := <-rec.Events
	if !ok || !strings.Contains(ev, "RepoMovedAside") || !strings.Contains(ev, "s1.kept.20270101T000000-1") {
		t.Fatalf("event = %q", ev)
	}
	// A further mirror with the same note changes nothing and adds no event.
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})
	select {
	case ev := <-rec.Events:
		t.Fatalf("duplicate event: %q", ev)
	default:
	}
}

func TestApplySessionRepoNoteRefBlocked(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "feat", "https://git.example/a.git")
	note := "ref-blocked feat: uncommitted changes or untracked files | way out: commit or discard the changes, push or drop the commits, then reapply the repository (change spec.repo.ref to another value and back)"
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})

	cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionApplied)
	if cond == nil || cond.Status != "False" || cond.Reason != SessionReasonRefChangeBlocked {
		t.Fatalf("Applied = %+v, want False/%s", cond, SessionReasonRefChangeBlocked)
	}
	if !strings.Contains(cond.Message, "uncommitted changes or untracked files") || !strings.Contains(cond.Message, "way out:") {
		t.Fatalf("message %q does not name the reason and the way out", cond.Message)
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
// asks for; a note of an older ref must not keep the Applied condition false.
func TestApplySessionRepoNoteIgnoresOtherRef(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "main", "https://git.example/a.git")
	note := "ref-blocked feat: uncommitted changes or untracked files | way out: ..."
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})

	if cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionApplied); cond != nil {
		t.Fatalf("Applied = %+v, want none", cond)
	}
	select {
	case ev := <-rec.Events:
		t.Fatalf("unexpected event: %q", ev)
	default:
	}
}

// A blocked note without a repository in the spec (the repository was
// removed) must not keep the Applied condition false.
func TestApplySessionRepoNoteIgnoresRemovedRepo(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "feat", "https://git.example/a.git")
	session.Spec.Repo = nil
	note := "ref-blocked feat: uncommitted changes or untracked files | way out: ..."
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})

	if cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionApplied); cond != nil {
		t.Fatalf("Applied = %+v, want none", cond)
	}
}

// The note carries several facts separated by "; ": the moved-aside record
// and the ref outcome both reach the conditions.
func TestApplySessionRepoNoteCombined(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "feat", "https://git.example/b.git")
	note := "moved-aside /workspace/sessions/s1.kept.20270101T000000-1 https://git.example/a.git; ref-blocked feat: commits that no remote branch has | way out: push or drop the commits, then reapply the repository"
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})

	sup := meta.FindStatusCondition(session.Status.Conditions, SessionConditionSupervised)
	if sup == nil || sup.Status != "True" || sup.Reason != SessionReasonRepoMovedAside ||
		!strings.Contains(sup.Message, "s1.kept.20270101T000000-1") {
		t.Fatalf("Supervised = %+v", sup)
	}
	app := meta.FindStatusCondition(session.Status.Conditions, SessionConditionApplied)
	if app == nil || app.Status != "False" || app.Reason != SessionReasonRefChangeBlocked ||
		!strings.Contains(app.Message, "commits that no remote branch has") {
		t.Fatalf("Applied = %+v", app)
	}
}

func TestApplySessionRepoNoteNilAndApplied(t *testing.T) {
	rec := events.NewFakeRecorder(10)
	r := &AgentSessionReconciler{Recorder: rec}
	session := repoNoteSession(t, "feat", "https://git.example/a.git")

	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running"})
	if len(session.Status.Conditions) != 0 {
		t.Fatalf("conditions = %+v, want none", session.Status.Conditions)
	}

	// An applied ref change needs no condition of its own.
	note := "ref-applied feat"
	r.applySessionRepoNote(session, &kubeadp.Session{Name: "s1", Status: "running", RepoNote: &note})
	if len(session.Status.Conditions) != 0 {
		t.Fatalf("conditions = %+v, want none", session.Status.Conditions)
	}
	select {
	case ev := <-rec.Events:
		t.Fatalf("unexpected event: %q", ev)
	default:
	}
}
