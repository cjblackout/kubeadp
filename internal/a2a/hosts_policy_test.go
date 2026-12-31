// Copyright Contributors to the kubeadp project

package a2a

import "testing"

func TestRoleSelectorMatchesByPrincipalKind(t *testing.T) {
	both := []string{"jobs", "sessions"}
	jobOnBoth := Principal{Name: "j1", Namespace: "ns", Kind: PrincipalKindJob, Agent: "ag", Team: "t", Hosts: both}
	sessOnBoth := Principal{Name: "s1", Namespace: "ns", Kind: PrincipalKindSession, Agent: "ag", Team: "t", Hosts: both}
	agentBoth := Principal{Name: "ag", Namespace: "ns", Kind: PrincipalKindAgent, Agent: "ag", Team: "t", Hosts: both}

	t.Run("built-in team rule allows session and denies job on both-agent", func(t *testing.T) {
		teamRule := PolicyRule{
			Name:    "team-sessions-jobs-start",
			Effect:  EffectAllow,
			From:    &PrincipalSelector{Team: "t", PrincipalKind: "session"},
			To:      &PrincipalSelector{Team: "t", Role: "jobs"},
			Actions: []PolicyAction{ActionJobsStart},
		}
		if d := Decide([]PolicyRule{teamRule}, sessOnBoth, agentBoth, ActionJobsStart, RequestContext{}); !d.Allow {
			t.Fatalf("expected session to be allowed jobs:start, got %+v", d)
		}
		if d := Decide([]PolicyRule{teamRule}, jobOnBoth, agentBoth, ActionJobsStart, RequestContext{}); d.Allow {
			t.Fatalf("expected job on both-agent to be denied jobs:start, got %+v", d)
		}
	})

	t.Run("user policy role orchestrator does not match job on both-agent", func(t *testing.T) {
		userRule := PolicyRule{
			Name:    "orch-only",
			Effect:  EffectAllow,
			From:    &PrincipalSelector{Team: "t", Role: "orchestrator"},
			To:      &PrincipalSelector{Team: "t"},
			Actions: []PolicyAction{ActionJobsStart},
		}
		if d := Decide([]PolicyRule{userRule}, jobOnBoth, agentBoth, ActionJobsStart, RequestContext{}); d.Allow {
			t.Fatalf("expected role:orchestrator not to match job principal on both-agent, got %+v", d)
		}
		if d := Decide([]PolicyRule{userRule}, sessOnBoth, agentBoth, ActionJobsStart, RequestContext{}); !d.Allow {
			t.Fatalf("expected role:orchestrator to match session principal, got %+v", d)
		}
		if !userRule.From.Matches(agentBoth) {
			t.Fatal("expected role:orchestrator to match agent principal hosting sessions")
		}
	})
}
