// Copyright Contributors to the kubeadp project

package a2a

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func teamAlphaAgent(name string) kubeadpv1alpha1.Agent {
	return kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "alpha"},
		},
	}
}

func teamAlphaTeam(disabled bool) kubeadpv1alpha1.Team {
	enabled := !disabled
	return kubeadpv1alpha1.Team{
		ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"},
		Spec: kubeadpv1alpha1.TeamSpec{
			A2A: &kubeadpv1alpha1.TeamA2ASpec{Enabled: &enabled},
		},
	}
}

// teamAllowPolicy returns an A2APolicy that would allow all messaging actions
// between members of team alpha (used to prove the disabled-team deny rule wins
// over a broad allow rule).
func teamAllowPolicy() kubeadpv1alpha1.A2APolicy {
	return kubeadpv1alpha1.A2APolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "allow-alpha", Namespace: "default"},
		Spec: kubeadpv1alpha1.A2APolicySpec{
			Rules: []kubeadpv1alpha1.A2APolicyRule{
				{
					Name:   "allow-alpha-mesh",
					Effect: kubeadpv1alpha1.A2APolicyEffectAllow,
					From:   &kubeadpv1alpha1.A2APrincipalSelector{Team: "alpha"},
					To:     &kubeadpv1alpha1.A2APrincipalSelector{Team: "alpha"},
				},
			},
		},
	}
}

func compileTeamBundle(t *testing.T, team kubeadpv1alpha1.Team, policies []kubeadpv1alpha1.A2APolicy) *PolicyBundle {
	t.Helper()
	bundle, problems := CompileBundle(
		[]kubeadpv1alpha1.Agent{teamAlphaAgent("a1"), teamAlphaAgent("a2")},
		nil,
		nil,
		[]kubeadpv1alpha1.Team{team},
		policies,
		BundleCompileOptions{IssuedAt: time.Unix(1700000000, 0)},
	)
	if len(problems) > 0 {
		t.Fatalf("unexpected compile problems: %v", problems)
	}
	return bundle
}

func TestTeamDisabled_BlocksMessagingActionsPerRule(t *testing.T) {
	disabled := true
	bundle := compileTeamBundle(t, teamAlphaTeam(disabled), nil)

	p1 := bundle.Principals["system:serviceaccount:default:"+AgentSAName("a1")]
	p2 := bundle.Principals["system:serviceaccount:default:"+AgentSAName("a2")]

	actions := []PolicyAction{ActionSend, ActionInterrupt, ActionReply, ActionReadTask, ActionList}
	for _, action := range actions {
		dec := Decide(bundle.Rules, p1, p2, action, RequestContext{})
		if dec.Allow {
			t.Errorf("action %q: expected deny when a2a disabled, got allow", action)
		}
		if dec.DenyingRule != "team-disabled/default/alpha" {
			t.Errorf("action %q: expected DenyingRule team-disabled/default/alpha, got %q", action, dec.DenyingRule)
		}
	}
}

func TestTeamDisabled_DenyWinsOverCustomAllow_AndSwitchBack(t *testing.T) {
	// With a2a disabled, even a broad custom allow rule for the same team must
	// not let members communicate: the deny rule wins.
	disabled := true
	bundle := compileTeamBundle(t, teamAlphaTeam(disabled), []kubeadpv1alpha1.A2APolicy{teamAllowPolicy()})

	p1 := bundle.Principals["system:serviceaccount:default:"+AgentSAName("a1")]
	p2 := bundle.Principals["system:serviceaccount:default:"+AgentSAName("a2")]

	dec := Decide(bundle.Rules, p1, p2, ActionSend, RequestContext{})
	if dec.Allow {
		t.Fatalf("expected deny even with a custom allow rule when a2a disabled, got allow")
	}
	if dec.DenyingRule != "team-disabled/default/alpha" {
		t.Fatalf("expected DenyingRule team-disabled/default/alpha, got %q", dec.DenyingRule)
	}
	if dec.AllowingRule == "" {
		t.Fatalf("expected the custom allow rule to have matched (so deny-wins is proven), got no allowing rule")
	}

	// Switching the Team back on removes the deny rule; the same custom allow
	// rule now permits communication. Recompilation is what happens on the next
	// bundle refresh, so the change takes effect without a restart.
	enabled := false
	bundle2 := compileTeamBundle(t, teamAlphaTeam(enabled), []kubeadpv1alpha1.A2APolicy{teamAllowPolicy()})
	q1 := bundle2.Principals["system:serviceaccount:default:"+AgentSAName("a1")]
	q2 := bundle2.Principals["system:serviceaccount:default:"+AgentSAName("a2")]

	dec2 := Decide(bundle2.Rules, q1, q2, ActionSend, RequestContext{})
	if !dec2.Allow {
		t.Fatalf("expected allow after switching a2a back on, got deny (matchedRule=%q)", dec2.MatchedRule)
	}
	if dec2.MatchedRule != "default/allow-alpha/allow-alpha-mesh" {
		t.Fatalf("expected the custom allow rule to decide after re-enabling, got %q", dec2.MatchedRule)
	}
}

func TestTeamA2ABooleanValues(t *testing.T) {
	// nil and true both mean enabled (no deny rule; default-deny unless an
	// allow rule matches); false means disabled (deny rule present).
	cases := []struct {
		name     string
		enabled  *bool
		wantDeny bool
	}{
		{name: "nil means enabled", enabled: nil, wantDeny: false},
		{name: "true means enabled", enabled: boolPtr(true), wantDeny: false},
		{name: "false means disabled", enabled: boolPtr(false), wantDeny: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			team := teamAlphaTeam(false)
			team.Spec.A2A.Enabled = tc.enabled
			bundle := compileTeamBundle(t, team, []kubeadpv1alpha1.A2APolicy{teamAllowPolicy()})

			var denyRule bool
			for _, r := range bundle.Rules {
				if r.Name == "team-disabled/default/alpha" {
					denyRule = true
				}
			}
			if denyRule != tc.wantDeny {
				t.Errorf("disabled-team deny rule present = %v, want %v", denyRule, tc.wantDeny)
			}

			p1 := bundle.Principals["system:serviceaccount:default:"+AgentSAName("a1")]
			p2 := bundle.Principals["system:serviceaccount:default:"+AgentSAName("a2")]
			dec := Decide(bundle.Rules, p1, p2, ActionSend, RequestContext{})
			if tc.wantDeny && dec.Allow {
				t.Errorf("expected send to be denied, got allow")
			}
			if !tc.wantDeny && !dec.Allow {
				t.Errorf("expected send to be allowed, got deny (matchedRule=%q)", dec.MatchedRule)
			}
		})
	}
}

// A Team of the same name in another namespace is not affected.
func TestTeamDisabled_OnlyInItsNamespace(t *testing.T) {
	bundle := compileTeamBundle(t, teamAlphaTeam(true), []kubeadpv1alpha1.A2APolicy{teamAllowPolicy()})
	from := Principal{Name: "x", Namespace: "other", Kind: PrincipalKindAgent, Agent: "x", Team: "alpha"}
	to := Principal{Name: "y", Namespace: "other", Kind: PrincipalKindAgent, Agent: "y", Team: "alpha"}
	if dec := Decide(bundle.Rules, from, to, ActionSend, RequestContext{}); !dec.Allow {
		t.Fatalf("a disabled Team must not affect a Team of another namespace, denied by %q", dec.DenyingRule)
	}
}

func boolPtr(b bool) *bool { return &b }
