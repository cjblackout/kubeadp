// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestDaemonCommandForHosts(t *testing.T) {
	tests := []struct {
		name     string
		hosts    []kubeadpv1alpha1.AgentHost
		wantCmd  string
		wantRole string
	}{
		{"jobs only", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, "exec kubeadp-agent worker", "worker"},
		{"sessions only", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, "exec kubeadp-agent orchestrator", "orchestrator"},
		{"both", []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs, kubeadpv1alpha1.AgentHostSessions}, "exec kubeadp-agent orchestrator", "orchestrator"},
		{"empty defaults to both", nil, "exec kubeadp-agent orchestrator", "orchestrator"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd, env := daemonCommandForHosts(tc.hosts)
			if cmd != tc.wantCmd {
				t.Fatalf("cmd = %q, want %q", cmd, tc.wantCmd)
			}
			var gotRole string
			for _, e := range env {
				if e.Name == "KUBEADP_ROLE" {
					gotRole = e.Value
				}
			}
			if gotRole != tc.wantRole {
				t.Fatalf("KUBEADP_ROLE = %q, want %q", gotRole, tc.wantRole)
			}
		})
	}
}

func TestResolveAgentHosts(t *testing.T) {
	jobsOnly := []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}
	sessionsOnly := []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}
	both := []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs, kubeadpv1alpha1.AgentHostSessions}

	t.Run("upgraded agent with no hosts and no template defaults to both", func(t *testing.T) {
		got := resolveAgentHosts(&kubeadpv1alpha1.Agent{}, nil)
		if !slices.Equal(got, both) {
			t.Fatalf("got %v, want %v", got, both)
		}
	})

	t.Run("agent without hosts inherits template hosts", func(t *testing.T) {
		got := resolveAgentHosts(&kubeadpv1alpha1.Agent{}, &kubeadpv1alpha1.AgentTemplate{
			Spec: kubeadpv1alpha1.AgentTemplateSpec{Hosts: sessionsOnly},
		})
		if !slices.Equal(got, sessionsOnly) {
			t.Fatalf("got %v, want %v", got, sessionsOnly)
		}
	})

	t.Run("agent hosts override template hosts", func(t *testing.T) {
		got := resolveAgentHosts(
			&kubeadpv1alpha1.Agent{Spec: kubeadpv1alpha1.AgentSpec{Hosts: jobsOnly}},
			&kubeadpv1alpha1.AgentTemplate{Spec: kubeadpv1alpha1.AgentTemplateSpec{Hosts: sessionsOnly}},
		)
		if !slices.Equal(got, jobsOnly) {
			t.Fatalf("got %v, want %v", got, jobsOnly)
		}
	})
}

func TestGuardHostsChange(t *testing.T) {
	both := []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs, kubeadpv1alpha1.AgentHostSessions}
	jobsOnly := []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}
	sessionsOnly := []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}

	t.Run("allow adding sessions", func(t *testing.T) {
		eff, msg := guardHostsChange(jobsOnly, both, []string{"j1"}, nil)
		if !slices.Equal(eff, both) || msg != "" {
			t.Fatalf("got (%v, %q), want (%v, %q)", eff, msg, both, "")
		}
	})

	t.Run("block removing jobs with running job", func(t *testing.T) {
		eff, msg := guardHostsChange(both, sessionsOnly, []string{"job-a"}, nil)
		if !slices.Equal(eff, both) {
			t.Fatalf("eff = %v, want %v", eff, both)
		}
		if !strings.Contains(msg, "job-a") {
			t.Fatalf("expected message to name job-a, got %q", msg)
		}
	})

	t.Run("block removing sessions with existing session", func(t *testing.T) {
		eff, msg := guardHostsChange(both, jobsOnly, nil, []string{"sess-1"})
		if !slices.Equal(eff, both) {
			t.Fatalf("eff = %v, want %v", eff, both)
		}
		if !strings.Contains(msg, "sess-1") {
			t.Fatalf("expected message to name sess-1, got %q", msg)
		}
	})

	t.Run("allow removing sessions when none exist", func(t *testing.T) {
		eff, msg := guardHostsChange(both, jobsOnly, nil, nil)
		if !slices.Equal(eff, jobsOnly) || msg != "" {
			t.Fatalf("got (%v, %q), want (%v, %q)", eff, msg, jobsOnly, "")
		}
	})
}

func TestSessionsConfigDeprecatedFallback(t *testing.T) {
	legacy := &kubeadpv1alpha1.OrchestratorConfig{
		A2A: &kubeadpv1alpha1.OrchestratorA2AConfig{Port: 9002},
	}
	modern := &kubeadpv1alpha1.OrchestratorConfig{
		A2A: &kubeadpv1alpha1.OrchestratorA2AConfig{Port: 9003},
	}
	a := &kubeadpv1alpha1.Agent{Spec: kubeadpv1alpha1.AgentSpec{Orchestrator: legacy}}
	if got := sessionsConfig(a); got != legacy {
		t.Fatalf("expected legacy orchestrator fallback, got %+v", got)
	}
	a.Spec.Sessions = modern
	if got := sessionsConfig(a); got != modern {
		t.Fatalf("expected spec.sessions to win, got %+v", got)
	}
}

func depRoleEnv(dep *appsv1.Deployment) string {
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name == ServerContainerName {
			for _, e := range c.Env {
				if e.Name == "KUBEADP_ROLE" {
					return e.Value
				}
			}
		}
	}
	return ""
}

func TestEffectiveHostsPrefersStatusOverSpec(t *testing.T) {
	a := &kubeadpv1alpha1.Agent{
		Spec:   kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}},
		Status: kubeadpv1alpha1.AgentStatus{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}},
	}
	if !a.HostsJobs() || a.HostsSessions() {
		t.Fatalf("expected status.hosts [jobs] to win over spec.hosts [sessions], got %v", a.EffectiveHosts())
	}
}

func TestReconcileHostsChangeBlockedByJobAndSession(t *testing.T) {
	t.Run("blocked by running and empty-phase job then unblocked", func(t *testing.T) {
		scheme := newTestAgentReconcilerScheme(t)
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "ag-job", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
				Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				WorkspaceDir: "/workspace",
			},
		}
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "busy-job", Namespace: "default"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "ag-job"}},
			Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: ""}, // empty phase counts as active
		}
		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(agent, job, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
			WithStatusSubresource(agent).
			Build()
		r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
		ctx := context.Background()
		req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "ag-job"}}

		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("initial reconcile: %v", err)
		}
		var dep appsv1.Deployment
		if err := c.Get(ctx, types.NamespacedName{Namespace: "default", Name: ServerDeploymentName("ag-job")}, &dep); err != nil {
			t.Fatalf("get dep: %v", err)
		}
		if got := depRoleEnv(&dep); got != "worker" {
			t.Fatalf("initial KUBEADP_ROLE = %q, want worker", got)
		}

		// Request change to [sessions] while empty-phase job exists.
		if err := c.Get(ctx, req.NamespacedName, agent); err != nil {
			t.Fatalf("get agent: %v", err)
		}
		agent.Spec.Hosts = []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}
		if err := c.Update(ctx, agent); err != nil {
			t.Fatalf("update agent: %v", err)
		}
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("blocked reconcile: %v", err)
		}
		if err := c.Get(ctx, req.NamespacedName, agent); err != nil {
			t.Fatalf("get agent after block: %v", err)
		}
		if !slices.Equal(agent.Status.Hosts, []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}) {
			t.Fatalf("status.hosts = %v, want [jobs]", agent.Status.Hosts)
		}
		cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionHostsChangeBlocked)
		if cond == nil || cond.Status != metav1.ConditionTrue || !strings.Contains(cond.Message, "busy-job") {
			t.Fatalf("expected HostsChangeBlocked=True naming busy-job, got %+v", cond)
		}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "default", Name: ServerDeploymentName("ag-job")}, &dep); err != nil {
			t.Fatalf("get dep after block: %v", err)
		}
		if got := depRoleEnv(&dep); got != "worker" {
			t.Fatalf("blocked KUBEADP_ROLE = %q, want worker", got)
		}

		// Finish the job and reconcile again: change now applies.
		if err := c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "busy-job"}, job); err != nil {
			t.Fatalf("get job: %v", err)
		}
		job.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
		if err := c.Update(ctx, job); err != nil {
			t.Fatalf("update job: %v", err)
		}
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("unblocked reconcile: %v", err)
		}
		if err := c.Get(ctx, req.NamespacedName, agent); err != nil {
			t.Fatalf("get agent after unblock: %v", err)
		}
		if !slices.Equal(agent.Status.Hosts, []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}) {
			t.Fatalf("status.hosts after unblock = %v, want [sessions]", agent.Status.Hosts)
		}
		if cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionHostsChangeBlocked); cond != nil {
			t.Fatalf("expected HostsChangeBlocked cleared, got %+v", cond)
		}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "default", Name: ServerDeploymentName("ag-job")}, &dep); err != nil {
			t.Fatalf("get dep after unblock: %v", err)
		}
		if got := depRoleEnv(&dep); got != "orchestrator" {
			t.Fatalf("unblocked KUBEADP_ROLE = %q, want orchestrator", got)
		}
	})

	t.Run("blocked by session then unblocked", func(t *testing.T) {
		scheme := newTestAgentReconcilerScheme(t)
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "ag-sess", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
				Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
				WorkspaceDir: "/workspace",
			},
		}
		sess := &kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "active-sess", Namespace: "default"},
			Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "ag-sess"}},
		}
		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(agent, sess, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
			WithStatusSubresource(agent).
			Build()
		r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
		ctx := context.Background()
		req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "ag-sess"}}

		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("initial reconcile: %v", err)
		}
		if err := c.Get(ctx, req.NamespacedName, agent); err != nil {
			t.Fatalf("get agent: %v", err)
		}
		agent.Spec.Hosts = []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}
		if err := c.Update(ctx, agent); err != nil {
			t.Fatalf("update agent: %v", err)
		}
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("blocked reconcile: %v", err)
		}
		var dep appsv1.Deployment
		if err := c.Get(ctx, types.NamespacedName{Namespace: "default", Name: ServerDeploymentName("ag-sess")}, &dep); err != nil {
			t.Fatalf("get dep: %v", err)
		}
		if got := depRoleEnv(&dep); got != "orchestrator" {
			t.Fatalf("blocked KUBEADP_ROLE = %q, want orchestrator", got)
		}
		if err := c.Get(ctx, req.NamespacedName, agent); err != nil {
			t.Fatalf("get agent after block: %v", err)
		}
		cond := meta.FindStatusCondition(agent.Status.Conditions, AgentConditionHostsChangeBlocked)
		if cond == nil || cond.Status != metav1.ConditionTrue || !strings.Contains(cond.Message, "active-sess") {
			t.Fatalf("expected HostsChangeBlocked=True naming active-sess, got %+v", cond)
		}

		// Delete the session and reconcile: change now applies.
		if err := c.Delete(ctx, sess); err != nil {
			t.Fatalf("delete session: %v", err)
		}
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatalf("unblocked reconcile: %v", err)
		}
		if err := c.Get(ctx, req.NamespacedName, agent); err != nil {
			t.Fatalf("get agent after unblock: %v", err)
		}
		if !slices.Equal(agent.Status.Hosts, []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}) {
			t.Fatalf("status.hosts after unblock = %v, want [jobs]", agent.Status.Hosts)
		}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "default", Name: ServerDeploymentName("ag-sess")}, &dep); err != nil {
			t.Fatalf("get dep after unblock: %v", err)
		}
		if got := depRoleEnv(&dep); got != "worker" {
			t.Fatalf("unblocked KUBEADP_ROLE = %q, want worker", got)
		}
	})
}

func TestMigrateHostsFromDeploymentOnUpgrade(t *testing.T) {
	cases := []struct {
		name       string
		legacyRole string
		withDep    bool
		wantSpec   []kubeadpv1alpha1.AgentHost
		wantStatus []kubeadpv1alpha1.AgentHost
		wantEvents int
	}{
		{"worker deployment migrated to jobs once", "worker", true, []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, 1},
		{"orchestrator deployment migrated to sessions once", "orchestrator", true, []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, 1},
		{"no deployment defaults to both without migration event", "", false, nil, []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs, kubeadpv1alpha1.AgentHostSessions}, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scheme := newTestAgentReconcilerScheme(t)
			agent := &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "up-ag", Namespace: "default"},
				Spec: kubeadpv1alpha1.AgentSpec{
					TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
					WorkspaceDir: "/workspace",
				},
			}
			builder := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
				WithStatusSubresource(agent)
			if tc.withDep {
				dep := &appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{Name: ServerDeploymentName("up-ag"), Namespace: "default"},
					Spec: appsv1.DeploymentSpec{
						Template: corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{
									{
										Name: ServerContainerName,
										Env:  []corev1.EnvVar{{Name: "KUBEADP_ROLE", Value: tc.legacyRole}},
									},
								},
							},
						},
					},
				}
				builder = builder.WithObjects(dep)
			}
			c := builder.Build()
			rec := events.NewFakeRecorder(10)
			r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: rec}
			ctx := context.Background()
			req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "up-ag"}}

			if _, err := r.Reconcile(ctx, req); err != nil {
				t.Fatalf("first reconcile: %v", err)
			}
			if _, err := r.Reconcile(ctx, req); err != nil {
				t.Fatalf("second reconcile: %v", err)
			}

			var got kubeadpv1alpha1.Agent
			if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
				t.Fatalf("get agent: %v", err)
			}
			if !slices.Equal(got.Spec.Hosts, tc.wantSpec) {
				t.Fatalf("spec.hosts = %v, want %v", got.Spec.Hosts, tc.wantSpec)
			}
			if !slices.Equal(got.Status.Hosts, tc.wantStatus) {
				t.Fatalf("status.hosts = %v, want %v", got.Status.Hosts, tc.wantStatus)
			}

			migratedEvents := 0
			close(rec.Events)
			for ev := range rec.Events {
				if strings.Contains(ev, "HostsMigrated") {
					migratedEvents++
				}
			}
			if migratedEvents != tc.wantEvents {
				t.Fatalf("HostsMigrated events = %d, want %d", migratedEvents, tc.wantEvents)
			}
		})
	}
}

func TestBuildServerDeployment_HostsParity(t *testing.T) {
	makeAgent := func(hosts []kubeadpv1alpha1.AgentHost) *kubeadpv1alpha1.Agent {
		return &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "parity", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:        hosts,
				TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
				WorkspaceDir: "/workspace",
			},
		}
	}
	cfg := agentConfig{kubeadpImage: "kubeadp:test", workspaceDir: "/workspace"}
	sys := defaultSystemConfig()

	jobsOnly := makeAgent([]kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs})
	sessOnly := makeAgent([]kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions})
	both := makeAgent([]kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs, kubeadpv1alpha1.AgentHostSessions})

	dJobs := BuildServerDeployment(jobsOnly, cfg, sys, nil, nil, nil, nil, nil)
	dSess := BuildServerDeployment(sessOnly, cfg, sys, nil, nil, nil, nil, nil)
	dBoth := BuildServerDeployment(both, cfg, sys, nil, nil, nil, nil, nil)

	envSet := func(d *appsv1.Deployment) map[string]string {
		out := map[string]string{}
		for _, c := range d.Spec.Template.Spec.Containers {
			if c.Name == ServerContainerName {
				for _, e := range c.Env {
					out[e.Name] = e.Value
				}
			}
		}
		return out
	}
	volSet := func(d *appsv1.Deployment) map[string]bool {
		out := map[string]bool{}
		for _, v := range d.Spec.Template.Spec.Volumes {
			out[v.Name] = true
		}
		return out
	}
	mountSet := func(d *appsv1.Deployment) map[string]string {
		out := map[string]string{}
		for _, c := range d.Spec.Template.Spec.Containers {
			if c.Name == ServerContainerName {
				for _, m := range c.VolumeMounts {
					out[m.Name] = m.MountPath
				}
			}
		}
		return out
	}

	eJobs, eSess, eBoth := envSet(dJobs), envSet(dSess), envSet(dBoth)
	// Every env var key present in [jobs] or [sessions] must exist in [jobs, sessions].
	for k := range eJobs {
		if _, ok := eBoth[k]; !ok {
			t.Errorf("both missing env key %q from [jobs]", k)
		}
	}
	for k := range eSess {
		if _, ok := eBoth[k]; !ok {
			t.Errorf("both missing env key %q from [sessions]", k)
		}
	}
	// Bridge differences: KUBEADP_ROLE and listen port follow orchestrator when sessions are hosted.
	if eJobs["KUBEADP_ROLE"] != "worker" || eSess["KUBEADP_ROLE"] != "orchestrator" || eBoth["KUBEADP_ROLE"] != "orchestrator" {
		t.Errorf("unexpected KUBEADP_ROLE: jobs=%q sessions=%q both=%q", eJobs["KUBEADP_ROLE"], eSess["KUBEADP_ROLE"], eBoth["KUBEADP_ROLE"])
	}
	if eJobs["AGENT_RUN_API_LISTEN"] != "0.0.0.0:4096" || eBoth["AGENT_RUN_API_LISTEN"] != "0.0.0.0:8002" {
		t.Errorf("unexpected AGENT_RUN_API_LISTEN: jobs=%q both=%q", eJobs["AGENT_RUN_API_LISTEN"], eBoth["AGENT_RUN_API_LISTEN"])
	}

	// Volumes and mounts of both must be a superset of [jobs] and [sessions].
	vBoth, mBoth := volSet(dBoth), mountSet(dBoth)
	for v := range volSet(dJobs) {
		if !vBoth[v] {
			t.Errorf("both missing volume %q from [jobs]", v)
		}
	}
	for v := range volSet(dSess) {
		if !vBoth[v] {
			t.Errorf("both missing volume %q from [sessions]", v)
		}
	}
	for name, path := range mountSet(dJobs) {
		if mBoth[name] != path {
			t.Errorf("both mount %q = %q, want %q from [jobs]", name, mBoth[name], path)
		}
	}
	for name, path := range mountSet(dSess) {
		if mBoth[name] != path {
			t.Errorf("both mount %q = %q, want %q from [sessions]", name, mBoth[name], path)
		}
	}

	// Service ports: both exposes the orchestrator API port (8002) matching [sessions].
	sJobs := BuildServerService(jobsOnly)
	sSess := BuildServerService(sessOnly)
	sBoth := BuildServerService(both)
	if sJobs.Spec.Ports[0].Port != 4096 || sSess.Spec.Ports[0].Port != 8002 || sBoth.Spec.Ports[0].Port != 8002 {
		t.Errorf("unexpected service ports: jobs=%d sessions=%d both=%d",
			sJobs.Spec.Ports[0].Port, sSess.Spec.Ports[0].Port, sBoth.Spec.Ports[0].Port)
	}
}

func TestStandbyWithSessions(t *testing.T) {
	t.Run("suspended session does not keep agent awake", func(t *testing.T) {
		scheme := newTestAgentReconcilerScheme(t)
		past := metav1.NewTime(time.Now().Add(-10 * time.Minute))
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "sb-ag", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
				Standby: &kubeadpv1alpha1.StandbyConfig{IdleTimeout: metav1.Duration{Duration: 5 * time.Minute}},
			},
			Status: kubeadpv1alpha1.AgentStatus{IdleSince: &past},
		}
		sess := &kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "s-susp", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSessionSpec{
				AgentRef:  kubeadpv1alpha1.LocalAgentReference{Name: "sb-ag"},
				Suspended: true,
			},
		}
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, sess).Build()
		r := &AgentReconciler{
			Client: c,
			CountActiveJobsFn: func(context.Context, string, string) (int, error) {
				return 0, nil
			},
		}
		patched, err := r.reconcileStandby(context.Background(), agent)
		if err != nil {
			t.Fatalf("reconcileStandby: %v", err)
		}
		if !patched || !agent.Spec.Suspend {
			t.Fatalf("expected agent to auto-suspend with only suspended session, patched=%v suspend=%v", patched, agent.Spec.Suspend)
		}
	})

	t.Run("active session wakes suspended agent", func(t *testing.T) {
		scheme := newTestAgentReconcilerScheme(t)
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "sb-wake", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
				Suspend: true,
				Standby: &kubeadpv1alpha1.StandbyConfig{IdleTimeout: metav1.Duration{Duration: 5 * time.Minute}},
			},
		}
		sess := &kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "s-live", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSessionSpec{
				AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "sb-wake"},
			},
		}
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, sess).Build()
		r := &AgentReconciler{
			Client: c,
			CountActiveJobsFn: func(context.Context, string, string) (int, error) {
				return 0, nil
			},
		}
		patched, err := r.reconcileStandby(context.Background(), agent)
		if err != nil {
			t.Fatalf("reconcileStandby: %v", err)
		}
		if !patched || agent.Spec.Suspend {
			t.Fatalf("expected agent to auto-resume for active session, patched=%v suspend=%v", patched, agent.Spec.Suspend)
		}
	})
}
