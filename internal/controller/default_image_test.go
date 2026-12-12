// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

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

func TestDefaultExecutorImageSetterGetter(t *testing.T) {
	t.Cleanup(func() { SetDefaultExecutorImage("") })

	SetDefaultExecutorImage("")
	if got := DefaultExecutorImage(); got != FallbackExecutorImage {
		t.Fatalf("unset DefaultExecutorImage() = %q, want %q", got, FallbackExecutorImage)
	}

	const custom = "registry.example.org/kubeadp-devbox:2026.12.1"
	SetDefaultExecutorImage(custom)
	if got := DefaultExecutorImage(); got != custom {
		t.Fatalf("configured DefaultExecutorImage() = %q, want %q", got, custom)
	}

	SetDefaultExecutorImage("")
	if got := DefaultExecutorImage(); got != FallbackExecutorImage {
		t.Fatalf("reset DefaultExecutorImage() = %q, want %q", got, FallbackExecutorImage)
	}
}

func TestBuildServerDeploymentUsesConfiguredDefaultImages(t *testing.T) {
	t.Cleanup(func() {
		SetDefaultKubeadpImage("")
		SetDefaultExecutorImage("")
	})

	const configuredAgent = "registry.example.org/kubeadp-agent@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	const configuredExecutor = "registry.example.org/kubeadp-devbox:custom"
	SetDefaultKubeadpImage(configuredAgent)
	SetDefaultExecutorImage(configuredExecutor)

	baseAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			ServiceAccountName: "test-sa",
			WorkspaceDir:       "/workspace",
		},
	}

	cfg := ResolveAgentConfig(baseAgent)
	if cfg.executorImage != configuredExecutor {
		t.Fatalf("resolved default executorImage = %q, want %q", cfg.executorImage, configuredExecutor)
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
