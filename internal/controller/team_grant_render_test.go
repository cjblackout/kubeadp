// Copyright Contributors to the kubeadp project

package controller

import (
	"encoding/json"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestRenderSupervisorSession_TeamGrant(t *testing.T) {
	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleOrchestrator, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
	}
	team := true
	s := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			Grants: &kubeadpv1alpha1.SessionGrants{
				ROPaths: []string{"/etc/other"},
				Env:     []string{"GH_TOKEN"},
				Team:    team,
			},
		},
	}

	got := renderSupervisorSession(orch, s, "/workspace")

	if got.Grants == nil {
		t.Fatalf("expected grants")
	}
	wantPath := KubeadpSecretMountPath + "/" + KubeadpAPITokenKey
	foundPath := false
	for _, p := range got.Grants.ROPaths {
		if p == wantPath {
			foundPath = true
		}
	}
	if !foundPath {
		t.Fatalf("expected token file %q in ROPaths, got %v", wantPath, got.Grants.ROPaths)
	}
	foundEnv := false
	for _, e := range got.Grants.Env {
		if e == "KUBEADP_API_TOKEN_FILE" {
			foundEnv = true
		}
	}
	if !foundEnv {
		t.Fatalf("expected KUBEADP_API_TOKEN_FILE in Env, got %v", got.Grants.Env)
	}
	// The jobset root key file must never be granted.
	for _, p := range got.Grants.ROPaths {
		if p == KubeadpSecretMountPath+"/"+KubeadpJobsetRootKeyKey {
			t.Fatalf("jobset root key file must not be granted")
		}
	}
}

func TestRenderSupervisorSession_TeamGrantIgnoredOutsideTeam(t *testing.T) {
	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleOrchestrator},
	}
	team := true
	s := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			Grants: &kubeadpv1alpha1.SessionGrants{
				ROPaths: []string{"/etc/other"},
				Team:    team,
			},
		},
	}
	got := renderSupervisorSession(orch, s, "/workspace")
	for _, p := range got.Grants.ROPaths {
		if p == KubeadpSecretMountPath+"/"+KubeadpAPITokenKey {
			t.Fatalf("team grant must be ignored when the agent has no teamRef")
		}
	}
	for _, e := range got.Grants.Env {
		if e == "KUBEADP_API_TOKEN_FILE" {
			t.Fatalf("team grant env must be ignored when the agent has no teamRef")
		}
	}
}

func TestRenderOrchestratorConfig_TeamGrantSerializes(t *testing.T) {
	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleOrchestrator, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
	}
	team := true
	s := kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			Sandbox:  boolPtr(true),
			Grants: &kubeadpv1alpha1.SessionGrants{
				ServiceAccount: true,
				Team:           team,
			},
		},
	}
	raw := RenderOrchestratorConfig(orch, []kubeadpv1alpha1.AgentSession{s}, "/workspace")
	var cfg supervisorConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(cfg.Sessions) != 1 {
		t.Fatalf("expected 1 session, got %d", len(cfg.Sessions))
	}
	g := cfg.Sessions[0].Grants
	if g == nil {
		t.Fatalf("expected grants")
	}
	if !g.ServiceAccount {
		t.Fatalf("expected serviceAccount preserved")
	}
	wantPath := KubeadpSecretMountPath + "/" + KubeadpAPITokenKey
	found := false
	for _, p := range g.ROPaths {
		if p == wantPath {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected token file in ROPaths, got %v", g.ROPaths)
	}
}
