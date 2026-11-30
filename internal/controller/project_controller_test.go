// Copyright Contributors to the KubeOpenCode project

package controller

import (
	"context"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

func testProject(name string, repos ...string) *kubeopenv1alpha1.Project {
	p := &kubeopenv1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}}
	for _, r := range repos {
		p.Spec.Repos = append(p.Spec.Repos, kubeopenv1alpha1.ProjectRepo{
			Name: r, Git: kubeopenv1alpha1.GitContext{Repository: "https://github.com/o/" + r + ".git"},
		})
	}
	return p
}

func testProjectAgent(projects ...string) *kubeopenv1alpha1.Agent {
	a := &kubeopenv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", UID: "u"},
		Spec:       kubeopenv1alpha1.AgentSpec{WorkspaceDir: "/workspace", ServiceAccountName: "sa"},
	}
	for _, p := range projects {
		a.Spec.Projects = append(a.Spec.Projects, kubeopenv1alpha1.ProjectReference{Name: p})
	}
	return a
}

// A Project with several repositories gives every attached Agent all of them, before the Agent's own contexts.
func TestProjectReposAreInjectedIntoAttachedAgents(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent("web")
	agent.Spec.Contexts = []kubeopenv1alpha1.ContextItem{{Name: "own", Type: kubeopenv1alpha1.ContextTypeText, Text: "hi"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, testProject("web", "api", "ui")).Build()

	cfg := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), c, agent, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.contexts) != 3 || cfg.contexts[0].Name != "api" || cfg.contexts[1].Name != "ui" || cfg.contexts[2].Name != "own" {
		t.Fatalf("contexts = %+v", cfg.contexts)
	}
	r := &AgentReconciler{Client: c, Scheme: scheme}
	_, _, _, gms, err := r.processAgentContexts(context.Background(), agent, cfg)
	if err != nil {
		t.Fatal(err)
	}
	plan := planRepoSync("/workspace", gms)
	if len(plan.repos) != 2 || plan.repos[0].name != "api" || plan.repos[1].name != "ui" {
		t.Fatalf("repo-sync repos = %+v", plan.repos)
	}
	if plan.repos[0].link != "/workspace/api" {
		t.Fatalf("link = %q", plan.repos[0].link)
	}
}

// Two attached Projects with the same repository name would share one directory: refused.
func TestProjectsWithTheSameRepoNameConflictOnOneAgent(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent("a", "b")
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, testProject("a", "app"), testProject("b", "app")).Build()
	cfg := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), c, agent, &cfg); err != nil {
		t.Fatal(err)
	}
	r := &AgentReconciler{Client: c, Scheme: scheme}
	if _, _, _, _, err := r.processAgentContexts(context.Background(), agent, cfg); err == nil {
		t.Fatal("expected a mount path conflict")
	}
}

// A missing Project is visible on the Agent (ConfigValid=False) instead of a half configured Agent.
func TestAgentShowsAMissingProject(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent("ghost")
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Agent{}).WithObjects(agent).Build()
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "ag", Namespace: "ns"}})
	if err != nil || res.RequeueAfter <= 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	var got kubeopenv1alpha1.Agent
	if err := c.Get(context.Background(), types.NamespacedName{Name: "ag", Namespace: "ns"}, &got); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, kubeopenv1alpha1.ConditionTypeConfigValid)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "InvalidProjects" || !strings.Contains(cond.Message, `"ghost" not found`) {
		t.Fatalf("condition = %+v", cond)
	}
}

func TestProjectStatusListsAttachedAgents(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	other := testProjectAgent()
	other.Name = "other"
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Project{}).
		WithObjects(testProjectAgent("web"), other, testProject("web", "api", "api")).Build()
	r := &ProjectReconciler{Client: c, Scheme: scheme}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "web", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	var got kubeopenv1alpha1.Project
	if err := c.Get(context.Background(), types.NamespacedName{Name: "web", Namespace: "ns"}, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Status.Agents) != 1 || got.Status.Agents[0] != "ag" {
		t.Fatalf("agents = %v", got.Status.Agents)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, ConditionTypeProjectValid)
	if cond == nil || cond.Status != metav1.ConditionFalse || !strings.Contains(cond.Message, "listed twice") {
		t.Fatalf("condition = %+v", cond)
	}
}
