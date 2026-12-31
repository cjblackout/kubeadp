// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

func TestMirrorSessionStatusRemoteControl(t *testing.T) {
	r := AgentSessionReconciler{}

	newSession := func() *kubeadpv1alpha1.AgentSession {
		s := &kubeadpv1alpha1.AgentSession{}
		s.Name = "rc"
		// The static state the controller sets before the mirror runs.
		s.Status.RemoteControl = &kubeadpv1alpha1.AgentSessionRemoteControlStatus{
			State: kubeadpv1alpha1.RemoteControlStatePending,
		}
		return s
	}

	// The program reports it: the operator copies state, name and URL.
	s := newSession()
	r.mirrorSessionStatus(s, &kubeadp.Session{
		Name:   "rc",
		Status: "running",
		RemoteControl: &kubeadp.SessionRemoteControlStatus{
			State: "On",
			Name:  &[]string{"my-host"}[0],
			URL:   &[]string{"https://antigravity.google.com/r/abc12"}[0],
		},
	})
	got := s.Status.RemoteControl
	if got == nil || got.State != "On" || got.Name != "my-host" || got.URL != "https://antigravity.google.com/r/abc12" {
		t.Fatalf("want On with name and URL, got %+v", got)
	}

	// An older program does not report it: the Pending state stays, with a
	// message that the program does not report it, and no name or URL.
	s = newSession()
	r.mirrorSessionStatus(s, &kubeadp.Session{Name: "rc", Status: "running"})
	got = s.Status.RemoteControl
	if got == nil || got.State != kubeadpv1alpha1.RemoteControlStatePending || got.Message == "" {
		t.Fatalf("want Pending with a message, got %+v", got)
	}
	if got.Name != "" || got.URL != "" {
		t.Fatalf("name and url must stay empty, got %+v", got)
	}

	// Off and NotSupported are decided by the operator and are never touched
	// by the mirror.
	for _, state := range []string{
		kubeadpv1alpha1.RemoteControlStateOff,
		kubeadpv1alpha1.RemoteControlStateNotSupported,
	} {
		s = newSession()
		s.Status.RemoteControl.State = state
		r.mirrorSessionStatus(s, &kubeadp.Session{Name: "rc", Status: "running"})
		if s.Status.RemoteControl.State != state || s.Status.RemoteControl.Message != "" {
			t.Fatalf("%s must stay untouched, got %+v", state, s.Status.RemoteControl)
		}
	}
}

func TestMirrorSessionStatusNamesTheMissingSignIn(t *testing.T) {
	r := &AgentSessionReconciler{}
	for _, tc := range []struct{ status, health, want string }{
		{"starting", "not-logged-in", "The session starts when the engine is signed in on the Agent"},
		{"starting", "", "Session status mirrored: starting"},
		{"running", "ok", "Session status mirrored: running"},
	} {
		s := &kubeadpv1alpha1.AgentSession{}
		r.mirrorSessionStatus(s, &kubeadp.Session{Name: "s", Status: tc.status, LastHealthResult: tc.health})
		cond := meta.FindStatusCondition(s.Status.Conditions, SessionConditionSupervised)
		if cond == nil || cond.Message != tc.want {
			t.Errorf("%s/%s: Supervised = %+v, want %q", tc.status, tc.health, cond, tc.want)
		}
		signedOut := meta.FindStatusCondition(s.Status.Conditions, SessionConditionEngineSignedOut)
		if tc.health == sessionHealthNotSignedIn {
			if signedOut == nil || signedOut.Status != "True" || signedOut.Reason != "NotSignedIn" {
				t.Errorf("%s/%s: EngineSignedOut = %+v, want True/NotSignedIn", tc.status, tc.health, signedOut)
			}
		} else if signedOut != nil {
			t.Errorf("%s/%s: EngineSignedOut must be removed, got %+v", tc.status, tc.health, signedOut)
		}
	}

	// Running session that becomes signed out sets EngineSignedOut and clears it once signed in.
	s := &kubeadpv1alpha1.AgentSession{}
	r.mirrorSessionStatus(s, &kubeadp.Session{Name: "s", Status: "running", LastHealthResult: sessionHealthNotSignedIn})
	if c := meta.FindStatusCondition(s.Status.Conditions, SessionConditionEngineSignedOut); c == nil || c.Status != "True" || c.Reason != "NotSignedIn" {
		t.Fatalf("running/not-logged-in: EngineSignedOut = %+v, want True/NotSignedIn", c)
	}
	r.mirrorSessionStatus(s, &kubeadp.Session{Name: "s", Status: "running", LastHealthResult: "ok"})
	if c := meta.FindStatusCondition(s.Status.Conditions, SessionConditionEngineSignedOut); c != nil {
		t.Fatalf("running/ok: EngineSignedOut must be cleared, got %+v", c)
	}
}
