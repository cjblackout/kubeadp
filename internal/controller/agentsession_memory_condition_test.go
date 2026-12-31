// Copyright Contributors to the kubeadp project

package controller

import (
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func memoryConditionObjects(name string) (*kubeadpv1alpha1.AgentSession, *kubeadpv1alpha1.Agent) {
	session := &kubeadpv1alpha1.AgentSession{}
	session.Name, session.Namespace = name, "memory-ns"
	agent := &kubeadpv1alpha1.Agent{}
	agent.Name, agent.Namespace = "agent-a", "memory-ns"
	return session, agent
}

func TestSessionMemoryConditionFollowsTheObservedSaves(t *testing.T) {
	now := time.Now().UTC().Format(time.RFC3339)
	old := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	const url = "http://hindsight:8888"
	for name, tc := range map[string]struct {
		off        bool
		address    string
		saved, err string
		want       string
		field      bool
	}{
		"off":                             {off: true, err: "refused", want: "True/NotEnabled"},
		"address, nothing saved yet":      {address: url, want: "True/Configured"},
		"address, saves fail":             {address: url, saved: old, err: "refused", want: "False/SavesFailing"},
		"address, one failure":            {address: url, saved: now, err: "refused", want: "True/Configured"},
		"no address, nothing saved yet":   {want: "Unknown/AddressMissing", field: true},
		"no address, built-in one works":  {saved: old, want: "True/Configured"},
		"no address, built-in one fails":  {err: "refused", want: "False/AddressMissing", field: true},
		"no address, built-in one failed": {saved: old, err: "refused", want: "False/AddressMissing", field: true},
	} {
		t.Run(name, func(t *testing.T) {
			session, agent := memoryConditionObjects("states")
			session.Status.HindsightMemory = &kubeadpv1alpha1.HindsightMemoryStatus{LastSuccessfulSave: tc.saved, LastError: tc.err}
			setSessionMemoryCondition(logr.Discard(), session, agent, SessionHindsightResolved{TurnSync: !tc.off, Address: tc.address})
			cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionMemory)
			if cond == nil || string(cond.Status)+"/"+cond.Reason != tc.want {
				t.Fatalf("condition = %+v, want %s", cond, tc.want)
			}
			if got := strings.Contains(cond.Message, "spec.worker.hindsight.url of Agent agent-a"); got != tc.field {
				t.Fatalf("message names the field = %v, want %v: %q", got, tc.field, cond.Message)
			}
		})
	}
}

func TestSessionMemoryFailureIsLoggedOnceUntilItEnds(t *testing.T) {
	var lines []string
	logger := funcr.New(func(_, args string) { lines = append(lines, args) }, funcr.Options{})
	session, agent := memoryConditionObjects("warn-once")
	resolved := SessionHindsightResolved{TurnSync: true}

	session.Status.HindsightMemory = &kubeadpv1alpha1.HindsightMemoryStatus{LastError: "connection refused"}
	for range 3 {
		setSessionMemoryCondition(logger, session, agent, resolved)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "connection refused") {
		t.Fatalf("three failures must give one line with the cause: %q", lines)
	}

	session.Status.HindsightMemory = &kubeadpv1alpha1.HindsightMemoryStatus{LastSuccessfulSave: time.Now().UTC().Format(time.RFC3339)}
	setSessionMemoryCondition(logger, session, agent, resolved)
	if cond := meta.FindStatusCondition(session.Status.Conditions, SessionConditionMemory); cond.Status != metav1.ConditionTrue {
		t.Fatalf("condition = %+v, want True after a save", cond)
	}
}
