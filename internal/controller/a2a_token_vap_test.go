// Copyright Contributors to the kubeadp project

package controller

import (
	"os"
	"strings"
	"testing"
)

// TestA2ATokenRequestPolicyAllowsTheServerAudience checks that the
// kubeadp-a2a-tokenrequest ValidatingAdmissionPolicy lets the controller mint
// the per-run server token: audience "kubeadp-server" must be allowed, for the
// controller only, as the single audience of the request, and only for the
// session and job ServiceAccounts (never the agent ServiceAccount).
func TestA2ATokenRequestPolicyAllowsTheServerAudience(t *testing.T) {
	b, err := os.ReadFile("../../charts/kubeadp/templates/server/a2a-token-vap.yaml")
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	s := string(b)

	// The server-audience branch must demand the single audience.
	for _, want := range []string{
		`object.spec.audiences.size() == 1 &&`,
		`object.spec.audiences[0] == "kubeadp-server"`,
		// ... restricted to the session and job ServiceAccounts,
		`(request.name.startsWith("kubeadp-session-") || request.name.startsWith("kubeadp-job-"))`,
		// ... and the message must tell the caller so.
		"the single kubeadp-server audience of a session or job ServiceAccount",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the policy must allow the single kubeadp-server audience for session/job ServiceAccounts, missing %q", want)
		}
	}

	// Extract the server-audience branch (the last controller-ServiceAccount
	// guard in the policy) and check it never covers the agent SAs.
	start := strings.LastIndex(s, `request.userInfo.username == "system:serviceaccount:{{ include "kubeadp.namespace" . }}:{{ include "kubeadp.controller.serviceAccountName" . }}" &&`)
	end := strings.Index(s, `object.spec.audiences[0] == "kubeadp-server"`)
	if start < 0 || end < 0 || end < start {
		t.Fatalf("the server-audience branch was not found in the policy")
	}
	branch := s[start : end+len(`object.spec.audiences[0] == "kubeadp-server"`)]
	if strings.Contains(branch, "kubeadp-agent-") {
		t.Errorf("the server-audience branch must not cover the agent ServiceAccounts:\n%s", branch)
	}
	if !strings.Contains(branch, `include "kubeadp.controller.serviceAccountName"`) {
		t.Errorf("the server-audience branch must be allowed for the controller ServiceAccount only:\n%s", branch)
	}

	// The mesh audience and the Kubernetes API server audience branches stay.
	for _, want := range []string{
		`object.spec.audiences.all(a, a == "kubeadp-mesh")`,
		`a == "https://kubernetes.default.svc.cluster.local" || a == "https://kubernetes.default.svc" || a == "api"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the existing audience branches must stay, missing %q", want)
		}
	}
}
