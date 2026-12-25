// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func ptrTo[T any](v T) *T { return &v }

func names[T any](items []T, name func(T) string) string {
	var out []string
	for _, item := range items {
		out = append(out, name(item))
	}
	return strings.Join(out, " ")
}

func TestCheckTemplate(t *testing.T) {
	antigravity, opencode := v1.AgentEngineAntigravity, v1.AgentEngineOpenCode
	tests := []struct {
		name  string
		agent v1.AgentSpec
		tmpl  v1.AgentTemplateSpec
		want  string
	}{
		{"same engine", v1.AgentSpec{Engine: &antigravity}, v1.AgentTemplateSpec{Engine: &antigravity}, ""},
		{"engine of the template", v1.AgentSpec{}, v1.AgentTemplateSpec{Engine: &antigravity}, ""},
		{"other engine", v1.AgentSpec{Engine: &opencode}, v1.AgentTemplateSpec{Engine: &antigravity}, "EngineMismatch"},
		{"a template without an engine is for the default one", v1.AgentSpec{Engine: &antigravity}, v1.AgentTemplateSpec{}, "EngineMismatch"},
		{"different hosts allowed", v1.AgentSpec{Hosts: []v1.AgentHost{v1.AgentHostSessions}}, v1.AgentTemplateSpec{Hosts: []v1.AgentHost{v1.AgentHostJobs}}, ""},
		{"hosts of the template", v1.AgentSpec{}, v1.AgentTemplateSpec{Hosts: []v1.AgentHost{v1.AgentHostSessions}}, ""},
		{"worker settings, sessions template allowed", v1.AgentSpec{Worker: &v1.WorkerConfig{}}, v1.AgentTemplateSpec{Hosts: []v1.AgentHost{v1.AgentHostSessions}}, ""},
		{"own team", v1.AgentSpec{TeamRef: &v1.TeamReference{Name: "a"}}, v1.AgentTemplateSpec{TeamRef: &v1.TeamReference{Name: "a"}}, ""},
		{"other team", v1.AgentSpec{TeamRef: &v1.TeamReference{Name: "b"}}, v1.AgentTemplateSpec{TeamRef: &v1.TeamReference{Name: "a"}}, "OtherTeam"},
		{"own project", v1.AgentSpec{Projects: []v1.ProjectReference{{Name: "x"}, {Name: "p"}}}, v1.AgentTemplateSpec{ProjectRef: &v1.ProjectReference{Name: "p"}}, ""},
		{"other project", v1.AgentSpec{Projects: []v1.ProjectReference{{Name: "x"}}}, v1.AgentTemplateSpec{ProjectRef: &v1.ProjectReference{Name: "p"}}, "OtherProject"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ""
			if p := checkTemplate(&v1.Agent{Spec: tt.agent}, &v1.AgentTemplate{Spec: tt.tmpl}, nil); p != nil {
				got = p.Reason
			}
			if got != tt.want {
				t.Fatalf("reason = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNamedListsAreCombined(t *testing.T) {
	agent := &v1.Agent{Spec: v1.AgentSpec{
		TemplateRef: &v1.AgentTemplateReference{Name: "t", Omit: []string{"unwanted", "pkg-c"}},
		Credentials: []v1.Credential{{Name: "mine", Env: ptrTo("API_KEY")}, {Name: "shared"}},
		Plugins:     []v1.PluginSpec{{Name: "@org/pkg-a@2.0.0"}},
		ExtraPorts:  []v1.ExtraPort{{Name: "web", Port: 3000}},
	}}
	tmpl := &v1.AgentTemplate{Spec: v1.AgentTemplateSpec{
		Credentials: []v1.Credential{{Name: "base"}, {Name: "other-key", Env: ptrTo("API_KEY")}, {Name: "shared"}, {Name: "unwanted"}},
		Plugins:     []v1.PluginSpec{{Name: "@org/pkg-a@1.0.0"}, {Name: "pkg-b"}, {Name: "pkg-c@3"}},
		ExtraPorts:  []v1.ExtraPort{{Name: "app", Port: 3000}, {Name: "ide", Port: 8080}},
		Skills:      []v1.SkillSource{{Name: "s"}},
	}}
	cfg := MergeAgentWithTemplate(agent, tmpl)
	for _, tt := range []struct{ what, got, want string }{
		{"credentials", names(cfg.credentials, func(c v1.Credential) string { return c.Name }), "base mine shared"},
		{"plugins", names(cfg.plugins, func(p v1.PluginSpec) string { return p.Name }), "pkg-b @org/pkg-a@2.0.0"},
		{"ports", names(cfg.extraPorts, func(p v1.ExtraPort) string { return p.Name }), "ide web"},
		{"skills", names(cfg.skills, func(s v1.SkillSource) string { return s.Name }), "s"},
	} {
		if tt.got != tt.want {
			t.Errorf("%s = %q, want %q", tt.what, tt.got, tt.want)
		}
	}
}

func TestOwnEngineConfigurationReplacesBothFormsOfTheTemplate(t *testing.T) {
	agent := &v1.Agent{Spec: v1.AgentSpec{Config: &runtime.RawExtension{Raw: []byte(`{"model":"a"}`)}}}
	tmpl := &v1.AgentTemplate{Spec: v1.AgentTemplateSpec{ConfigRef: &v1.OpenCodeConfigSource{}}}
	if cfg := MergeAgentWithTemplate(agent, tmpl); cfg.configRef != nil || cfg.config == nil {
		t.Fatalf("config = %v, configRef = %v", cfg.config, cfg.configRef)
	}
}

func TestMountsOfOneVolumeAtSeveralPathsAreKept(t *testing.T) {
	got := mergeVolumeMounts([]corev1.VolumeMount{{Name: "own", MountPath: "/own"}},
		[]corev1.VolumeMount{{Name: "data", MountPath: "/a"}, {Name: "data", MountPath: "/b"}})
	if len(got) != 3 {
		t.Fatalf("mounts = %v", got)
	}
}

func TestInheritedValues(t *testing.T) {
	engine := v1.AgentEngineOpenCode
	agent := &v1.Agent{Spec: v1.AgentSpec{
		TemplateRef: &v1.AgentTemplateReference{Name: "t", Omit: []string{"unwanted"}},
		Credentials: []v1.Credential{{Name: "shared"}},
		PodSpec:     &v1.AgentPodSpec{Labels: map[string]string{"a": "b"}},
	}}
	tmpl := &v1.AgentTemplate{Spec: v1.AgentTemplateSpec{
		Engine:      &engine,
		TeamRef:     &v1.TeamReference{Name: "team"},
		Credentials: []v1.Credential{{Name: "shared"}, {Name: "base"}, {Name: "unwanted"}},
		Config:      &runtime.RawExtension{Raw: []byte(`{"model":"a","provider":{"x":{}}}`)},
		PodSpec:     &v1.AgentPodSpec{Resources: &corev1.ResourceRequirements{}, Labels: map[string]string{"c": "d"}},
	}}
	defaults := &v1.AgentDefaultsConfig{WorkspaceDir: "/work", PodSpec: &v1.AgentPodSpec{
		Resources: &corev1.ResourceRequirements{}, RuntimeClassName: ptrTo("gvisor")}}
	got := names(inheritedValues(agent, tmpl, defaults), func(v v1.InheritedValue) string { return v.Field + "=" + v.From })
	want := "config=template credentials/base=template engine=template podSpec.resources=template podSpec.runtimeClassName=platform workspaceDir=platform"
	if got != want {
		t.Fatalf("inherited =\n%s\nwant\n%s", got, want)
	}
}

func TestCompactionInheritedValuesReported(t *testing.T) {
	true_, false_ := true, false
	tmpl := &v1.AgentTemplate{Spec: v1.AgentTemplateSpec{
		Compaction: &v1.CompactionConfig{
			Auto:            &true_,
			ThresholdTokens: ptrTo(int64(5000)),
			KeepTokens:      ptrTo(int64(1000)),
			Model:           "claude-sonnet",
			Instructions:    "keep decisions",
		},
	}}
	agent := &v1.Agent{Spec: v1.AgentSpec{
		TemplateRef: &v1.AgentTemplateReference{Name: "t"},
		Compaction: &v1.CompactionConfig{
			Auto:            &true_,
			ThresholdTokens: ptrTo(int64(9000)),
		},
	}}
	defaults := &v1.AgentDefaultsConfig{
		Compaction: &v1.CompactionConfig{BeforeRetry: &false_, Instructions: "keep everything"},
	}
	got := names(inheritedValues(agent, tmpl, defaults), func(v v1.InheritedValue) string { return v.Field + "=" + v.From })
	// The Agent sets auto and thresholdTokens itself. The template provides
	// keepTokens, model and instructions (the Agent has no own values for
	// them). The platform default carries beforeRetry (neither the Agent nor
	// the template sets it). Field-by-field merge, per the effective-values
	// requirement.
	want := "compaction.beforeRetry=platform compaction.instructions=template compaction.keepTokens=template compaction.model=template"
	if got != want {
		t.Fatalf("inherited =\n%s\nwant\n%s", got, want)
	}
}

func templateTestReconciler(t *testing.T, objects ...client.Object) (*AgentReconciler, client.Client) {
	t.Helper()
	scheme := kubeadpTestScheme(t)
	objects = append(objects, &v1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "ns"}})
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1.Agent{}).WithObjects(objects...).Build()
	return &AgentReconciler{Client: c, Scheme: scheme, Recorder: events.NewFakeRecorder(50)}, c
}

func reconcileTestAgent(t *testing.T, r *AgentReconciler) *v1.Agent {
	t.Helper()
	key := client.ObjectKey{Namespace: "ns", Name: "ag"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	var agent v1.Agent
	if err := r.Get(context.Background(), key, &agent); err != nil {
		t.Fatal(err)
	}
	return &agent
}

func TestAgentKeepsRunningWhenItMayNotUseItsTemplate(t *testing.T) {
	antigravity, opencode := v1.AgentEngineAntigravity, v1.AgentEngineOpenCode
	agent := &v1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", UID: "u"},
		Spec: v1.AgentSpec{Engine: &antigravity, TeamRef: &v1.TeamReference{Name: "default"},
			TemplateRef: &v1.AgentTemplateReference{Name: "tmpl"}},
	}
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: ServerDeploymentName("ag"), Namespace: "ns", Annotations: map[string]string{"untouched": "yes"}}}
	r, c := templateTestReconciler(t, agent, deployment,
		&v1.AgentTemplate{ObjectMeta: metav1.ObjectMeta{Name: "tmpl", Namespace: "ns"}, Spec: v1.AgentTemplateSpec{Engine: &opencode}})

	got := reconcileTestAgent(t, r)
	cond := meta.FindStatusCondition(got.Status.Conditions, AgentConditionTemplateValid)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "EngineMismatch" {
		t.Fatalf("condition = %+v", cond)
	}
	var after appsv1.Deployment
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(deployment), &after); err != nil {
		t.Fatal(err)
	}
	if len(after.Spec.Template.Spec.Containers) != 0 || after.Annotations["untouched"] != "yes" {
		t.Fatal("the running deployment was changed")
	}
}

func TestAgentTakesHostsAndSettingsOfItsTemplate(t *testing.T) {
	r, _ := templateTestReconciler(t,
		&v1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns", UID: "u"},
			Spec: v1.AgentSpec{TeamRef: &v1.TeamReference{Name: "default"}, TemplateRef: &v1.AgentTemplateReference{Name: "tmpl"}}},
		&v1.AgentTemplate{ObjectMeta: metav1.ObjectMeta{Name: "tmpl", Namespace: "ns"},
			Spec: v1.AgentTemplateSpec{Hosts: []v1.AgentHost{v1.AgentHostSessions}, WorkspaceDir: "/work"}})
	got := reconcileTestAgent(t, r)
	if !slices.Equal(got.Status.Hosts, []v1.AgentHost{v1.AgentHostSessions}) {
		t.Fatalf("status.hosts = %v", got.Status.Hosts)
	}
	if !slices.Contains(got.Status.Inherited, v1.InheritedValue{Field: "workspaceDir", From: "template"}) {
		t.Fatalf("inherited = %v", got.Status.Inherited)
	}
	if !meta.IsStatusConditionTrue(got.Status.Conditions, AgentConditionTemplateValid) {
		t.Fatalf("conditions = %v", got.Status.Conditions)
	}
}

func TestPlatformDefaultsReachTheAgent(t *testing.T) {
	r, c := templateTestReconciler(t, &v1.KubeadpConfig{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpConfigName},
		Spec: v1.KubeadpConfigSpec{AgentDefaults: &v1.AgentDefaultsConfig{
			PodSpec: &v1.AgentPodSpec{ExtraEnv: []corev1.EnvVar{{Name: "REGION", Value: "eu"}}, RuntimeClassName: ptrTo("gvisor")}}},
	})
	_ = r
	cfg, err := ResolveAgentConfigFromTemplate(context.Background(), c, &v1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns"},
		Spec:       v1.AgentSpec{PodSpec: &v1.AgentPodSpec{RuntimeClassName: ptrTo("kata")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.workspaceDir != DefaultWorkspaceDir || *cfg.podSpec.RuntimeClassName != "kata" || len(cfg.extraEnv) != 1 || cfg.extraEnv[0].Name != "REGION" {
		t.Fatalf("config = %+v", cfg)
	}
}
