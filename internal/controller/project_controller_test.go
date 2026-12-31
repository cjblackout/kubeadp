// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"maps"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func testProject(name string, repos ...string) *kubeadpv1alpha1.Project {
	p := &kubeadpv1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}}
	for _, r := range repos {
		p.Spec.Repos = append(p.Spec.Repos, kubeadpv1alpha1.ProjectRepo{
			Name: r, Git: kubeadpv1alpha1.GitContext{Repository: "https://github.com/o/" + r + ".git"},
		})
	}
	return p
}

func testProjectAgent(projects ...string) *kubeadpv1alpha1.Agent {
	a := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", UID: "u"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}
	for _, p := range projects {
		a.Spec.Projects = append(a.Spec.Projects, kubeadpv1alpha1.ProjectReference{Name: p})
	}
	return a
}

// A Project with several repositories gives every attached Agent all of them, before the Agent's own contexts.
func TestProjectReposAreInjectedIntoAttachedAgents(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent("web")
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, testProject("web", "api", "ui")).Build()

	cfg := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), c, agent, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.contexts) != 2 || cfg.contexts[0].Name != "web.api" || cfg.contexts[1].Name != "web.ui" {
		t.Fatalf("contexts = %+v", cfg.contexts)
	}
	r := &AgentReconciler{Client: c, Scheme: scheme}
	_, _, _, gms, err := r.processAgentContexts(context.Background(), agent, cfg)
	if err != nil {
		t.Fatal(err)
	}
	plan := planRepoSync("/workspace", gms)
	if len(plan.repos) != 2 || plan.repos[0].name != "web.api" || plan.repos[1].name != "web.ui" {
		t.Fatalf("repo-sync repos = %+v", plan.repos)
	}
	if plan.repos[0].link != "/workspace/web/contexts/api" {
		t.Fatalf("link = %q", plan.repos[0].link)
	}
}

func TestAgentWithTwoProjectsOnlyReceivesReposInPod(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent("alpha", "beta")
	projA := testProject("alpha", "repo-a")
	projA.Spec.Contexts = []kubeadpv1alpha1.ContextItem{{Name: "ctx-a", Type: kubeadpv1alpha1.ContextTypeText, Text: "secret-a"}}
	projA.Spec.Skills = []kubeadpv1alpha1.SkillSource{{Name: "sk-a", Git: &kubeadpv1alpha1.GitSkillSource{Repository: "https://example.com/sk-a.git"}}}
	projB := testProject("beta", "repo-b")
	projB.Spec.Contexts = []kubeadpv1alpha1.ContextItem{{Name: "ctx-b", Type: kubeadpv1alpha1.ContextTypeText, Text: "secret-b"}}
	projB.Spec.Skills = []kubeadpv1alpha1.SkillSource{{Name: "sk-b", Git: &kubeadpv1alpha1.GitSkillSource{Repository: "https://example.com/sk-b.git"}}}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, projA, projB).Build()
	cfg := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), c, agent, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.contexts) != 2 || cfg.contexts[0].Name != "alpha.repo-a" || cfg.contexts[1].Name != "beta.repo-b" {
		t.Fatalf("pod contexts must contain only repos, got %+v", cfg.contexts)
	}
	if len(cfg.skills) != 0 {
		t.Fatalf("pod skills must be empty, got %+v", cfg.skills)
	}
}

// Two attached Projects may use the same repository name: each has its own folder and history.
func TestProjectsWithTheSameRepoNameOnOneAgent(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent("a", "b")
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, testProject("a", "app"), testProject("b", "app")).Build()
	cfg := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), c, agent, &cfg); err != nil {
		t.Fatal(err)
	}
	r := &AgentReconciler{Client: c, Scheme: scheme}
	_, _, _, gms, err := r.processAgentContexts(context.Background(), agent, cfg)
	if err != nil {
		t.Fatal(err)
	}
	plan := planRepoSync("/workspace", gms)
	if len(plan.repos) != 2 || plan.repos[0].link != "/workspace/a/contexts/app" || plan.repos[1].link != "/workspace/b/contexts/app" || plan.repos[0].root == plan.repos[1].root {
		t.Fatalf("repos = %+v", plan.repos)
	}
}

// A missing Project is visible on the Agent (ConfigValid=False) instead of a half configured Agent.
func TestAgentShowsAMissingProject(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent("ghost")
	agent.Spec.TeamRef = &kubeadpv1alpha1.TeamReference{Name: "default"}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Agent{}).WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "ns"}}).Build()
	r := &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "ag", Namespace: "ns"}})
	if err != nil || res.RequeueAfter <= 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	var got kubeadpv1alpha1.Agent
	if err := c.Get(context.Background(), types.NamespacedName{Name: "ag", Namespace: "ns"}, &got); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeConfigValid)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "InvalidProjects" || !strings.Contains(cond.Message, `"ghost" not found`) {
		t.Fatalf("condition = %+v", cond)
	}
}

// A Project without repositories is recorded for the server Pod to render as an
// empty repository.
func TestApplyProjectsCollectsEmptyProjects(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent("web", "data")
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(agent, testProject("web"), testProject("data", "warehouse")).Build()
	cfg := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), c, agent, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.emptyProjects) != 1 || cfg.emptyProjects[0] != "web" {
		t.Fatalf("emptyProjects = %v, want [web]", cfg.emptyProjects)
	}
}

func TestProjectStatusListsAttachedAgents(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	other := testProjectAgent()
	other.Name = "other"
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Project{}).
		WithObjects(testProjectAgent("web"), other, testProject("web", "api", "api")).Build()
	r := &ProjectReconciler{Client: c, Scheme: scheme}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "web", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	var got kubeadpv1alpha1.Project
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

func TestProjectCredentialsAreNotMountedIntoAgentPod(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	env := "TOKEN"
	p := testProject("web")
	p.Spec.Credentials = []kubeadpv1alpha1.Credential{{Name: "api", Env: &env, SecretRef: kubeadpv1alpha1.SecretReference{Name: "web-api", Key: ptrStr("t")}}}
	agent := testProjectAgent("web")
	agent.Spec.Credentials = []kubeadpv1alpha1.Credential{{Name: "own", SecretRef: kubeadpv1alpha1.SecretReference{Name: "own"}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, p).Build()
	cfg := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), c, agent, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.credentials) != 1 || cfg.credentials[0].Name != "own" {
		t.Fatalf("project credentials must not be mounted into the agent pod, got credentials = %+v", cfg.credentials)
	}
}

func ptrStr(s string) *string { return &s }

// An Agent without a Project (an object stored before spec.projects was required)
// is configured with none: no "default" Project is synthesized.
func TestAgentWithoutProjectGetsNoDefaultProject(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent()
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent).Build()
	cfg := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), c, agent, &cfg); err != nil {
		t.Fatal(err)
	}
	var got kubeadpv1alpha1.ProjectList
	if err := c.List(context.Background(), &got, client.InNamespace("ns")); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 0 {
		t.Fatalf("no Project must be synthesized for an Agent without one, got %d", len(got.Items))
	}
}

// The informer cache can lag behind a Project create; a NotFound is re-checked
// against the API server before the Agent is marked InvalidProjects.
func TestApplyProjectsToleratesCacheLagForAnAttachedProject(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	agent := testProjectAgent("web")
	p := testProject("web")
	cached := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent).Build() // project not in cache
	direct := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, p).Build()
	cfg := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), confirmMissingReader{Client: cached, APIReader: direct}, agent, &cfg); err != nil {
		t.Fatalf("cache lag must not fail the reconcile: %v", err)
	}
	// A Project missing from both the cache and the API server is still an error.
	nowhere := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent).Build()
	cfgMissing := ResolveAgentConfig(agent)
	if err := applyProjects(context.Background(), confirmMissingReader{Client: cached, APIReader: nowhere}, agent, &cfgMissing); err == nil {
		t.Fatal("expected an error when the project is missing everywhere")
	}
}

func TestExternalSecretFromOpenBaoEntry(t *testing.T) {
	p := testProject("web")
	e := kubeadpv1alpha1.ProjectExternalSecret{
		Name:     "keys",
		StoreRef: kubeadpv1alpha1.ExternalSecretStoreRef{Name: "openbao"},
		Data:     []kubeadpv1alpha1.ExternalSecretData{{SecretKey: "token", Key: "kubeadp/web", Property: "token"}},
		DataFrom: []kubeadpv1alpha1.ExternalSecretExtract{{Key: "kubeadp/all"}},
	}
	u := buildExternalSecret(p, e)
	if u.GetName() != "web-keys" || u.GetNamespace() != "ns" || u.GetKind() != "ExternalSecret" {
		t.Fatalf("object = %v", u.Object)
	}
	spec, _ := u.Object["spec"].(map[string]any)
	if spec["refreshInterval"] != "1h0m0s" {
		t.Fatalf("refresh = %v", spec["refreshInterval"])
	}
	store, _ := spec["secretStoreRef"].(map[string]any)
	if store["name"] != "openbao" || store["kind"] != "ClusterSecretStore" {
		t.Fatalf("store = %v", store)
	}
	tgt, _ := spec["target"].(map[string]any)
	if tgt["name"] != "web-keys" {
		t.Fatalf("target = %v", tgt)
	}
	p.Spec.ExternalSecrets = []kubeadpv1alpha1.ProjectExternalSecret{{Name: "empty", StoreRef: e.StoreRef}}
	if err := validateProject(p); err == nil {
		t.Fatal("an entry without data must be invalid")
	}
}

func TestProjectReconcileCreatesAndPrunesExternalSecrets(t *testing.T) {
	scheme := kubeadpTestScheme(t)
	p := testProject("web")
	p.UID = "pu"
	p.Spec.ExternalSecrets = []kubeadpv1alpha1.ProjectExternalSecret{{
		Name: "keys", StoreRef: kubeadpv1alpha1.ExternalSecretStoreRef{Name: "bao"},
		Data: []kubeadpv1alpha1.ExternalSecretData{{SecretKey: "t", Key: "k"}},
	}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Project{}).WithObjects(p).Build()
	r := &ProjectReconciler{Client: c, Scheme: scheme}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "web", Namespace: "ns"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter <= 0 {
		t.Fatal("an unsynchronised secret must be polled")
	}
	es := buildExternalSecret(p, p.Spec.ExternalSecrets[0])
	if err := c.Get(context.Background(), types.NamespacedName{Name: "web-keys", Namespace: "ns"}, es); err != nil {
		t.Fatalf("ExternalSecret not created: %v", err)
	}
	var got kubeadpv1alpha1.Project
	_ = c.Get(context.Background(), types.NamespacedName{Name: "web", Namespace: "ns"}, &got)
	if len(got.Status.Secrets) != 1 || got.Status.Secrets[0].SecretName != "web-keys" || got.Status.Secrets[0].Ready {
		t.Fatalf("status = %+v", got.Status.Secrets)
	}
	got.Spec.ExternalSecrets = nil
	if err := c.Update(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "web", Namespace: "ns"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Name: "web-keys", Namespace: "ns"}, es); err == nil {
		t.Fatal("the ExternalSecret of a removed entry must be deleted")
	}
}

// A Project whose only problem is a Git context that a run cannot deliver (GitSecretUnresolved
// or GitSyncIgnored) still has its ExternalSecrets created and kept in sync; only
// InvalidConfiguration skips them.
func TestProjectGitContextProblemStillReconcilesExternalSecrets(t *testing.T) {
	secretRef := &kubeadpv1alpha1.GitSecretReference{Name: "git"}
	base := func() *kubeadpv1alpha1.Project {
		p := testProject("web")
		p.UID = "pu"
		p.Spec.ExternalSecrets = []kubeadpv1alpha1.ProjectExternalSecret{{
			Name: "keys", StoreRef: kubeadpv1alpha1.ExternalSecretStoreRef{Name: "bao"},
			Data: []kubeadpv1alpha1.ExternalSecretData{{SecretKey: "t", Key: "k"}},
		}}
		return p
	}
	esStore := func(t *testing.T, c client.Client, name string) string {
		t.Helper()
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(ExternalSecretGVK)
		if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "ns"}, u); err != nil {
			t.Fatalf("read ExternalSecret %s: %v", name, err)
		}
		store, _, _ := unstructured.NestedString(u.Object, "spec", "secretStoreRef", "name")
		return store
	}
	for name, mutate := range map[string]func(*kubeadpv1alpha1.Project){
		"GitSecretUnresolved": func(p *kubeadpv1alpha1.Project) {
			p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{{Name: "ctx-git", Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "docs", Git: &kubeadpv1alpha1.GitContext{Repository: "https://git.example.com/team/docs.git", SecretRef: secretRef}}}
		},
		"GitSyncIgnored": func(p *kubeadpv1alpha1.Project) {
			p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{{Name: "ctx-git", Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "docs", Git: &kubeadpv1alpha1.GitContext{Repository: "https://git.example.com/team/docs.git", Sync: &kubeadpv1alpha1.GitSync{Enabled: true}}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			scheme := kubeadpTestScheme(t)
			p := base()
			mutate(p)
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Project{}).WithObjects(p).Build()
			r := &ProjectReconciler{Client: c, Scheme: scheme}
			res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "web", Namespace: "ns"}})
			if err != nil {
				t.Fatal(err)
			}
			if res.RequeueAfter <= 0 {
				t.Fatal("an unsynchronised secret must be polled")
			}
			// The ExternalSecret is created despite the context problem.
			if got := esStore(t, c, "web-keys"); got != "bao" {
				t.Fatalf("ExternalSecret not created despite %s, store = %q", name, got)
			}
			var proj kubeadpv1alpha1.Project
			if err := c.Get(context.Background(), types.NamespacedName{Name: "web", Namespace: "ns"}, &proj); err != nil {
				t.Fatal(err)
			}
			cond := meta.FindStatusCondition(proj.Status.Conditions, ConditionTypeProjectValid)
			if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != name {
				t.Fatalf("condition = %+v, want Valid=False reason=%s", cond, name)
			}
			if len(proj.Status.Secrets) != 1 || proj.Status.Secrets[0].SecretName != "web-keys" {
				t.Fatalf("status.secrets = %+v", proj.Status.Secrets)
			}

			// A change to the entry is propagated: the ExternalSecret is updated.
			proj.Spec.ExternalSecrets[0].StoreRef.Name = "bao2"
			proj.Spec.ExternalSecrets[0].Data = []kubeadpv1alpha1.ExternalSecretData{{SecretKey: "t2", Key: "k2"}}
			if err := c.Update(context.Background(), &proj); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "web", Namespace: "ns"}}); err != nil {
				t.Fatal(err)
			}
			if got := esStore(t, c, "web-keys"); got != "bao2" {
				t.Fatalf("ExternalSecret not updated after the change, store = %q", got)
			}
		})
	}
	t.Run("InvalidConfiguration still skips the secrets", func(t *testing.T) {
		scheme := kubeadpTestScheme(t)
		p := base()
		p.Name = "projects" // reserved: a configuration that cannot be given to Agents
		c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Project{}).WithObjects(p).Build()
		r := &ProjectReconciler{Client: c, Scheme: scheme}
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "projects", Namespace: "ns"}}); err != nil {
			t.Fatal(err)
		}
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(ExternalSecretGVK)
		if err := c.Get(context.Background(), types.NamespacedName{Name: "projects-keys", Namespace: "ns"}, u); !apierrors.IsNotFound(err) {
			t.Fatalf("InvalidConfiguration must not create ExternalSecrets, got %v", err)
		}
		var proj kubeadpv1alpha1.Project
		if err := c.Get(context.Background(), types.NamespacedName{Name: "projects", Namespace: "ns"}, &proj); err != nil {
			t.Fatal(err)
		}
		cond := meta.FindStatusCondition(proj.Status.Conditions, ConditionTypeProjectValid)
		if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "InvalidConfiguration" {
			t.Fatalf("condition = %+v, want Valid=False reason=InvalidConfiguration", cond)
		}
		if len(proj.Status.Secrets) != 0 {
			t.Fatalf("status.secrets = %+v, want none", proj.Status.Secrets)
		}
	})
}

func TestProjectSkillContextExtractionAndValidation(t *testing.T) {
	p := testProject("web")
	p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{
		{
			Name: "notes",
			Type: kubeadpv1alpha1.ContextTypeText,
			Text: "hello",
		},
		{
			Name: "team-skills",
			Type: kubeadpv1alpha1.ContextTypeSkill,
			Skill: &kubeadpv1alpha1.GitSkillSource{
				Repository: "https://example.org/skills.git",
				Ref:        "main",
			},
		},
	}
	if err := validateProject(p); err != nil {
		t.Fatalf("expected valid project, got: %v", err)
	}
	ctxs := projectContexts(p)
	if len(ctxs) != 1 || ctxs[0].Name != "notes" {
		t.Fatalf("projectContexts = %+v, want only non-Skill context", ctxs)
	}
	skills := projectSkills(p)
	if len(skills) != 1 || skills[0].Name != "team-skills" || skills[0].Git.Repository != "https://example.org/skills.git" {
		t.Fatalf("projectSkills = %+v, want extracted skill", skills)
	}

	// Missing skill.repository must fail validation.
	p.Spec.Contexts[1].Skill = &kubeadpv1alpha1.GitSkillSource{}
	if err := validateProject(p); err == nil {
		t.Fatal("expected error for Skill context without repository")
	}
}

func TestApplyProjectHindsightDefaults(t *testing.T) {
	tTrue := true
	tFalse := false
	proj := &kubeadpv1alpha1.ProjectHindsight{
		Enabled:    &tTrue,
		Bank:       "proj-bank",
		Tag:        "proj-tag",
		AutoRecall: &tTrue,
		AutoRetain: &tFalse,
		TurnSync:   &tTrue,
	}
	// Agent with no worker hindsight inherits all project defaults (except bank, which stays on Project).
	merged := ApplyProjectHindsightDefaults(nil, proj)
	if merged == nil || merged.Enabled == nil || !*merged.Enabled || merged.Tag != "proj-tag" ||
		merged.AutoRecall == nil || !*merged.AutoRecall || merged.AutoRetain == nil || *merged.AutoRetain ||
		merged.TurnSync == nil || !*merged.TurnSync {
		t.Fatalf("merged = %+v", merged)
	}

	// Explicit Agent fields take precedence over project defaults.
	agentBase := &kubeadpv1alpha1.WorkerHindsightConfig{
		Enabled: &tFalse,
		Tag:     "agent-tag",
	}
	merged2 := ApplyProjectHindsightDefaults(agentBase, proj)
	if *merged2.Enabled != false || merged2.Tag != "agent-tag" || !*merged2.AutoRecall {
		t.Fatalf("merged2 = %+v", merged2)
	}
}

// Each Project and its repositories map to the bank of the Project. A repository
// shared by Projects with different banks is left out instead of picking one.
func TestApplyProjectsMapsBanksPerProject(t *testing.T) {
	a, b, d := testProject("a", "shared", "only-a"), testProject("b", "shared", "a"), testProject("d", "only-a")
	a.Spec.Hindsight = &kubeadpv1alpha1.ProjectHindsight{Bank: "bank-a"}
	d.Spec.Hindsight = &kubeadpv1alpha1.ProjectHindsight{Bank: "bank-a"}
	agent := testProjectAgent("a", "b", "d")
	loaded := map[string]*kubeadpv1alpha1.Project{"a": a, "b": b, "d": d}
	got := projectBankMap(agentProjects(agent), loaded)
	want := map[string]string{
		"a": "bank-a", "b": "b", "d": "bank-a", "only-a": "bank-a",
		// A key names its Project, so a shared repository has a bank too.
		"a/a": "bank-a", "a/shared": "bank-a", "a/only-a": "bank-a",
		"b/b": "b", "b/shared": "b", "b/a": "b",
		"d/d": "bank-a", "d/only-a": "bank-a",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("banks = %v, want %v", got, want)
	}
}

// reconcileProjectCondition reconciles a single Project and returns its Valid condition.
func reconcileProjectCondition(t *testing.T, p *kubeadpv1alpha1.Project) *metav1.Condition {
	t.Helper()
	scheme := kubeadpTestScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Project{}).WithObjects(p).Build()
	r := &ProjectReconciler{Client: c, Scheme: scheme}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: p.Namespace, Name: p.Name}}); err != nil {
		t.Fatal(err)
	}
	var got kubeadpv1alpha1.Project
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: p.Namespace, Name: p.Name}, &got); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, ConditionTypeProjectValid)
	if cond == nil {
		t.Fatal("no Valid condition")
	}
	return cond
}

func projectGitContextRepo(repo, secret string) kubeadpv1alpha1.ProjectRepo {
	r := kubeadpv1alpha1.ProjectRepo{Name: "lib", Git: kubeadpv1alpha1.GitContext{Repository: repo}}
	if secret != "" {
		r.Git.SecretRef = &kubeadpv1alpha1.GitSecretReference{Name: secret}
	}
	return r
}

// The Valid condition of a Project: a Git context is valid when a repository under spec.repos
// reads its host with its Secret, and the reasons of the other cases name the context and the
// remedy.
func TestProjectGitContextValidity(t *testing.T) {
	secretRef := func(secret string) *kubeadpv1alpha1.GitSecretReference {
		return &kubeadpv1alpha1.GitSecretReference{Name: secret}
	}
	gitCtx := func(repo, secret string) kubeadpv1alpha1.ContextItem {
		item := kubeadpv1alpha1.ContextItem{Name: "ctx-git", Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "docs", Git: &kubeadpv1alpha1.GitContext{Repository: repo}}
		if secret != "" {
			item.Git.SecretRef = secretRef(secret)
		}
		return item
	}
	for name, tc := range map[string]struct {
		project    *kubeadpv1alpha1.Project
		wantValid  bool
		wantReason string
		wantSubs   []string
	}{
		"a repository reads the host with the Secret": {
			project: func() *kubeadpv1alpha1.Project {
				p := testProject("web")
				p.Spec.Repos = []kubeadpv1alpha1.ProjectRepo{projectGitContextRepo("https://git.example.com/team/lib.git", "git")}
				p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{gitCtx("https://git.example.com/team/docs.git", "git")}
				return p
			}(),
			wantValid: true,
		},
		"a wrong Secret": {
			project: func() *kubeadpv1alpha1.Project {
				p := testProject("web")
				p.Spec.Repos = []kubeadpv1alpha1.ProjectRepo{projectGitContextRepo("https://git.example.com/team/lib.git", "other")}
				p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{gitCtx("https://git.example.com/team/docs.git", "git")}
				return p
			}(),
			wantValid:  false,
			wantReason: "GitSecretUnresolved",
			wantSubs:   []string{`"ctx-git"`, `host "git.example.com"`, `Secret "git"`, "add the repository to spec.repos of the Project, or remove the secretRef"},
		},
		"a wrong host": {
			project: func() *kubeadpv1alpha1.Project {
				p := testProject("web")
				p.Spec.Repos = []kubeadpv1alpha1.ProjectRepo{projectGitContextRepo("https://other.example.com/team/lib.git", "git")}
				p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{gitCtx("https://git.example.com/team/docs.git", "git")}
				return p
			}(),
			wantValid:  false,
			wantReason: "GitSecretUnresolved",
			wantSubs:   []string{`"ctx-git"`, `host "git.example.com"`, `Secret "git"`, "or remove the secretRef"},
		},
		"no repositories": {
			project: func() *kubeadpv1alpha1.Project {
				p := testProject("web")
				p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{gitCtx("https://git.example.com/team/docs.git", "git")}
				return p
			}(),
			wantValid:  false,
			wantReason: "GitSecretUnresolved",
			wantSubs:   []string{`"ctx-git"`, `Secret "git"`, "add the repository to spec.repos of the Project, or remove the secretRef"},
		},
		"no secretRef": {
			project: func() *kubeadpv1alpha1.Project {
				p := testProject("web")
				p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{gitCtx("https://git.example.com/team/docs.git", "")}
				return p
			}(),
			wantValid: true,
		},
		"a sync of a context": {
			project: func() *kubeadpv1alpha1.Project {
				p := testProject("web")
				p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{gitCtx("https://git.example.com/team/docs.git", "")}
				p.Spec.Contexts[0].Git.Sync = &kubeadpv1alpha1.GitSync{Enabled: true}
				return p
			}(),
			wantValid:  false,
			wantReason: "GitSyncIgnored",
			wantSubs:   []string{`"ctx-git"`, "spec.repos", "once when it starts", "or remove the sync"},
		},
		"the Secret before the sync": {
			project: func() *kubeadpv1alpha1.Project {
				p := testProject("web")
				p.Spec.Contexts = []kubeadpv1alpha1.ContextItem{gitCtx("https://git.example.com/team/docs.git", "git")}
				p.Spec.Contexts[0].Git.Sync = &kubeadpv1alpha1.GitSync{Enabled: true}
				return p
			}(),
			wantValid:  false,
			wantReason: "GitSecretUnresolved",
		},
	} {
		t.Run(name, func(t *testing.T) {
			cond := reconcileProjectCondition(t, tc.project)
			if cond.Status == metav1.ConditionTrue != tc.wantValid {
				t.Fatalf("condition = %+v, want valid=%v", cond, tc.wantValid)
			}
			if tc.wantReason != "" && cond.Reason != tc.wantReason {
				t.Fatalf("reason = %q, want %q", cond.Reason, tc.wantReason)
			}
			for _, sub := range tc.wantSubs {
				if !strings.Contains(cond.Message, sub) {
					t.Errorf("message %q lacks %q", cond.Message, sub)
				}
			}
		})
	}
}

// A Project whose name is a folder of an earlier release in the workspace is refused.
func TestReservedProjectNames(t *testing.T) {
	for _, name := range []string{"projects", "sessions"} {
		if err := validateProject(testProject(name, "api")); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := validateProject(testProject("jobs", "api")); err != nil {
		t.Error(err)
	}
}
