// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func str() apiextensionsv1.JSONSchemaProps { return apiextensionsv1.JSONSchemaProps{Type: "string"} }
func arr() apiextensionsv1.JSONSchemaProps { return apiextensionsv1.JSONSchemaProps{Type: "array"} }
func boo() apiextensionsv1.JSONSchemaProps { return apiextensionsv1.JSONSchemaProps{Type: "boolean"} }
func obj(p map[string]apiextensionsv1.JSONSchemaProps) apiextensionsv1.JSONSchemaProps {
	return apiextensionsv1.JSONSchemaProps{Type: "object", Properties: p}
}

// specSchema wraps the given properties as the CRD's spec schema.
func specSchema(props map[string]apiextensionsv1.JSONSchemaProps) *apiextensionsv1.JSONSchemaProps {
	s := obj(props)
	return &s
}

func crd(name string, specProps map[string]apiextensionsv1.JSONSchemaProps) *apiextensionsv1.CustomResourceDefinition {
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{
				{
					Name:   "v1alpha1",
					Served: true,
					Schema: &apiextensionsv1.CustomResourceValidation{
						OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
							Type:       "object",
							Properties: map[string]apiextensionsv1.JSONSchemaProps{"spec": obj(specProps)},
						},
					},
				},
			},
		},
	}
}

// oldAgentSpec is the schema of the 2026.12.1 agents CRD, which still carries the
// fields that 2026.12.2 removes.
func oldAgentSpec() map[string]apiextensionsv1.JSONSchemaProps {
	return map[string]apiextensionsv1.JSONSchemaProps{
		"teamRef":            obj(map[string]apiextensionsv1.JSONSchemaProps{"name": str()}),
		"engine":             str(),
		"sessions":           obj(nil),
		"orchestrator":       obj(map[string]apiextensionsv1.JSONSchemaProps{"instructions": obj(map[string]apiextensionsv1.JSONSchemaProps{"sessionsFrom": str()})}),
		"role":               str(),
		"executorImage":      str(),
		"serviceAccountName": str(),
		"contexts":           arr(),
		"skills":             arr(),
		"worker": obj(map[string]apiextensionsv1.JSONSchemaProps{
			"defaultEngine": str(),
			"sandbox":       obj(nil),
			"remoteControl": obj(nil),
		}),
	}
}

func newAgentSpec() map[string]apiextensionsv1.JSONSchemaProps {
	return map[string]apiextensionsv1.JSONSchemaProps{
		"teamRef":      obj(map[string]apiextensionsv1.JSONSchemaProps{"name": str()}),
		"engine":       str(),
		"sessions":     obj(nil),
		"orchestrator": obj(map[string]apiextensionsv1.JSONSchemaProps{"instructions": obj(nil)}),
		"worker":       obj(map[string]apiextensionsv1.JSONSchemaProps{"gcMaxAgeDays": str()}),
		"hosts":        arr(),
	}
}

func oldCRDs() []client.Object {
	return []client.Object{
		crd("agents.kubeadp.io", oldAgentSpec()),
		crd("agenttemplates.kubeadp.io", oldAgentSpec()),
		crd("kubeadpconfigs.kubeadp.io", map[string]apiextensionsv1.JSONSchemaProps{
			"agentDefaults":  obj(map[string]apiextensionsv1.JSONSchemaProps{"engine": str()}),
			"workerDefaults": obj(map[string]apiextensionsv1.JSONSchemaProps{"defaultEngine": str()}),
		}),
		crd("agentsessions.kubeadp.io", map[string]apiextensionsv1.JSONSchemaProps{
			"model": str(), "sandbox": boo(),
			"grants": obj(map[string]apiextensionsv1.JSONSchemaProps{"serviceAccount": str(), "team": str(), "roPaths": arr()}),
		}),
		crd("cronjobs.kubeadp.io", map[string]apiextensionsv1.JSONSchemaProps{
			"jobTemplate": obj(map[string]apiextensionsv1.JSONSchemaProps{"spec": obj(map[string]apiextensionsv1.JSONSchemaProps{"model": str()})}),
		}),
		crd("jobs.kubeadp.io", map[string]apiextensionsv1.JSONSchemaProps{
			"agentRef":    obj(map[string]apiextensionsv1.JSONSchemaProps{"name": str()}),
			"templateRef": obj(map[string]apiextensionsv1.JSONSchemaProps{"name": str()}),
		}),
		crd("projects.kubeadp.io", map[string]apiextensionsv1.JSONSchemaProps{"repos": arr(), "contexts": arr()}),
		crd("teams.kubeadp.io", nil),
		crd("a2apolicies.kubeadp.io", nil),
	}
}

// runner builds a preflightRunner whose client holds only CRDs and a Team; per-object
// checks are invoked directly so the fake client never manipulates unstructured items.
func runner(t *testing.T, withTeam bool) *preflightRunner {
	t.Helper()
	objs := oldCRDs()
	if withTeam {
		objs = append(objs, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"}})
	}
	c := fake.NewClientBuilder().WithScheme(preflightScheme).WithObjects(objs...).Build()
	return &preflightRunner{ctx: context.Background(), c: c, logger: testInitLogger(&bytes.Buffer{}, "preflight")}
}

func runPreflightForTest(t *testing.T, objs ...client.Object) []preflightFinding {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(preflightScheme).WithObjects(objs...).Build()
	var buf bytes.Buffer
	findings, err := runPreflight(context.Background(), c, testInitLogger(&buf, "preflight"))
	if err != nil {
		t.Fatalf("runPreflight returned an internal error: %v", err)
	}
	return findings
}

func uns(kind, ns, name string, spec map[string]interface{}) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: "kubeadp.io", Version: "v1alpha1", Kind: kind})
	u.SetNamespace(ns)
	u.SetName(name)
	if spec != nil {
		u.Object["spec"] = spec
	}
	return u
}

func hostItem(name string, over map[string]interface{}) *unstructured.Unstructured {
	s := map[string]interface{}{
		"teamRef": map[string]interface{}{"name": "alpha"},
		"engine":  "opencode",
	}
	for k, v := range over {
		s[k] = v
	}
	return uns("Agent", "default", name, s)
}

func messages(findings []preflightFinding) []string {
	var out []string
	for _, f := range findings {
		out = append(out, f.msg)
	}
	return out
}

func blockingOnly(findings []preflightFinding) []string {
	var out []string
	for _, f := range findings {
		if f.blocking {
			out = append(out, f.msg)
		}
	}
	return out
}

func warningOnly(findings []preflightFinding) []string {
	var out []string
	for _, f := range findings {
		if !f.blocking {
			out = append(out, f.msg)
		}
	}
	return out
}

func hasSub(msgs []string, sub string) bool {
	for _, m := range msgs {
		if strings.Contains(m, sub) {
			return true
		}
	}
	return false
}

// --- integration: CRD presence and end-to-end with empty resources ---

func TestRunPreflight_FreshInstall(t *testing.T) {
	findings := runPreflightForTest(t)
	if len(findings) != 0 {
		t.Fatalf("expected fresh install to report nothing, got: %v", messages(findings))
	}
}

func TestRunPreflight_MissingAndOutdatedCRDs(t *testing.T) {
	// agents CRD present but without teamRef (outdated) and the new CRDs missing.
	findings := runPreflightForTest(t, crd("agents.kubeadp.io", map[string]apiextensionsv1.JSONSchemaProps{"engine": str()}))
	b := blockingOnly(findings)
	if !hasSub(b, "missing CRD") {
		t.Errorf("expected missing CRD finding, got: %v", b)
	}
	if !hasSub(b, "outdated") {
		t.Errorf("expected outdated agents CRD finding, got: %v", b)
	}
}

func TestRunPreflight_CRDsPresentNoResources_Passes(t *testing.T) {
	objs := oldCRDs()
	objs = append(objs, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"}})
	findings := runPreflightForTest(t, objs...)
	if len(blockingOnly(findings)) != 0 {
		t.Fatalf("expected no blocking findings with CRDs present and no resources, got: %v", blockingOnly(findings))
	}
}

// The whole command against an API that serves every kind: the per-object tests
// do not show that the objects are found at all. The scheme knows no kubeadp
// types, so the client serves the objects with their removed fields.
func TestRunPreflight_ChecksEveryKind(t *testing.T) {
	named := func(n string) map[string]interface{} { return map[string]interface{}{"name": n} }
	good := []client.Object{
		uns("Team", "default", "alpha", nil),
		hostItem("agent", nil),
		uns("AgentTemplate", "default", "template", map[string]interface{}{"engine": "opencode"}),
		uns("KubeadpConfig", "", "cluster", map[string]interface{}{"agentDefaults": map[string]interface{}{"engine": "opencode"}}),
		uns("AgentSession", "default", "session", map[string]interface{}{"model": "m"}),
		uns("CronJob", "default", "cron", map[string]interface{}{"jobTemplate": map[string]interface{}{"spec": map[string]interface{}{"model": "m"}}}),
		uns("Job", "default", "job", map[string]interface{}{"agentRef": named("agent")}),
		uns("Project", "default", "project", nil),
	}
	bad := []client.Object{
		uns("Agent", "default", "agent", map[string]interface{}{"engine": "opencode"}),
		uns("AgentTemplate", "default", "template", map[string]interface{}{"skills": []interface{}{named("s")}}),
		uns("KubeadpConfig", "", "cluster", map[string]interface{}{"workerDefaults": map[string]interface{}{"defaultEngine": "opencode"}}),
		uns("AgentSession", "default", "session", map[string]interface{}{"model": "m", "grants": map[string]interface{}{"serviceAccount": true}}),
		uns("CronJob", "default", "cron", map[string]interface{}{}),
		uns("Job", "default", "job", map[string]interface{}{"templateRef": named("template")}),
		uns("Project", "default", "sessions", nil),
	}
	run := func(funcs interceptor.Funcs, objs []client.Object) ([]preflightFinding, error) {
		scheme := runtime.NewScheme()
		if err := apiextensionsv1.AddToScheme(scheme); err != nil {
			t.Fatal(err)
		}
		for _, kind := range []string{"Agent", "AgentTemplate", "KubeadpConfig", "AgentSession", "CronJob", "Job", "Project", "Team"} {
			gvk := schema.GroupVersionKind{Group: "kubeadp.io", Version: "v1alpha1", Kind: kind}
			scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
			gvk.Kind += "List"
			scheme.AddKnownTypeWithName(gvk, &unstructured.UnstructuredList{})
		}
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(oldCRDs(), objs...)...).WithInterceptorFuncs(funcs).Build()
		return runPreflight(context.Background(), c, testInitLogger(&bytes.Buffer{}, "preflight"))
	}

	findings, err := run(interceptor.Funcs{}, good)
	if err != nil || len(findings) != 0 {
		t.Fatalf("objects in good order: %v, %v", messages(findings), err)
	}
	findings, err = run(interceptor.Funcs{}, bad)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range bad {
		kind := o.GetObjectKind().GroupVersionKind().Kind
		if !hasSub(blockingOnly(findings), objName(kind, o.GetNamespace(), o.GetName())) {
			t.Errorf("no blocking finding for the %s: %v", kind, messages(findings))
		}
	}

	refused := interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if list.GetObjectKind().GroupVersionKind().Kind == "CronJobList" {
			return errors.New("forbidden")
		}
		return c.List(ctx, list, opts...)
	}}
	if _, err = run(refused, good); err == nil || !strings.Contains(err.Error(), "check cronjobs: forbidden") {
		t.Fatalf("a kind that cannot be read must fail the check: %v", err)
	}
}

// --- Agents / templates ---

func TestPreflight_AgentTeamRef(t *testing.T) {
	p := runner(t, true)
	dropped := map[string]bool{}
	schema := specSchema(oldAgentSpec())

	p.checkHostObject("Agent", schema, uns("Agent", "default", "no-ref", map[string]interface{}{"engine": "opencode"}), true, dropped)
	p.checkHostObject("Agent", schema, uns("Agent", "default", "missing-team", map[string]interface{}{"teamRef": map[string]interface{}{"name": "ghost"}, "engine": "opencode"}), true, dropped)
	p.checkHostObject("Agent", schema, hostItem("valid", nil), true, dropped)

	b := blockingOnly(p.findings)
	if !hasSub(b, "default/no-ref: spec.teamRef is missing") {
		t.Errorf("expected missing teamRef, got: %v", b)
	}
	if !hasSub(b, `default/missing-team: references missing Team "ghost"`) {
		t.Errorf("expected missing Team, got: %v", b)
	}
	if hasSub(b, "default/valid") {
		t.Errorf("did not expect valid agent to be flagged, got: %v", b)
	}
}

func TestPreflight_AutoMigrationWarnings(t *testing.T) {
	p := runner(t, true)
	schema := specSchema(oldAgentSpec())
	dropped := map[string]bool{}
	for _, item := range []*unstructured.Unstructured{
		hostItem("role", map[string]interface{}{"role": "worker"}),
		hostItem("exec", map[string]interface{}{"executorImage": "img"}),
		hostItem("svc", map[string]interface{}{"serviceAccountName": "legacy"}),
	} {
		p.checkHostObject("Agent", schema, item, true, dropped)
	}
	w := warningOnly(p.findings)
	for _, sub := range []string{"spec.role", "spec.executorImage", "spec.serviceAccountName"} {
		if !hasSub(w, sub) {
			t.Errorf("expected warning mentioning %s, got: %v", sub, w)
		}
	}
	if len(blockingOnly(p.findings)) != 0 {
		t.Errorf("removed-field migrations must not block, got: %v", blockingOnly(p.findings))
	}
}

func TestPreflight_DefaultEngineNoEngine_Blocking(t *testing.T) {
	de := func(kind string, withTeam bool) *preflightRunner {
		p := runner(t, withTeam)
		schema := specSchema(oldAgentSpec())
		over := map[string]interface{}{"engine": "", "worker": map[string]interface{}{"defaultEngine": "claude-code"}}
		p.checkHostObject(kind, schema, uns(kind, "default", "de", over), withTeam, map[string]bool{})
		return p
	}
	for _, kind := range []string{"Agent", "AgentTemplate"} {
		p := de(kind, kind == "Agent")
		if !hasSub(blockingOnly(p.findings), "spec.worker.defaultEngine") {
			t.Errorf("expected defaultEngine blocking finding for %s, got: %v", kind, blockingOnly(p.findings))
		}
	}
}

func TestPreflight_BothSessionsAndOrchestrator_Blocking(t *testing.T) {
	p := runner(t, true)
	schema := specSchema(oldAgentSpec())
	item := hostItem("both", map[string]interface{}{
		"sessions":     map[string]interface{}{"a2a": map[string]interface{}{}},
		"orchestrator": map[string]interface{}{"a2a": map[string]interface{}{}},
	})
	p.checkHostObject("Agent", schema, item, true, map[string]bool{})
	b := blockingOnly(p.findings)
	if !hasSub(b, "both spec.sessions and spec.orchestrator") {
		t.Errorf("expected both-sessions-orchestrator finding, got: %v", b)
	}
}

func TestPreflight_HostMovedSettings_Blocking(t *testing.T) {
	p := runner(t, true)
	schema := specSchema(oldAgentSpec())
	dropped := map[string]bool{}
	items := []*unstructured.Unstructured{
		hostItem("ctx", map[string]interface{}{"contexts": []interface{}{map[string]interface{}{"type": "Text"}}}),
		hostItem("sk", map[string]interface{}{"skills": []interface{}{map[string]interface{}{}}}),
		hostItem("sb", map[string]interface{}{"worker": map[string]interface{}{"sandbox": map[string]interface{}{"roPaths": []interface{}{"/data"}}}}),
		hostItem("rc", map[string]interface{}{"worker": map[string]interface{}{"remoteControl": map[string]interface{}{"enabled": true}}}),
		hostItem("sf", map[string]interface{}{"orchestrator": map[string]interface{}{"instructions": map[string]interface{}{"sessionsFrom": "x"}}}),
	}
	for _, it := range items {
		p.checkHostObject("Agent", schema, it, true, dropped)
	}
	b := blockingOnly(p.findings)
	for _, sub := range []string{"spec.contexts", "spec.skills", "spec.worker.sandbox", "spec.worker.remoteControl", "spec.orchestrator.instructions.sessionsFrom"} {
		if !hasSub(b, sub) {
			t.Errorf("expected blocking finding for %s, got: %v", sub, b)
		}
	}
}

// --- KubeadpConfig ---

func TestPreflight_KubeadpConfigDefaultEngine_Blocking(t *testing.T) {
	p := runner(t, false)
	schema := specSchema(map[string]apiextensionsv1.JSONSchemaProps{
		"agentDefaults":  obj(map[string]apiextensionsv1.JSONSchemaProps{"engine": str()}),
		"workerDefaults": obj(map[string]apiextensionsv1.JSONSchemaProps{"defaultEngine": str()}),
	})
	item := uns("KubeadpConfig", "", "cluster", map[string]interface{}{
		"workerDefaults": map[string]interface{}{"defaultEngine": "antigravity"},
	})
	p.checkKubeadpConfigObject("cluster", schema, item, map[string]bool{})
	b := blockingOnly(p.findings)
	if !hasSub(b, "spec.workerDefaults.defaultEngine") {
		t.Errorf("expected KubeadpConfig defaultEngine finding, got: %v", b)
	}
}

// --- AgentSessions ---

func TestPreflight_AgentSessionChecks(t *testing.T) {
	p := runner(t, false)
	schema := specSchema(map[string]apiextensionsv1.JSONSchemaProps{
		"model": str(), "sandbox": boo(),
		"grants": obj(map[string]apiextensionsv1.JSONSchemaProps{"serviceAccount": str(), "team": str(), "roPaths": arr()}),
	})
	dropped := map[string]bool{}
	p.checkAgentSessionObject("default", "sa", schema, uns("AgentSession", "default", "sa", map[string]interface{}{"model": "m", "grants": map[string]interface{}{"serviceAccount": true}}), dropped)
	p.checkAgentSessionObject("default", "team", schema, uns("AgentSession", "default", "team", map[string]interface{}{"model": "m", "grants": map[string]interface{}{"team": map[string]interface{}{"name": "x"}}}), dropped)
	p.checkAgentSessionObject("default", "nope", schema, uns("AgentSession", "default", "nope", map[string]interface{}{"grants": map[string]interface{}{"roPaths": []interface{}{"/a"}}, "sandbox": false}), dropped)
	p.checkAgentSessionObject("default", "nomodel", schema, uns("AgentSession", "default", "nomodel", map[string]interface{}{}), dropped)

	for _, sub := range []string{"spec.grants.serviceAccount", "spec.grants.team", "spec.grants is set but spec.sandbox is false"} {
		if !hasSub(blockingOnly(p.findings), sub) {
			t.Errorf("expected blocking finding for %s, got: %v", sub, blockingOnly(p.findings))
		}
	}
	if !hasSub(warningOnly(p.findings), "spec.model is not set") {
		t.Errorf("expected model warning, got: %v", warningOnly(p.findings))
	}
}

// --- CronJobs ---

func TestPreflight_CronJobWithoutModel_Blocking(t *testing.T) {
	p := runner(t, false)
	item := uns("CronJob", "default", "cj", map[string]interface{}{
		"jobTemplate": map[string]interface{}{"spec": map[string]interface{}{"agentRef": map[string]interface{}{"name": "a"}}},
	})
	p.checkCronJobObject("default", "cj", item)
	b := blockingOnly(p.findings)
	if !hasSub(b, "spec.jobTemplate.spec.model") {
		t.Errorf("expected CronJob model finding, got: %v", b)
	}
}

// --- Jobs ---

func TestPreflight_JobTemplateRefNoAgentRef_Blocking(t *testing.T) {
	p := runner(t, false)
	schema := specSchema(map[string]apiextensionsv1.JSONSchemaProps{
		"agentRef":    obj(map[string]apiextensionsv1.JSONSchemaProps{"name": str()}),
		"templateRef": obj(map[string]apiextensionsv1.JSONSchemaProps{"name": str()}),
	})
	item := uns("Job", "default", "j1", map[string]interface{}{"templateRef": map[string]interface{}{"name": "tpl"}})
	p.checkJobObject("default", "j1", schema, item, map[string]bool{})
	b := blockingOnly(p.findings)
	if !hasSub(b, "spec.templateRef is set without spec.agentRef") {
		t.Errorf("expected templateRef finding, got: %v", b)
	}
}

// --- Projects ---

func TestPreflight_ProjectReservedName_Blocking(t *testing.T) {
	for _, name := range []string{"projects", "sessions"} {
		p := runner(t, false)
		p.checkProjectObject("default", name, uns("Project", "default", name, map[string]interface{}{"repos": []interface{}{}}))
		if !hasSub(blockingOnly(p.findings), "reserved name") {
			t.Errorf("expected reserved-name finding for %q, got: %v", name, blockingOnly(p.findings))
		}
	}
}

func TestPreflight_ProjectGitContextNotCovered_Blocking(t *testing.T) {
	p := runner(t, false)
	item := uns("Project", "default", "p1", map[string]interface{}{
		"contexts": []interface{}{
			map[string]interface{}{
				"type": "Git",
				"git":  map[string]interface{}{"repository": "https://github.com/org/repo.git", "secretRef": map[string]interface{}{"name": "cred"}},
			},
		},
		"repos": []interface{}{
			map[string]interface{}{"name": "other", "git": map[string]interface{}{"repository": "https://github.com/org/other.git"}},
		},
	})
	p.checkProjectObject("default", "p1", item)
	b := blockingOnly(p.findings)
	if !hasSub(b, "no repository under spec.repos reads this host") {
		t.Errorf("expected uncovered Git context finding, got: %v", b)
	}
}

func TestPreflight_ProjectGitContextCovered_Passes(t *testing.T) {
	p := runner(t, false)
	item := uns("Project", "default", "p1", map[string]interface{}{
		"contexts": []interface{}{
			map[string]interface{}{
				"type": "Git",
				"git":  map[string]interface{}{"repository": "https://github.com/org/repo.git", "secretRef": map[string]interface{}{"name": "cred"}},
			},
		},
		"repos": []interface{}{
			map[string]interface{}{"name": "repo", "git": map[string]interface{}{"repository": "https://github.com/org/repo.git", "secretRef": map[string]interface{}{"name": "cred"}}},
		},
	})
	p.checkProjectObject("default", "p1", item)
	b := blockingOnly(p.findings)
	if hasSub(b, "no repository under spec.repos reads this host") {
		t.Errorf("did not expect uncovered-context finding, got: %v", b)
	}
}

// --- new CRDs already applied: dropped fields no longer readable ---

func TestPreflight_NewCRDsApplied(t *testing.T) {
	// Good-order install: objects migrated, nothing lingers.
	p := runner(t, true)
	hostSchema := specSchema(newAgentSpec())
	dropped := map[string]bool{}
	p.checkHostObject("Agent", hostSchema, hostItem("ok", nil), true, dropped)
	p.checkKubeadpConfigObject("cluster", specSchema(map[string]apiextensionsv1.JSONSchemaProps{"agentDefaults": obj(map[string]apiextensionsv1.JSONSchemaProps{"engine": str()})}), uns("KubeadpConfig", "", "cluster", map[string]interface{}{}), dropped)
	p.checkAgentSessionObject("default", "s", specSchema(map[string]apiextensionsv1.JSONSchemaProps{"model": str(), "sandbox": boo(), "grants": obj(map[string]apiextensionsv1.JSONSchemaProps{"roPaths": arr()})}), uns("AgentSession", "default", "s", map[string]interface{}{"model": "m"}), dropped)
	p.checkJobObject("default", "j", specSchema(map[string]apiextensionsv1.JSONSchemaProps{"agentRef": obj(map[string]apiextensionsv1.JSONSchemaProps{"name": str()})}), uns("Job", "default", "j", map[string]interface{}{"agentRef": map[string]interface{}{"name": "a"}}), dropped)
	if len(p.findings) != 0 {
		t.Fatalf("new-CRD good-order install must not report findings, got: %v", messages(p.findings))
	}

	// An Agent whose managedFields still records the dropped defaultEngine warns only.
	p2 := runner(t, true)
	u := hostItem("halfforgotten", map[string]interface{}{"engine": ""})
	u.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager:   "kubectl",
		Operation: metav1.ManagedFieldsOperationApply,
		FieldsV1:  &metav1.FieldsV1{Raw: []byte(`{"f:spec":{"f:worker":{"f:defaultEngine":{}}}}`)},
	}})
	p2.checkHostObject("Agent", hostSchema, u, true, map[string]bool{})
	if len(blockingOnly(p2.findings)) != 0 {
		t.Fatalf("managedFields remnant must not block, got: %v", blockingOnly(p2.findings))
	}
	if !hasSub(warningOnly(p2.findings), "spec.worker.defaultEngine was set") {
		t.Errorf("expected managedFields warning about defaultEngine, got: %v", warningOnly(p2.findings))
	}
}

func TestPreflight_ManagedFieldsJobTemplateRef_Warns(t *testing.T) {
	p := runner(t, false)
	schema := specSchema(map[string]apiextensionsv1.JSONSchemaProps{"agentRef": obj(map[string]apiextensionsv1.JSONSchemaProps{"name": str()})})
	u := uns("Job", "default", "old", map[string]interface{}{})
	u.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager:   "kubectl",
		Operation: metav1.ManagedFieldsOperationApply,
		FieldsV1:  &metav1.FieldsV1{Raw: []byte(`{"f:spec":{"f:templateRef":{"f:name":{}}}}`)},
	}})
	p.checkJobObject("default", "old", schema, u, map[string]bool{})
	if len(blockingOnly(p.findings)) != 0 {
		t.Fatalf("managedFields templateRef remnant must not block, got: %v", blockingOnly(p.findings))
	}
	if !hasSub(warningOnly(p.findings), "spec.templateRef was set") {
		t.Errorf("expected managedFields templateRef warning, got: %v", warningOnly(p.findings))
	}
}
