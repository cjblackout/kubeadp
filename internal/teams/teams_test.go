// Copyright Contributors to the kubeadp project

package teams

import (
	"context"
	"slices"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	corev1 "k8s.io/api/core/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func testScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = corev1.AddToScheme(s)
	_ = kubeadpv1alpha1.AddToScheme(s)
	return s
}

func agent(name, ns, group string, hosts []kubeadpv1alpha1.AgentHost, ready bool) *kubeadpv1alpha1.Agent {
	var teamRef *kubeadpv1alpha1.TeamReference
	if group != "" {
		teamRef = &kubeadpv1alpha1.TeamReference{Name: group}
	}
	a := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       kubeadpv1alpha1.AgentSpec{TeamRef: teamRef, Hosts: hosts},
	}
	a.Status.Ready = ready
	return a
}

func job(name, ns, agentName string, phase kubeadpv1alpha1.JobPhase, labels map[string]string) *kubeadpv1alpha1.Job {
	return &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: labels},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: agentName}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: phase},
	}
}

func session(name, ns, agentName string, phase kubeadpv1alpha1.AgentSessionPhase, engine string, restarts int) *kubeadpv1alpha1.AgentSession {
	return &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: agentName}},
		Status: kubeadpv1alpha1.AgentSessionStatus{
			Phase:        phase,
			Engine:       engine,
			RestartCount: restarts,
		},
	}
}

func TestLoadAllOmitsAgentsWithoutTeamRef(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(
		agent("solo", "ns1", "", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, true),
	).Build()

	all, err := LoadAll(ctx, c, "ns1")
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(all) != 0 {
		t.Fatalf("expected no teams, got %d", len(all))
	}
	groups, err := ListGroups(ctx, c, "ns1")
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != 0 {
		t.Fatalf("expected no groups, got %v", groups)
	}
}

func TestLoadAllComputesTeam(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(
		agent("orch", "ns1", "team-a", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, true),
		agent("w1", "ns1", "team-a", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, true),
		agent("w2", "ns1", "team-a", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, false),
		agent("w3", "ns1", "team-b", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, true),
		agent("solo", "ns1", "", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, true),
		session("s1", "ns1", "orch", kubeadpv1alpha1.AgentSessionPhaseRunning, "claude-code", 2),
		job("job-1", "ns1", "w1", kubeadpv1alpha1.JobPhaseRunning, map[string]string{
			"kubeadp.io/origin": "session", "kubeadp.io/team": "team-a", "kubeadp.io/origin-session": "s1",
		}),
		job("job-2", "ns1", "w2", kubeadpv1alpha1.JobPhaseQueued, map[string]string{
			"kubeadp.io/origin": "external", "kubeadp.io/origin-session": "s1",
		}),
		job("direct-1", "ns1", "w1", kubeadpv1alpha1.JobPhasePending, nil),
		job("foreign-1", "ns1", "solo", kubeadpv1alpha1.JobPhaseRunning, map[string]string{"kubeadp.io/origin": "session"}),
	).Build()

	all, err := LoadAll(ctx, c, "ns1")
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 teams, got %d", len(all))
	}
	if all[0].Group != "team-a" || all[1].Group != "team-b" {
		t.Fatalf("expected sorted groups [team-a team-b], got [%s %s]", all[0].Group, all[1].Group)
	}

	ta := all[0]
	if ta.Valid {
		t.Error("valid = true, want false (w2 not ready)")
	}
	if len(ta.Members) != 3 {
		t.Fatalf("expected 3 members, got %d", len(ta.Members))
	}
	if len(ta.Conditions) != 1 || ta.Conditions[0].Type != "TeamValid" || ta.Conditions[0].Status != "False" {
		t.Errorf("unexpected conditions: %+v", ta.Conditions)
	}
	if ta.Jobs.Running != 1 || ta.Jobs.Queued != 2 {
		t.Errorf("jobs = %+v, want running=1 queued=2", ta.Jobs)
	}

	byName := map[string]Member{}
	for _, m := range ta.Members {
		byName[m.Name] = m
	}
	orch := byName["orch"]
	if !slices.Contains(orch.Hosts, "sessions") || !orch.Ready || orch.ActiveJobs != 0 || len(orch.Sessions) != 1 {
		t.Errorf("orchestrator member = %+v", orch)
	}
	if orch.Sessions[0].Name != "s1" || orch.Sessions[0].Phase != "Running" || orch.Sessions[0].Engine != "claude-code" || orch.Sessions[0].Restart != 2 {
		t.Errorf("session = %+v", orch.Sessions[0])
	}
	if len(orch.Sessions[0].Jobs) != 2 {
		t.Errorf("session jobs = %+v, want 2 (started from s1)", orch.Sessions[0].Jobs)
	}
	w1 := byName["w1"]
	if !slices.Contains(w1.Hosts, "jobs") || !w1.Ready || w1.ActiveJobs != 2 || w1.Suspended {
		t.Errorf("w1 = %+v, want role=worker ready activeJobs=2", w1)
	}
	w2 := byName["w2"]
	if w2.Ready || w2.ActiveJobs != 1 {
		t.Errorf("w2 = %+v, want not ready activeJobs=1", w2)
	}

	// team-b has one ready worker and no orchestrator: workers alone are a
	// complete team.
	tb := all[1]
	if !tb.Valid || tb.Status != "Healthy" || len(tb.Members) != 1 {
		t.Errorf("team-b = %+v, want a healthy single-member team", tb)
	}
	if tb.Conditions[0].Reason != ReasonAllMembersReady {
		t.Errorf("team-b condition reason = %q, want %q", tb.Conditions[0].Reason, ReasonAllMembersReady)
	}
}

func TestLoadUnknownGroupIsNotFound(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(testScheme()).Build()
	_, err := Load(ctx, c, "ns1", "nope")
	if !apierrors.IsNotFound(err) {
		t.Fatalf("expected NotFound, got %v", err)
	}
}

func TestLoadDefaultsEmptyHostsToBoth(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(
		agent("plain", "ns1", "g", nil, true),
	).Build()
	team, err := Load(ctx, c, "ns1", "g")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !slices.Contains(team.Members[0].Hosts, "jobs") || !slices.Contains(team.Members[0].Hosts, "sessions") {
		t.Errorf("hosts = %v, want [jobs sessions]", team.Members[0].Hosts)
	}
}

func TestLoadReadinessOfWorkerOnlyTeams(t *testing.T) {
	suspended := func(name string) *kubeadpv1alpha1.Agent {
		a := agent(name, "ns1", "g", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, false)
		a.Spec.Suspend = true
		return a
	}
	cases := []struct {
		name       string
		agents     []client.Object
		wantStatus string
		wantReason string
	}{
		{"not ready", []client.Object{agent("w1", "ns1", "g", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, false)}, "Unavailable", ReasonSomeMembersNotReady},
		{"ready next to a suspended member", []client.Object{agent("w1", "ns1", "g", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, true), suspended("w2")}, "Healthy", ReasonAllMembersReady},
		{"not ready next to a suspended member", []client.Object{agent("w1", "ns1", "g", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, false), suspended("w2")}, "Unavailable", ReasonSomeMembersNotReady},
		{"all suspended", []client.Object{suspended("w1"), suspended("w2")}, "Unavailable", ReasonAllMembersSuspended},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(tc.agents...).Build()
			team, err := Load(context.Background(), c, "ns1", "g")
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if team.Status != tc.wantStatus || team.Conditions[0].Reason != tc.wantReason {
				t.Fatalf("got %s/%s, want %s/%s", team.Status, team.Conditions[0].Reason, tc.wantStatus, tc.wantReason)
			}
			for _, m := range team.Members {
				if m.Suspended != (tc.name == "all suspended" || m.Name == "w2") {
					t.Errorf("member %s suspended = %v", m.Name, m.Suspended)
				}
			}
		})
	}
}
