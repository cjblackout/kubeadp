// Copyright Contributors to the kubeadp project

package controller

import (
	"reflect"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kvalidation "k8s.io/apimachinery/pkg/util/validation"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
)

func displayTestSession(displayName string) *kubeadpv1alpha1.AgentSession {
	return &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "session-a", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef:    kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			DisplayName: displayName,
		},
	}
}

// TestSessionConfigHashIgnoresDisplayName verifies that the display name is a
// human label only: changing it must not change the supervisor entry hash,
// which would make the controller re-apply the session on the daemon.
func TestSessionConfigHashIgnoresDisplayName(t *testing.T) {
	agent := orchestratorEngineTestAgent(false)
	withHindsight := SessionConfigHashWithHindsight(agent, displayTestSession(""), "/workspace", SessionHindsightResolved{})
	plain := SessionConfigHash(agent, displayTestSession(""), "/workspace")

	if got := SessionConfigHashWithHindsight(agent, displayTestSession("Fix login bug"), "/workspace", SessionHindsightResolved{}); got != withHindsight {
		t.Fatalf("SessionConfigHashWithHindsight changed with the display name: %q vs %q", got, withHindsight)
	}
	if got := SessionConfigHash(agent, displayTestSession("Fix login bug"), "/workspace"); got != plain {
		t.Fatalf("SessionConfigHash changed with the display name: %q vs %q", got, plain)
	}

	// Sanity check: the hashes must still depend on the object name.
	sess := displayTestSession("")
	sess.Name = "session-b"
	if SessionConfigHashWithHindsight(agent, sess, "/workspace", SessionHindsightResolved{}) == withHindsight {
		t.Fatal("SessionConfigHashWithHindsight no longer depends on the session name")
	}
}

// TestApplyOrchestratorPodTemplateIgnoresDisplayName verifies that a display
// name change does not alter the orchestrator pod template, which would roll
// the pod (bare session workdir, repo-clone init container and config hash
// annotation included).
func TestApplyOrchestratorPodTemplateIgnoresDisplayName(t *testing.T) {
	agent := orchestratorEngineTestAgent(false)
	repo := &kubeadpv1alpha1.SessionRepo{URL: "https://git.example.com/repo.git", Ref: "main"}
	sessions := []kubeadpv1alpha1.AgentSession{
		*displayTestSession(""),
		{
			ObjectMeta: metav1.ObjectMeta{Name: "session-b", Namespace: "default"},
			Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"}, Repo: repo},
		},
	}
	sessionsDisplayed := make([]kubeadpv1alpha1.AgentSession, len(sessions))
	copy(sessionsDisplayed, sessions)
	sessionsDisplayed[0].Spec.DisplayName = "Fix login bug"
	sessionsDisplayed[1].Spec.DisplayName = "Repo session"

	dep := orchestratorEngineTestDeployment()
	applyOrchestrator(dep, agent, agentConfig{}, sessions, "hash", "")
	before := dep.Spec.Template

	depDisplayed := orchestratorEngineTestDeployment()
	applyOrchestrator(depDisplayed, agent, agentConfig{}, sessionsDisplayed, "hash", "")
	if !reflect.DeepEqual(before, depDisplayed.Spec.Template) {
		t.Fatalf("orchestrator pod template changed with the display names:\nwithout: %+v\nwith: %+v", before, depDisplayed.Spec.Template)
	}

	// Sanity check: the template must still depend on the session set itself.
	depNoSessions := orchestratorEngineTestDeployment()
	applyOrchestrator(depNoSessions, agent, agentConfig{}, nil, "hash", "")
	if reflect.DeepEqual(before, depNoSessions.Spec.Template) {
		t.Fatal("orchestrator pod template does not depend on the sessions")
	}
}

// TestApplyOrchestratorIgnoresSessionWithoutFolder verifies that a session
// whose folder is not decided yet leaves the pod template alone: deciding it
// would restart the pod of a new Agent.
func TestApplyOrchestratorIgnoresSessionWithoutFolder(t *testing.T) {
	agent := orchestratorEngineTestAgent(false)
	template := func(sessions ...kubeadpv1alpha1.AgentSession) any {
		dep := orchestratorEngineTestDeployment()
		applyOrchestrator(dep, agent, agentConfig{}, sessions, "hash", "")
		return dep.Spec.Template
	}
	waiting := *displayTestSession("")
	if !reflect.DeepEqual(template(), template(waiting)) {
		t.Fatal("a session without a folder changed the pod template")
	}
	waiting.Status.WorkDir = "/workspace/sessions/session-a"
	if reflect.DeepEqual(template(), template(waiting)) {
		t.Fatal("a session with a folder is missing in the pod template")
	}
}

// TestLongSessionNamesDeriveValidObjects: a session or job whose object name is
// already 63 characters must not produce an invalid name in any derived object
// (the A2A service account and its bound secret, the repo-clone init container).
func TestLongSessionNamesDeriveValidObjects(t *testing.T) {
	long := strings.Repeat("a", 63)
	derived := map[string]string{
		"session-clone init container": sessionCloneInitName(long),
		"session service account":      a2a.SessionSAName(long),
		"job service account":          a2a.JobSAName(long),
	}
	for what, name := range derived {
		if errs := kvalidation.IsDNS1123Label(name); len(errs) != 0 {
			t.Fatalf("%s derived from a 63-char name is not a valid DNS label (%q): %v", what, name, errs)
		}
	}
}
