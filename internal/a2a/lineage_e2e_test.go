// Copyright Contributors to the kubeadp project

package a2a

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestReconcileLineagePolicy_ValidatesRuleNames(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).Build()

	owner := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "root-sess",
			Namespace: "default",
			UID:       "root-session-uid",
		},
	}

	if err := ReconcileLineagePolicy(context.Background(), c, scheme, owner, string(owner.UID)); err != nil {
		t.Fatalf("ReconcileLineagePolicy: %v", err)
	}

	var pol kubeadpv1alpha1.A2APolicy
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "lineage-root-session-uid"}, &pol); err != nil {
		t.Fatalf("Get A2APolicy: %v", err)
	}
	if len(pol.Spec.Rules) != 2 {
		t.Fatalf("expected 2 rules, got %d", len(pol.Spec.Rules))
	}
	for i, r := range pol.Spec.Rules {
		if r.Name == "" {
			t.Fatalf("rule[%d].Name is empty (CRD requires MinLength=1)", i)
		}
	}
}

func TestLineageEndToEnd_SessionChildAndUnrelated(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).Build()

	orch := kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:               kubeadpv1alpha1.AgentRoleOrchestrator,
			ServiceAccountName: "sa-orch",
			TeamRef:            &kubeadpv1alpha1.TeamReference{Name: "alpha"},
		},
	}
	worker := kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:               kubeadpv1alpha1.AgentRoleWorker,
			ServiceAccountName: "sa-worker",
			TeamRef:            &kubeadpv1alpha1.TeamReference{Name: "beta"},
		},
	}

	rootSess := kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "root-sess",
			Namespace: "default",
			UID:       "root-session-uid",
			Labels:    map[string]string{LabelLineage: "root-session-uid"},
		},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
		},
	}
	childJob := kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "child-job",
			Namespace: "default",
			UID:       "child-job-uid",
			Labels:    map[string]string{LabelLineage: "root-session-uid"},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker"},
		},
	}
	unrelatedJob := kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "other-job",
			Namespace: "default",
			UID:       "other-job-uid",
			Labels:    map[string]string{LabelLineage: "other-job-uid"},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker"},
		},
	}

	if err := ReconcileLineagePolicy(context.Background(), c, scheme, &rootSess, string(rootSess.UID)); err != nil {
		t.Fatalf("ReconcileLineagePolicy: %v", err)
	}
	var pol kubeadpv1alpha1.A2APolicy
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "lineage-root-session-uid"}, &pol); err != nil {
		t.Fatalf("Get A2APolicy: %v", err)
	}

	bundle, problems := CompileBundle(
		[]kubeadpv1alpha1.Agent{orch, worker},
		[]kubeadpv1alpha1.AgentSession{rootSess},
		[]kubeadpv1alpha1.Job{childJob, unrelatedJob},
		[]kubeadpv1alpha1.Team{
			{ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"}},
			{ObjectMeta: metav1.ObjectMeta{Name: "beta", Namespace: "default"}},
		},
		[]kubeadpv1alpha1.A2APolicy{pol},
		BundleCompileOptions{IssuedAt: time.Unix(1700000000, 0)},
	)
	if len(problems) > 0 {
		t.Fatalf("unexpected compile problems: %v", problems)
	}

	sessPrincipal, ok := bundle.Principals["system:serviceaccount:default:kubeadp-session-root-sess"]
	if !ok {
		t.Fatalf("missing session principal in bundle")
	}
	childPrincipal, ok := bundle.Principals["system:serviceaccount:default:kubeadp-job-child-job"]
	if !ok {
		t.Fatalf("missing child job principal in bundle")
	}
	otherPrincipal, ok := bundle.Principals["system:serviceaccount:default:kubeadp-job-other-job"]
	if !ok {
		t.Fatalf("missing unrelated job principal in bundle")
	}

	reqCtx := RequestContext{}
	if dec := Decide(bundle.Rules, sessPrincipal, childPrincipal, PolicyAction("send"), reqCtx); !dec.Allow {
		t.Fatalf("expected root-sess -> child-job send to be allowed, got denied (matchedRule=%q)", dec.MatchedRule)
	}
	if dec := Decide(bundle.Rules, childPrincipal, sessPrincipal, PolicyAction("send"), reqCtx); !dec.Allow {
		t.Fatalf("expected child-job -> root-sess send to be allowed, got denied (matchedRule=%q)", dec.MatchedRule)
	}
	if dec := Decide(bundle.Rules, sessPrincipal, childPrincipal, PolicyAction("jobs:control"), reqCtx); !dec.Allow {
		t.Fatalf("expected root-sess -> child-job jobs:control to be allowed, got denied (matchedRule=%q)", dec.MatchedRule)
	}
	if dec := Decide(bundle.Rules, childPrincipal, sessPrincipal, PolicyAction("jobs:control"), reqCtx); dec.Allow {
		t.Fatalf("expected child-job -> root-sess jobs:control to be denied (matchedRule=%q)", dec.MatchedRule)
	}
	if dec := Decide(bundle.Rules, otherPrincipal, childPrincipal, PolicyAction("send"), reqCtx); dec.Allow {
		t.Fatalf("expected unrelated other-job -> child-job send to be denied (matchedRule=%q)", dec.MatchedRule)
	}
}

func TestDefaultDeny_NoPolicies(t *testing.T) {
	a1 := kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:               kubeadpv1alpha1.AgentRoleWorker,
			ServiceAccountName: "sa-a1",
			TeamRef:            &kubeadpv1alpha1.TeamReference{Name: "alpha"},
		},
	}
	a2 := kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a2", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:               kubeadpv1alpha1.AgentRoleWorker,
			ServiceAccountName: "sa-a2",
			TeamRef:            &kubeadpv1alpha1.TeamReference{Name: "alpha"},
		},
	}

	bundle, problems := CompileBundle(
		[]kubeadpv1alpha1.Agent{a1, a2},
		nil,
		nil,
		[]kubeadpv1alpha1.Team{{ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"}}},
		nil,
		BundleCompileOptions{IssuedAt: time.Unix(1700000000, 0)},
	)
	if len(problems) > 0 {
		t.Fatalf("unexpected compile problems: %v", problems)
	}
	p1 := bundle.Principals["system:serviceaccount:default:sa-a1"]
	p2 := bundle.Principals["system:serviceaccount:default:sa-a2"]
	if dec := Decide(bundle.Rules, p1, p2, PolicyAction("send"), RequestContext{}); dec.Allow {
		t.Fatalf("expected default-deny with no policies, got allow (matchedRule=%q)", dec.MatchedRule)
	}
}

func TestTeamPolicy_A2ADisabled_DeniesSameTeamSend(t *testing.T) {
	orch := kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:               kubeadpv1alpha1.AgentRoleOrchestrator,
			ServiceAccountName: "sa-orch",
			TeamRef:            &kubeadpv1alpha1.TeamReference{Name: "alpha"},
		},
	}
	worker := kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:               kubeadpv1alpha1.AgentRoleWorker,
			ServiceAccountName: "sa-worker",
			TeamRef:            &kubeadpv1alpha1.TeamReference{Name: "alpha"},
		},
	}
	teamPol := kubeadpv1alpha1.A2APolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "team-alpha", Namespace: "default"},
		Spec: kubeadpv1alpha1.A2APolicySpec{
			Rules: []kubeadpv1alpha1.A2APolicyRule{
				{
					Name:   "team-orchestrator-jobs-start",
					Effect: kubeadpv1alpha1.A2APolicyEffectAllow,
					From: &kubeadpv1alpha1.A2APrincipalSelector{
						Team: "alpha",
						Role: string(kubeadpv1alpha1.AgentRoleOrchestrator),
					},
					To: &kubeadpv1alpha1.A2APrincipalSelector{
						Team: "alpha",
						Role: string(kubeadpv1alpha1.AgentRoleWorker),
					},
					Actions: []kubeadpv1alpha1.A2APolicyAction{"jobs:start"},
				},
			},
		},
	}

	bundle, problems := CompileBundle(
		[]kubeadpv1alpha1.Agent{orch, worker},
		nil,
		nil,
		[]kubeadpv1alpha1.Team{{ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"}}},
		[]kubeadpv1alpha1.A2APolicy{teamPol},
		BundleCompileOptions{IssuedAt: time.Unix(1700000000, 0)},
	)
	if len(problems) > 0 {
		t.Fatalf("unexpected compile problems: %v", problems)
	}
	pOrch := bundle.Principals["system:serviceaccount:default:sa-orch"]
	pWorker := bundle.Principals["system:serviceaccount:default:sa-worker"]
	if dec := Decide(bundle.Rules, pOrch, pWorker, PolicyAction("send"), RequestContext{}); dec.Allow {
		t.Fatalf("expected same-team send to be denied when a2a is disabled, got allow (matchedRule=%q)", dec.MatchedRule)
	}
	if dec := Decide(bundle.Rules, pOrch, pWorker, PolicyAction("jobs:start"), RequestContext{}); !dec.Allow {
		t.Fatalf("expected orchestrator -> worker jobs:start to be allowed, got denied (matchedRule=%q)", dec.MatchedRule)
	}
}
