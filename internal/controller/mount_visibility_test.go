// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestDetectMountVisibility(t *testing.T) {
	tests := []struct {
		name           string
		cfg            agentConfig
		wantFindings   int
		wantSubstrings []string
	}{
		{
			name: "no extra mounts or env, nothing flagged",
			cfg:  agentConfig{workspaceDir: "/workspace"},
		},
		{
			name: "extra volume mount under /tmp flagged",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraVolumeMounts: []corev1.VolumeMount{
						{MountPath: "/tmp/credentials"},
					},
					ExtraVolumes: []corev1.Volume{
						{Name: "creds", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "s"}}},
					},
				},
			},
			wantFindings:   1,
			wantSubstrings: []string{"/tmp/credentials", "private tmpfs"},
		},
		{
			name: "extra volume mount under /tmp covered by roPaths not flagged",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				worker: &kubeadpv1alpha1.WorkerConfig{
					Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{ROPaths: []string{"/tmp/credentials"}},
				},
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraVolumeMounts: []corev1.VolumeMount{
						{MountPath: "/tmp/credentials"},
					},
				},
			},
		},
		{
			name: "credential file mount under /tmp flagged",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				credentials: []kubeadpv1alpha1.Credential{
					{Name: "kube", SecretRef: kubeadpv1alpha1.SecretReference{Name: "s"}, MountPath: ptr.To("/tmp/kube")},
				},
			},
			wantFindings:   1,
			wantSubstrings: []string{"/tmp/kube", "private tmpfs"},
		},
		{
			name: "mount in /etc not flagged (default read root)",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraVolumeMounts: []corev1.VolumeMount{
						{MountPath: "/etc/ci-kubeconfig"},
					},
				},
			},
		},
		{
			name: "private tmpfs path not flagged",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraVolumeMounts: []corev1.VolumeMount{
						{MountPath: "/tmp/agent-sandbox-abc123"},
					},
				},
			},
		},
		{
			name: "server-only roots not flagged",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraVolumeMounts: []corev1.VolumeMount{
						{MountPath: "/data/sessions"},
						{MountPath: "/data/sessions/home/keys"},
						{MountPath: "/tools"},
						{MountPath: "/etc/kubeadp-agent"},
					},
				},
			},
		},
		{
			name: "mount outside known roots not flagged",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraVolumeMounts: []corev1.VolumeMount{
						{MountPath: "/opt/ci"},
					},
				},
			},
		},
		{
			name: "env var under /tmp and allow-listed flagged",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				worker: &kubeadpv1alpha1.WorkerConfig{
					Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{EnvAllow: []string{"CI_KUBECONFIG_PATH"}},
				},
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraEnv: []corev1.EnvVar{
						{Name: "CI_KUBECONFIG_PATH", Value: "/tmp/kube/config"},
					},
				},
			},
			wantFindings:   1,
			wantSubstrings: []string{"CI_KUBECONFIG_PATH", "/tmp/kube/config"},
		},
		{
			name: "env var under /tmp auto-allowed via extraEnv flagged",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraEnv: []corev1.EnvVar{
						{Name: "SECRET_PATH", Value: "/tmp/kube/config"},
					},
				},
			},
			wantFindings:   1,
			wantSubstrings: []string{"SECRET_PATH", "/tmp/kube/config"},
		},
		{
			name: "denied env var under /tmp not flagged (never allow-listed)",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraEnv: []corev1.EnvVar{
						{Name: "KUBEADP_GIT_TOKEN", Value: "/tmp/kube/config"},
					},
				},
			},
		},
		{
			name: "env var pointing at ro path not flagged",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				worker: &kubeadpv1alpha1.WorkerConfig{
					Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{EnvAllow: []string{"K"}},
				},
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraEnv: []corev1.EnvVar{
						{Name: "K", Value: "/etc/secrets/k"},
					},
				},
			},
		},
		{
			name: "valueFrom env not treated as path",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraEnv: []corev1.EnvVar{
						{Name: "MY_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{Key: "k", LocalObjectReference: corev1.LocalObjectReference{Name: "s"}}}},
					},
				},
			},
		},
		{
			name: "multiple findings concatenated",
			cfg: agentConfig{
				workspaceDir: "/workspace",
				podSpec: &kubeadpv1alpha1.AgentPodSpec{
					ExtraVolumeMounts: []corev1.VolumeMount{
						{MountPath: "/tmp/a"},
						{MountPath: "/tmp/b"},
					},
				},
			},
			wantFindings: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			findings := detectMountVisibility(tt.cfg)
			if len(findings) != tt.wantFindings {
				t.Fatalf("got %d findings, want %d: %v", len(findings), tt.wantFindings, findings)
			}
			joined := strings.Join(findings, "\n")
			for _, sub := range tt.wantSubstrings {
				if !strings.Contains(joined, sub) {
					t.Errorf("findings do not mention %q: %v", sub, findings)
				}
			}
		})
	}
}

func TestEnvMatchesPattern(t *testing.T) {
	tests := []struct {
		pattern, name string
		want          bool
	}{
		{"OPENCODE_*", "OPENCODE_CONFIG", true},
		{"OPENCODE_*", "OPENCODE", false},
		{"OPENCODE_*", "MY_KEY", false},
		{"MY_API_KEY", "MY_API_KEY", true},
		{"MY_API_KEY", "OTHER", false},
		{"*", "anything", true},
		{"", "", true},
	}
	for _, tt := range tests {
		if got := envMatchesPattern(tt.pattern, tt.name); got != tt.want {
			t.Errorf("envMatchesPattern(%q, %q) = %v, want %v", tt.pattern, tt.name, got, tt.want)
		}
	}
}

func TestEffectiveEnvAllow(t *testing.T) {
	cfg := agentConfig{
		worker: &kubeadpv1alpha1.WorkerConfig{
			Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{EnvAllow: []string{"CI_KUBECONFIG", "MY_*"}},
		},
		credentials: []kubeadpv1alpha1.Credential{
			{Name: "k", SecretRef: kubeadpv1alpha1.SecretReference{Name: "s", Key: ptr.To("k")}, Env: ptr.To("API_TOKEN")},
		},
		proxy: &kubeadpv1alpha1.ProxyConfig{HttpProxy: "http://p:3128"},
		podSpec: &kubeadpv1alpha1.AgentPodSpec{
			ExtraEnv: []corev1.EnvVar{
				{Name: "GIT_AUTHOR_NAME", Value: "dev"},
				{Name: "CA_FILE", Value: "/etc/ssl/certs/custom-ca/ca.pem"},
				{Name: "KUBEADP_GIT_TOKEN", Value: "s3cret"},
			},
		},
	}
	allow := effectiveEnvAllow(cfg)
	for _, name := range []string{"API_TOKEN", "CI_KUBECONFIG", "HTTP_PROXY", "no_proxy", "GIT_AUTHOR_NAME", "CA_FILE"} {
		if !envIsAllowed(allow, name) {
			t.Errorf("env %q should be in effective allow list: %v", name, allow)
		}
	}
	if !envIsAllowed(allow, "OPENCODE_CONFIG") {
		t.Errorf("OPENCODE_CONFIG should match OPENCODE_*: %v", allow)
	}
	if !envIsAllowed(allow, "MY_THING") {
		t.Errorf("MY_THING should match MY_*: %v", allow)
	}
	if envIsAllowed(allow, "UNRELATED") {
		t.Errorf("UNRELATED should not be allowed: %v", allow)
	}
	if envIsAllowed(allow, "KUBEADP_GIT_TOKEN") {
		t.Errorf("KUBEADP_GIT_TOKEN (hard-denied name) must not be allowed: %v", allow)
	}
}
