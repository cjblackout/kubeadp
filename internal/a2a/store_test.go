// Copyright Contributors to the kubeadp project

package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func agentIn(namespace, name, team string) kubeadpv1alpha1.Agent {
	return kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: team},
		},
	}
}

func jobIn(namespace, name, agentName, phase string, jobID string) kubeadpv1alpha1.Job {
	return kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: agentName}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhase(phase), JobID: jobID},
	}
}

// TestBuildPrincipalIndex_FinishedAndDeletingExcluded verifies that finished,
// failed, deleting and suspended runs neither send nor receive (they do not
// appear in the index), while their hosting agent stays addressable as a
// principal of kind "agent".
func TestBuildPrincipalIndex_FinishedAndDeletingExcluded(t *testing.T) {
	agents := []kubeadpv1alpha1.Agent{agentIn("ns", "a", "team")}
	jobs := []kubeadpv1alpha1.Job{
		jobIn("ns", "running", "a", string(kubeadpv1alpha1.JobPhaseRunning), "run-id"),
		jobIn("ns", "completed", "a", string(kubeadpv1alpha1.JobPhaseCompleted), ""),
		jobIn("ns", "failed", "a", string(kubeadpv1alpha1.JobPhaseFailed), ""),
	}
	deleting := metav1.Now()
	deletingJob := jobIn("ns", "deleting", "a", string(kubeadpv1alpha1.JobPhaseRunning), "")
	deletingJob.DeletionTimestamp = &deleting
	jobs = append(jobs, deletingJob)

	idx := BuildPrincipalIndex(agents, nil, jobs)

	// The running job resolves, including by its worker job id.
	if _, ok := idx.Resolve("ns", "job", "running"); !ok {
		t.Fatalf("running job should resolve")
	}
	if _, ok := idx.Resolve("ns", "job", "run-id"); !ok {
		t.Fatalf("running job should resolve by worker job id")
	}
	// Finished/failed/deleting jobs are unknown targets.
	for _, name := range []string{"completed", "failed", "deleting"} {
		if _, ok := idx.Resolve("ns", "job", name); ok {
			t.Fatalf("job %q should be excluded from the index", name)
		}
	}
	// The hosting agent remains addressable.
	if _, ok := idx.Resolve("ns", "agent", "a"); !ok {
		t.Fatalf("agent should resolve as a principal")
	}
}

// TestBuildPrincipalIndex_SuspendedAgent tests that a suspended or deleting
// agent and all of its runs drop out of the index.
func TestBuildPrincipalIndex_SuspendedAgent(t *testing.T) {
	suspended := agentIn("ns", "a", "team")
	suspended.Spec.Suspend = true
	agents := []kubeadpv1alpha1.Agent{suspended}
	jobs := []kubeadpv1alpha1.Job{jobIn("ns", "j", "a", string(kubeadpv1alpha1.JobPhaseRunning), "j-id")}

	idx := BuildPrincipalIndex(agents, nil, jobs)
	if _, ok := idx.Resolve("ns", "agent", "a"); ok {
		t.Fatalf("suspended agent should be excluded")
	}
	if _, ok := idx.Resolve("ns", "job", "j"); ok {
		t.Fatalf("job of a suspended agent should be excluded")
	}
}

// listHook runs before every List of the wrapped reader.
type listHook struct {
	client.Client
	hook func()
	n    int
}

func (r *listHook) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	r.n++
	if r.hook != nil {
		r.hook()
	}
	return r.Client.List(ctx, list, opts...)
}

func newListHook(t testing.TB, objs ...client.Object) *listHook {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return &listHook{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()}
}

func TestBundleStore_RebuildsOnlyWhenDirty(t *testing.T) {
	agent := agentIn("ns", "a", "team")
	r := newListHook(t, &agent)
	s := NewBundleStore()
	now := time.Unix(1_700_000_000, 0)
	first, _, _, err := s.Snapshot(context.Background(), r, now)
	if err != nil {
		t.Fatal(err)
	}
	lists := r.n
	now = now.Add(time.Minute)
	if again, _, _, _ := s.Snapshot(context.Background(), r, now); again != first || r.n != lists {
		t.Fatalf("an unchanged mesh must not be read again (%d -> %d lists)", lists, r.n)
	}
	s.MarkDirty()
	second, _, _, _ := s.Snapshot(context.Background(), r, now)
	if second == first || second.Revision <= first.Revision {
		t.Fatalf("a change must give a newer revision, got %d after %d", second.Revision, first.Revision)
	}
	// A burst is coalesced, but not lost.
	s.MarkDirty()
	if again, _, _, _ := s.Snapshot(context.Background(), r, now.Add(time.Millisecond)); again != second {
		t.Fatal("rebuilds must be at least a second apart")
	}
	if third, _, _, _ := s.Snapshot(context.Background(), r, now.Add(bundleRebuildInterval)); third == second {
		t.Fatal("the change of the burst was lost")
	}
}

// An agent that polls the policy refuses messages when IssuedAt is too old.
func TestBundleStore_RefreshesOldBundle(t *testing.T) {
	s := NewBundleStore()
	r := newListHook(t)
	now := time.Unix(1_700_000_000, 0)
	first, _, _, _ := s.Snapshot(context.Background(), r, now)
	second, _, _, _ := s.Snapshot(context.Background(), r, now.Add(bundleMaxAge))
	if second == first || !second.IssuedAt.Equal(now.Add(bundleMaxAge)) {
		t.Fatal("expected a fresh bundle after the maximum age")
	}
}

// A change that arrives while the inputs are listed must not be erased.
func TestBundleStore_ChangeDuringList(t *testing.T) {
	s := NewBundleStore()
	r := newListHook(t)
	agent := agentIn("ns", "late", "team")
	r.hook = func() {
		// The Agents were listed first; add one while the later kinds are read.
		if r.n == 3 {
			if err := r.Create(context.Background(), &agent); err != nil {
				t.Error(err)
			}
			s.MarkDirty()
		}
	}
	now := time.Unix(1_700_000_000, 0)
	_, idx, _, err := s.Snapshot(context.Background(), r, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := idx.Resolve("ns", "agent", "late"); ok {
		t.Fatal("test setup: the agent must arrive after the first list")
	}
	_, idx, _, _ = s.Snapshot(context.Background(), r, now.Add(bundleRebuildInterval))
	if _, ok := idx.Resolve("ns", "agent", "late"); !ok {
		t.Fatal("the change that arrived during the list was lost")
	}
}

func TestBundleStore_TimeBoxedRulesExpire(t *testing.T) {
	created := time.Unix(1_700_000_000, 0)
	for _, effect := range []kubeadpv1alpha1.A2APolicyEffect{kubeadpv1alpha1.A2APolicyEffectAllow, kubeadpv1alpha1.A2APolicyEffectDeny} {
		s := NewBundleStore()
		r := newListHook(t, &kubeadpv1alpha1.A2APolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns", CreationTimestamp: metav1.NewTime(created)},
			Spec: kubeadpv1alpha1.A2APolicySpec{Rules: []kubeadpv1alpha1.A2APolicyRule{{
				Name: "r", Effect: effect, TTL: &metav1.Duration{Duration: time.Minute},
				Actions: []kubeadpv1alpha1.A2APolicyAction{"send"},
			}}},
		})
		before, _, _, err := s.Snapshot(context.Background(), r, created.Add(59*time.Second))
		if err != nil || len(before.Rules) != 1 {
			t.Fatalf("%s: expected the rule before it expires, got %+v, %v", effect, before, err)
		}
		after, _, _, _ := s.Snapshot(context.Background(), r, created.Add(time.Minute))
		if len(after.Rules) != 0 || after.Revision <= before.Revision {
			t.Fatalf("%s: expected no rule and a newer revision after a minute, got %+v", effect, after)
		}
	}
}

// Two policies may use the same rule name; neither may drop out.
func TestCompileBundle_SameRuleNameInTwoPolicies(t *testing.T) {
	policy := func(ns string, effect kubeadpv1alpha1.A2APolicyEffect) kubeadpv1alpha1.A2APolicy {
		return kubeadpv1alpha1.A2APolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: ns},
			Spec: kubeadpv1alpha1.A2APolicySpec{Rules: []kubeadpv1alpha1.A2APolicyRule{{
				Name: "default", Effect: effect, Actions: []kubeadpv1alpha1.A2APolicyAction{"send"},
			}}},
		}
	}
	bundle, problems := CompileBundle(nil, nil, nil, nil, []kubeadpv1alpha1.A2APolicy{
		policy("a", kubeadpv1alpha1.A2APolicyEffectAllow), policy("b", kubeadpv1alpha1.A2APolicyEffectDeny),
	}, BundleCompileOptions{IssuedAt: time.Now()})
	if len(bundle.Rules) != 2 || len(problems) != 0 {
		t.Fatalf("expected both rules, got %+v, problems %v", bundle.Rules, problems)
	}
}

func TestInputChanged(t *testing.T) {
	base := jobIn("ns", "j", "a", "Running", "id")
	for name, tc := range map[string]struct {
		change func(*kubeadpv1alpha1.Job)
		want   bool
	}{
		"status only": {func(j *kubeadpv1alpha1.Job) { j.ResourceVersion = "2" }, false},
		"phase":       {func(j *kubeadpv1alpha1.Job) { j.Status.Phase = "Completed" }, true},
		"job id":      {func(j *kubeadpv1alpha1.Job) { j.Status.JobID = "other" }, true},
		"spec":        {func(j *kubeadpv1alpha1.Job) { j.Generation++ }, true},
		"labels":      {func(j *kubeadpv1alpha1.Job) { j.Labels = map[string]string{"a": "b"} }, true},
		"deletion":    {func(j *kubeadpv1alpha1.Job) { now := metav1.Now(); j.DeletionTimestamp = &now }, true},
	} {
		after := base.DeepCopy()
		tc.change(after)
		if got := InputChanged(&base, after); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

// TestBundleStore_ServedBodyIsComputedOnce verifies the fix for the slow
// policy endpoint: the served body (the bundle stamped with its own sha256, plus
// the trailing newline) is computed once per rebuild and shared by every
// request, so serving an unchanged bundle re-marshals nothing.
func TestBundleStore_ServedBodyIsComputedOnce(t *testing.T) {
	// The agent references a team that does not exist, so the bundle carries a
	// compile problem (exercises the problems path alongside the body).
	agent := agentIn("ns", "a", "team")
	s := NewBundleStore()
	r := newListHook(t, &agent)
	now := time.Unix(1_700_000_000, 0)

	first, problems, body, err := s.Served(context.Background(), r, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) == 0 {
		t.Fatal("expected a compile problem for the unknown team")
	}
	// The served body is the stamped bundle plus a trailing newline.
	want, err := EncodeServedBundle(first)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(want) {
		t.Fatalf("served body differs from EncodeServedBundle:\n got %s\nwant %s", body, want)
	}
	if len(body) == 0 || body[len(body)-1] != '\n' {
		t.Fatal("served body must end with a newline")
	}
	// The body must decode to the stamped bundle (the wire shape).
	var decoded PolicyBundle
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatalf("served body is not valid JSON: %v", err)
	}
	wantHash, err := BundleBodyHash(first)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.SHA256 != wantHash {
		t.Fatalf("served body sha256 = %q, want %q", decoded.SHA256, wantHash)
	}

	// An unchanged mesh is served from the same computed bytes: no re-marshal.
	second, _, again, err := s.Served(context.Background(), r, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Fatal("an unchanged mesh must return the same bundle")
	}
	if len(body) > 0 && len(again) > 0 && &body[0] != &again[0] {
		t.Fatal("an unchanged bundle must be served from the same bytes (no re-marshal)")
	}
	if string(body) != string(again) {
		t.Fatal("the served bytes changed without a rebuild")
	}
}

// policyFixtures returns a mesh of n A2APolicy objects (each with one rule) and
// a handful of agents, enough to make the compiled bundle large like production.
func policyFixtures(n int) []client.Object {
	objs := make([]client.Object, 0, n+10)
	for i := 0; i < n; i++ {
		objs = append(objs, &kubeadpv1alpha1.A2APolicy{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("p-%d", i), Namespace: "ns"},
			Spec: kubeadpv1alpha1.A2APolicySpec{Rules: []kubeadpv1alpha1.A2APolicyRule{{
				Name:    fmt.Sprintf("rule-%d", i),
				Effect:  kubeadpv1alpha1.A2APolicyEffectAllow,
				From:    &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-a"},
				To:      &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-b"},
				Actions: []kubeadpv1alpha1.A2APolicyAction{"send"},
			}}},
		})
	}
	for i := 0; i < 10; i++ {
		a := agentIn("ns", fmt.Sprintf("a-%d", i), "team-a")
		objs = append(objs, &a)
	}
	return objs
}

// BenchmarkBundleStore_Serving100Policies measures serving a compiled bundle of
// 100 policies. Before the fix every request re-marshalled the whole bundle
// twice (once to hash it, once to serve it); now the body is computed once per
// rebuild, so a cached serve is a lock plus a byte copy.
func BenchmarkBundleStore_Serving100Policies(b *testing.B) {
	s := NewBundleStore()
	r := newListHook(b, policyFixtures(100)...)
	now := time.Unix(1_700_000_000, 0)
	if _, _, _, err := s.Served(context.Background(), r, now); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, body, err := s.Served(context.Background(), r, now); err != nil {
			b.Fatal(err)
		} else if len(body) == 0 {
			b.Fatal("empty served body")
		}
	}
}

// The name of a Job object wins over the worker job id of another job, except
// for the Agent that runs the job.
func TestPrincipalIndex_NameWinsOverJobID(t *testing.T) {
	agents := []kubeadpv1alpha1.Agent{agentIn("ns", "a", "team"), agentIn("ns", "b", "team")}
	jobs := []kubeadpv1alpha1.Job{jobIn("ns", "abc", "a", "Running", "id-1"), jobIn("ns", "other", "b", "Running", "abc")}
	for _, order := range [][]kubeadpv1alpha1.Job{jobs, {jobs[1], jobs[0]}} {
		idx := BuildPrincipalIndex(agents, nil, order)
		if p, _ := idx.Resolve("ns", "job", "abc"); p.Agent != "a" {
			t.Fatalf("expected the job named abc, got %+v", p)
		}
		if p, ok := idx.ResolveRunOf("ns", "b", "job", "abc"); !ok || p.Name != "other" {
			t.Fatalf("expected the own job of agent b, got %+v", p)
		}
		if _, ok := idx.ResolveRunOf("ns", "b", "job", "id-1"); ok {
			t.Fatal("a run of another agent must not resolve")
		}
	}
}
