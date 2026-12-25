// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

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
