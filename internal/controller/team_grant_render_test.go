// Copyright Contributors to the kubeadp project

package controller

import (
	"encoding/json"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// TestRenderSupervisorSession_NeverGrantsAgentToken verifies that a session is
// never granted the Agent's API token file or KUBEADP_API_TOKEN_FILE, no matter
// what grants it asks for. Starting a job goes through the kubeadp server, so a
// session never needs the worker token, and the token file must stay hidden from
// every session and job without exception.
func TestRenderSupervisorSession_NeverGrantsAgentToken(t *testing.T) {
	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
	}
	s := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			Grants: &kubeadpv1alpha1.SessionGrants{
				ROPaths: []string{"/etc/other"},
				Env:     []string{"GH_TOKEN"},
			},
		},
	}
	got := renderSupervisorSession(orch, s, "/workspace")
	if got.Grants == nil {
		t.Fatalf("expected grants")
	}
	wantPath := KubeadpSecretMountPath + "/" + KubeadpAPITokenKey
	for _, p := range got.Grants.ROPaths {
		if p == wantPath {
			t.Fatalf("session must never be granted the Agent API token file %q", wantPath)
		}
	}
	for _, e := range got.Grants.Env {
		if e == "KUBEADP_API_TOKEN_FILE" {
			t.Fatalf("session must never be granted KUBEADP_API_TOKEN_FILE")
		}
	}
}

// TestRenderOrchestratorConfig_NonTeamGrantSerializes verifies that the other,
// legitimate session grants survive the orchestrator config render while the Agent
// API token is never added. Sessions have no way to request the token any more.
func TestRenderOrchestratorConfig_NonTeamGrantSerializes(t *testing.T) {
	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
	}
	s := kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "orch"},
			Sandbox:  boolPtr(true),
			Grants: &kubeadpv1alpha1.SessionGrants{
				ROPaths: []string{"/opt/tools"},
			},
		},
		Status: kubeadpv1alpha1.AgentSessionStatus{WorkDir: "/workspace/sessions/s1"},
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
	if len(g.ROPaths) != 1 || g.ROPaths[0] != "/opt/tools" {
		t.Fatalf("expected roPaths preserved, got %v", g.ROPaths)
	}
	wantPath := KubeadpSecretMountPath + "/" + KubeadpAPITokenKey
	for _, p := range g.ROPaths {
		if p == wantPath {
			t.Fatalf("session must never be granted the Agent API token file %q", wantPath)
		}
	}
	for _, e := range g.Env {
		if e == "KUBEADP_API_TOKEN_FILE" {
			t.Fatalf("session must never be granted KUBEADP_API_TOKEN_FILE")
		}
	}
}
