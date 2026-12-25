// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestResolveRunSettingsTable(t *testing.T) {
	projGrants := &kubeadpv1alpha1.SessionGrants{ROPaths: []string{"/opt/proj"}}
	runGrants := &kubeadpv1alpha1.SessionGrants{ROPaths: []string{"/opt/run"}, Env: []string{"RUN_FLAG"}}
	agentInst := &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "agent-inst"}, Key: "a.md"}
	projInst := &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "proj-inst"}, Key: "p.md"}
	runInst := &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "run-inst"}, Key: "r.md"}

	tests := []struct {
		name             string
		input            RunSettingsInput
		wantGrantsOrigin kubeadpv1alpha1.RunSettingOrigin
		wantCreds        []kubeadpv1alpha1.RunSettingEntry
		wantContexts     []kubeadpv1alpha1.RunSettingEntry
		wantSkills       []kubeadpv1alpha1.RunSettingEntry
		wantMCP          []kubeadpv1alpha1.RunSettingEntry
		wantInstOrigins  []kubeadpv1alpha1.RunSettingOrigin
	}{
		{
			name: "job overrides project and agent with origins tracked",
			input: RunSettingsInput{
				RunOrigin:     kubeadpv1alpha1.RunSettingOriginJob,
				ProjectGrants: projGrants,
				RunGrants:     runGrants,
				ProjectCredentials: []kubeadpv1alpha1.Credential{
					{Name: "shared", SecretRef: kubeadpv1alpha1.SecretReference{Name: "sp"}},
					{Name: "proj-only", SecretRef: kubeadpv1alpha1.SecretReference{Name: "spo"}},
				},
				RunCredentials: []kubeadpv1alpha1.Credential{
					{Name: "shared", SecretRef: kubeadpv1alpha1.SecretReference{Name: "sj"}},
				},
				AgentContexts:   []kubeadpv1alpha1.ContextItem{{Name: "ctx-a"}, {Name: "ctx-shared"}},
				ProjectContexts: []kubeadpv1alpha1.ContextItem{{Name: "ctx-shared"}, {Name: "ctx-p"}},
				RunContexts:     []kubeadpv1alpha1.ContextItem{{Name: "ctx-shared"}},
				AgentSkills:     []kubeadpv1alpha1.SkillSource{{Name: "sk-a"}},
				ProjectSkills:   []kubeadpv1alpha1.SkillSource{{Name: "sk-p"}},
				RunSkills:       []kubeadpv1alpha1.SkillSource{{Name: "sk-a"}, {Name: "sk-j"}},
				AgentMCPServers: []kubeadpv1alpha1.MCPServerSpec{{Name: "mcp-a"}},
				ProjectMCPServers: []kubeadpv1alpha1.MCPServerSpec{
					{Name: "mcp-a"}, {Name: "mcp-p"},
				},
				RunMCPServers:       []kubeadpv1alpha1.MCPServerSpec{{Name: "mcp-j"}},
				AgentInstructions:   agentInst,
				ProjectInstructions: projInst,
				RunInstructions:     runInst,
			},
			wantGrantsOrigin: kubeadpv1alpha1.RunSettingOriginJob,
			wantCreds: []kubeadpv1alpha1.RunSettingEntry{
				{Name: "shared", Origin: kubeadpv1alpha1.RunSettingOriginJob},
				{Name: "proj-only", Origin: kubeadpv1alpha1.RunSettingOriginProject},
			},
			wantContexts: []kubeadpv1alpha1.RunSettingEntry{
				{Name: "ctx-a", Origin: kubeadpv1alpha1.RunSettingOriginAgent},
				{Name: "ctx-shared", Origin: kubeadpv1alpha1.RunSettingOriginJob},
				{Name: "ctx-p", Origin: kubeadpv1alpha1.RunSettingOriginProject},
			},
			wantSkills: []kubeadpv1alpha1.RunSettingEntry{
				{Name: "sk-a", Origin: kubeadpv1alpha1.RunSettingOriginJob},
				{Name: "sk-p", Origin: kubeadpv1alpha1.RunSettingOriginProject},
				{Name: "sk-j", Origin: kubeadpv1alpha1.RunSettingOriginJob},
			},
			wantMCP: []kubeadpv1alpha1.RunSettingEntry{
				{Name: "mcp-a", Origin: kubeadpv1alpha1.RunSettingOriginProject},
				{Name: "mcp-p", Origin: kubeadpv1alpha1.RunSettingOriginProject},
				{Name: "mcp-j", Origin: kubeadpv1alpha1.RunSettingOriginJob},
			},
			wantInstOrigins: []kubeadpv1alpha1.RunSettingOrigin{
				kubeadpv1alpha1.RunSettingOriginAgent,
				kubeadpv1alpha1.RunSettingOriginProject,
				kubeadpv1alpha1.RunSettingOriginJob,
			},
		},
		{
			name: "session inherits project grants when unset",
			input: RunSettingsInput{
				RunOrigin:           kubeadpv1alpha1.RunSettingOriginSession,
				ProjectGrants:       projGrants,
				ProjectInstructions: projInst,
			},
			wantGrantsOrigin: kubeadpv1alpha1.RunSettingOriginProject,
			wantInstOrigins: []kubeadpv1alpha1.RunSettingOrigin{
				kubeadpv1alpha1.RunSettingOriginProject,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveRunSettings(tc.input)
			if got.Status.GrantsOrigin != tc.wantGrantsOrigin {
				t.Fatalf("grantsOrigin = %q, want %q", got.Status.GrantsOrigin, tc.wantGrantsOrigin)
			}
			if !reflect.DeepEqual(got.Status.Credentials, tc.wantCreds) {
				t.Fatalf("credentials = %+v, want %+v", got.Status.Credentials, tc.wantCreds)
			}
			if !reflect.DeepEqual(got.Status.Contexts, tc.wantContexts) {
				t.Fatalf("contexts = %+v, want %+v", got.Status.Contexts, tc.wantContexts)
			}
			if !reflect.DeepEqual(got.Status.Skills, tc.wantSkills) {
				t.Fatalf("skills = %+v, want %+v", got.Status.Skills, tc.wantSkills)
			}
			if !reflect.DeepEqual(got.Status.MCPServers, tc.wantMCP) {
				t.Fatalf("mcpServers = %+v, want %+v", got.Status.MCPServers, tc.wantMCP)
			}
			if !reflect.DeepEqual(got.Status.InstructionsOrigins, tc.wantInstOrigins) {
				t.Fatalf("instructionsOrigins = %+v, want %+v", got.Status.InstructionsOrigins, tc.wantInstOrigins)
			}
		})
	}
}

func TestLoadProjectCredentialsErrorsOnMissingProject(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	_, err := loadProjectCredentials(context.Background(), c, "default", "missing-proj")
	if err == nil || !apierrors.IsNotFound(err) {
		t.Fatalf("expected NotFound error for missing project, got %v", err)
	}
}

func TestUnnamedContextsAreNeverMerged(t *testing.T) {
	got := resolveRunSettings(RunSettingsInput{
		RunOrigin: kubeadpv1alpha1.RunSettingOriginJob,
		ProjectContexts: []kubeadpv1alpha1.ContextItem{
			{Type: kubeadpv1alpha1.ContextTypeText, Text: "first"},
		},
		RunContexts: []kubeadpv1alpha1.ContextItem{
			{Type: kubeadpv1alpha1.ContextTypeText, Text: "second"},
			{Type: kubeadpv1alpha1.ContextTypeText, Text: "third"},
		},
	})
	if len(got.Contexts) != 3 {
		t.Fatalf("expected all 3 unnamed contexts to be kept, got %d: %+v", len(got.Contexts), got.Contexts)
	}
	if got.Contexts[0].Text != "first" || got.Contexts[1].Text != "second" || got.Contexts[2].Text != "third" {
		t.Fatalf("unexpected join order: %+v", got.Contexts)
	}
	if len(got.Status.Contexts) != 3 ||
		got.Status.Contexts[0].Origin != kubeadpv1alpha1.RunSettingOriginProject ||
		got.Status.Contexts[1].Origin != kubeadpv1alpha1.RunSettingOriginJob ||
		got.Status.Contexts[2].Origin != kubeadpv1alpha1.RunSettingOriginJob {
		t.Fatalf("unexpected origins: %+v", got.Status.Contexts)
	}
}
