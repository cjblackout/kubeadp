// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestDefaultKubeadpImageSetterGetter(t *testing.T) {
	t.Cleanup(func() { SetDefaultKubeadpImage("") })

	SetDefaultKubeadpImage("")
	if got := DefaultKubeadpImage(); got != FallbackKubeadpImage {
		t.Fatalf("unset DefaultKubeadpImage() = %q, want %q", got, FallbackKubeadpImage)
	}

	const custom = "registry.example.org/kubeadp-agent@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	SetDefaultKubeadpImage(custom)
	if got := DefaultKubeadpImage(); got != custom {
		t.Fatalf("configured DefaultKubeadpImage() = %q, want %q", got, custom)
	}

	SetDefaultKubeadpImage("")
	if got := DefaultKubeadpImage(); got != FallbackKubeadpImage {
		t.Fatalf("reset DefaultKubeadpImage() = %q, want %q", got, FallbackKubeadpImage)
	}
}

func TestBuildServerDeploymentUsesConfiguredDefaultImages(t *testing.T) {
	t.Cleanup(func() {
		SetDefaultKubeadpImage("")
	})

	const configuredAgent = "registry.example.org/kubeadp-agent@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	SetDefaultKubeadpImage(configuredAgent)

	baseAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
		},
	}

	cfg := ResolveAgentConfig(baseAgent)
	if cfg.kubeadpImage != configuredAgent {
		t.Fatalf("resolved default kubeadpImage = %q, want %q", cfg.kubeadpImage, configuredAgent)
	}

	dep := BuildServerDeployment(baseAgent, cfg, systemConfig{}, nil, nil, nil, nil, nil)
	var serverImage string
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name == ServerContainerName {
			serverImage = c.Image
			break
		}
	}
	if serverImage != configuredAgent {
		t.Fatalf("Deployment server container image = %q, want configured default %q", serverImage, configuredAgent)
	}

	// Explicit Agent.spec.kubeadpImage must still win over the cluster default.
	const explicitAgent = "registry.example.org/custom-agent:v2"
	overrideAgent := baseAgent.DeepCopy()
	overrideAgent.Spec.KubeadpImage = explicitAgent

	overrideCfg := ResolveAgentConfig(overrideAgent)
	overrideDep := BuildServerDeployment(overrideAgent, overrideCfg, systemConfig{}, nil, nil, nil, nil, nil)
	serverImage = ""
	for _, c := range overrideDep.Spec.Template.Spec.Containers {
		if c.Name == ServerContainerName {
			serverImage = c.Image
			break
		}
	}
	if serverImage != explicitAgent {
		t.Fatalf("Deployment server container image with explicit spec.kubeadpImage = %q, want %q", serverImage, explicitAgent)
	}
}

func TestDefaultKubeadpImagePullPolicy(t *testing.T) {
	t.Cleanup(func() { SetDefaultKubeadpImagePullPolicy("") })

	SetDefaultKubeadpImagePullPolicy("")
	if got := DefaultKubeadpImagePullPolicy(); got != corev1.PullIfNotPresent {
		t.Fatalf("unset DefaultKubeadpImagePullPolicy() = %q, want %q", got, corev1.PullIfNotPresent)
	}

	SetDefaultKubeadpImagePullPolicy(corev1.PullAlways)
	if got := DefaultKubeadpImagePullPolicy(); got != corev1.PullAlways {
		t.Fatalf("configured DefaultKubeadpImagePullPolicy() = %q, want %q", got, corev1.PullAlways)
	}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}
	cfg := ResolveAgentConfig(agent)
	dep := BuildServerDeployment(agent, cfg, systemConfig{}, nil, nil, nil, nil, nil)
	var serverPullPolicy corev1.PullPolicy
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name == ServerContainerName {
			serverPullPolicy = c.ImagePullPolicy
			break
		}
	}
	if serverPullPolicy != corev1.PullAlways {
		t.Fatalf("server container ImagePullPolicy = %q, want %q", serverPullPolicy, corev1.PullAlways)
	}

	for _, mode := range []string{"--once", "--loop"} {
		c := buildRepoSyncContainer(mode, "/usr/local/bin/kubeadp-agent", DefaultKubeadpImage(), &repoSyncPlan{}, "/workspace", nil, cfg)
		if c.ImagePullPolicy != corev1.PullAlways {
			t.Fatalf("repo-sync (%s) ImagePullPolicy = %q, want %q", mode, c.ImagePullPolicy, corev1.PullAlways)
		}
	}

	// An image of the Agent itself follows its tag.
	for image, want := range map[string]corev1.PullPolicy{
		"registry.example.org/own:latest": corev1.PullAlways,
		"registry.example.org/own:1.2":    corev1.PullIfNotPresent,
	} {
		agent.Spec.KubeadpImage = image
		SetDefaultKubeadpImagePullPolicy(corev1.PullNever)
		own := BuildServerDeployment(agent, ResolveAgentConfig(agent), systemConfig{}, nil, nil, nil, nil, nil)
		for _, c := range own.Spec.Template.Spec.Containers {
			if c.Name == ServerContainerName && c.ImagePullPolicy != want {
				t.Errorf("own image %s: ImagePullPolicy = %q, want %q", image, c.ImagePullPolicy, want)
			}
		}
	}
}
