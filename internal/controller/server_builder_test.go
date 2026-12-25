// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestConfigHasPermission(t *testing.T) {
	tests := []struct {
		name   string
		config *runtime.RawExtension
		want   bool
	}{
		{
			name:   "nil config",
			config: nil,
			want:   false,
		},
		{
			name:   "empty config",
			config: &runtime.RawExtension{Raw: []byte("")},
			want:   false,
		},
		{
			name:   "config with permission field",
			config: &runtime.RawExtension{Raw: []byte(`{"permission": "ask", "model": "gpt-4"}`)},
			want:   true,
		},
		{
			name:   "config without permission field",
			config: &runtime.RawExtension{Raw: []byte(`{"model": "gpt-4", "small_model": "gpt-3.5"}`)},
			want:   false,
		},
		{
			name:   "invalid JSON",
			config: &runtime.RawExtension{Raw: []byte(`{invalid json`)},
			want:   false,
		},
		{
			name:   "permission field is null",
			config: &runtime.RawExtension{Raw: []byte(`{"permission": null, "model": "gpt-4"}`)},
			want:   true, // field exists even if value is null
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := configHasPermission(tt.config)
			if got != tt.want {
				t.Errorf("configHasPermission() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBuildServerDeployment_WithCredentials(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	envName := "GITHUB_TOKEN"
	mountPath := "/home/agent/.ssh/id_rsa"

	cfg := agentConfig{
		workspaceDir: "/workspace",
		credentials: []kubeadpv1alpha1.Credential{
			{
				Name: "github-token",
				SecretRef: kubeadpv1alpha1.SecretReference{
					Name: "github-secret",
					Key:  ptr.To("token"),
				},
				Env: &envName,
			},
			{
				Name: "ssh-key",
				SecretRef: kubeadpv1alpha1.SecretReference{
					Name: "ssh-secret",
					Key:  ptr.To("private-key"),
				},
				MountPath: &mountPath,
			},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	container := deployment.Spec.Template.Spec.Containers[0]

	// Verify env credential
	var foundEnvCred bool
	for _, env := range container.Env {
		if env.Name == "GITHUB_TOKEN" {
			foundEnvCred = true
			if env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil {
				t.Errorf("GITHUB_TOKEN env should have SecretKeyRef")
			} else {
				if env.ValueFrom.SecretKeyRef.Name != "github-secret" {
					t.Errorf("SecretKeyRef.Name = %q, want %q", env.ValueFrom.SecretKeyRef.Name, "github-secret")
				}
				if env.ValueFrom.SecretKeyRef.Key != "token" {
					t.Errorf("SecretKeyRef.Key = %q, want %q", env.ValueFrom.SecretKeyRef.Key, "token")
				}
			}
		}
	}
	if !foundEnvCred {
		t.Errorf("GITHUB_TOKEN env not found")
	}

	// Verify mount credential
	var foundMountCred bool
	for _, mount := range container.VolumeMounts {
		if mount.MountPath == "/home/agent/.ssh/id_rsa" {
			foundMountCred = true
		}
	}
	if !foundMountCred {
		t.Errorf("SSH key mount not found at /home/agent/.ssh/id_rsa")
	}

	// Verify volume exists
	var foundVolume bool
	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		if vol.Secret != nil && vol.Secret.SecretName == "ssh-secret" {
			foundVolume = true
		}
	}
	if !foundVolume {
		t.Errorf("Secret volume for ssh-secret not found")
	}
}

func TestBuildServerDeployment_WithEntireSecretCredential(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		credentials: []kubeadpv1alpha1.Credential{
			{
				// No Key specified - mount entire secret as env vars
				Name: "api-keys",
				SecretRef: kubeadpv1alpha1.SecretReference{
					Name: "api-credentials",
				},
			},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	container := deployment.Spec.Template.Spec.Containers[0]

	// Verify envFrom is set with secretRef
	if len(container.EnvFrom) != 1 {
		t.Fatalf("Expected 1 envFrom entry, got %d", len(container.EnvFrom))
	}

	envFrom := container.EnvFrom[0]
	if envFrom.SecretRef == nil {
		t.Errorf("EnvFrom.SecretRef should not be nil")
	} else if envFrom.SecretRef.Name != "api-credentials" {
		t.Errorf("EnvFrom.SecretRef.Name = %q, want %q", envFrom.SecretRef.Name, "api-credentials")
	}
}

func TestBuildServerDeployment_WithHOMEAndSHELLEnvVars(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	container := deployment.Spec.Template.Spec.Containers[0]

	// Verify HOME env var
	var foundHOME bool
	for _, env := range container.Env {
		if env.Name == "HOME" {
			foundHOME = true
			if env.Value != ServerSessionHomePath {
				t.Errorf("HOME = %q, want %q", env.Value, ServerSessionHomePath)
			}
		}
	}
	if !foundHOME {
		t.Errorf("HOME env var not found")
	}

	// Verify SHELL env var
	var foundSHELL bool
	for _, env := range container.Env {
		if env.Name == "SHELL" {
			foundSHELL = true
			if env.Value != DefaultShell {
				t.Errorf("SHELL = %q, want %q", env.Value, DefaultShell)
			}
		}
	}
	if !foundSHELL {
		t.Errorf("SHELL env var not found")
	}
}

func TestBuildServerDeployment_WithTextContext(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	contextConfigMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent-server-context",
			Namespace: "default",
		},
		Data: map[string]string{
			"workspace-.kubeadp-context.md": "<context>test content</context>",
		},
	}

	fileMounts := []fileMount{
		{filePath: "/workspace/.kubeadp/context.md"},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), contextConfigMap, fileMounts, nil, nil, nil)

	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	// Verify context-files volume exists
	var foundContextVolume bool
	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		if vol.Name == "context-files" && vol.ConfigMap != nil {
			foundContextVolume = true
			if vol.ConfigMap.Name != "test-agent-server-context" {
				t.Errorf("context-files volume ConfigMap.Name = %q, want %q", vol.ConfigMap.Name, "test-agent-server-context")
			}
		}
	}
	if !foundContextVolume {
		t.Errorf("context-files volume not found")
	}

	// Verify context-init container exists
	var foundContextInit bool
	for _, ic := range deployment.Spec.Template.Spec.InitContainers {
		if ic.Name == "context-init" {
			foundContextInit = true
		}
	}
	if !foundContextInit {
		t.Errorf("context-init init container not found")
	}

	// Verify OPENCODE_CONFIG_CONTENT env var is set
	container := deployment.Spec.Template.Spec.Containers[0]
	var foundConfigContentEnv bool
	for _, env := range container.Env {
		if env.Name == OpenCodeConfigContentEnvVar {
			foundConfigContentEnv = true
			expectedValue := `{"instructions":["` + ContextFileRelPath + `"]}`
			if env.Value != expectedValue {
				t.Errorf("OPENCODE_CONFIG_CONTENT = %q, want %q", env.Value, expectedValue)
			}
		}
	}
	if !foundConfigContentEnv {
		t.Errorf("OPENCODE_CONFIG_CONTENT env var not found")
	}
}

func TestBuildServerDeployment_WithConfigMapContext(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	dirMounts := []dirMount{
		{
			dirPath:       "/workspace/guides",
			configMapName: "guides-configmap",
			optional:      true,
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, dirMounts, nil, nil)

	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	// Verify dir-mount volume exists
	var foundDirVolume bool
	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		if vol.Name == "dir-mount-0" && vol.ConfigMap != nil {
			foundDirVolume = true
			if vol.ConfigMap.Name != "guides-configmap" {
				t.Errorf("dir-mount-0 volume ConfigMap.Name = %q, want %q", vol.ConfigMap.Name, "guides-configmap")
			}
			if vol.ConfigMap.Optional == nil || *vol.ConfigMap.Optional != true {
				t.Errorf("dir-mount-0 volume ConfigMap.Optional = %v, want true", vol.ConfigMap.Optional)
			}
		}
	}
	if !foundDirVolume {
		t.Errorf("dir-mount-0 volume not found")
	}

	// Verify context-init container exists and mounts the ConfigMap
	var foundContextInit bool
	for _, ic := range deployment.Spec.Template.Spec.InitContainers {
		if ic.Name == "context-init" {
			foundContextInit = true
			// Verify init container mounts the dir-mount ConfigMap
			var foundDirMount bool
			for _, mount := range ic.VolumeMounts {
				if mount.Name == "dir-mount-0" && mount.MountPath == "/configmap-dir-0" {
					foundDirMount = true
				}
			}
			if !foundDirMount {
				t.Errorf("context-init container should mount dir-mount-0 ConfigMap at /configmap-dir-0")
			}
		}
	}
	if !foundContextInit {
		t.Errorf("context-init init container not found")
	}
}

// findServerContextInitContainer returns the context-init init container from a
// Deployment Pod template, or nil if not found.
func findServerContextInitContainer(d *appsv1.Deployment) *corev1.Container {
	if d == nil {
		return nil
	}
	for i, c := range d.Spec.Template.Spec.InitContainers {
		if c.Name == "context-init" {
			return &d.Spec.Template.Spec.InitContainers[i]
		}
	}
	return nil
}

// serverHasToolsVolumeMount returns true if the container mounts the /tools volume.
func serverHasToolsVolumeMount(c *corev1.Container) bool {
	for _, vm := range c.VolumeMounts {
		if vm.Name == ToolsVolumeName && vm.MountPath == ToolsMountPath {
			return true
		}
	}
	return false
}

// TestBuildServerDeployment_SkillsOnly_MountsToolsVolume verifies that when an
// Agent declares only skills (no inline config and no plugins), the
// context-init init container in the server Deployment still receives the
// /tools volume mount so it can write the injected opencode.json.
// Regression guard for PR #193 / PR #242.
func TestBuildServerDeployment_SkillsOnly_MountsToolsVolume(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{Port: 4096},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		skills: []kubeadpv1alpha1.SkillSource{
			{
				Name: "demo-skill",
				Git: &kubeadpv1alpha1.GitSkillSource{
					Repository: "https://example.com/skills.git",
				},
			},
		},
	}

	configKey := sanitizeConfigMapKey(OpenCodeConfigPath)
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent-server-context",
			Namespace: "default",
		},
		Data: map[string]string{configKey: `{}`},
	}
	fileMounts := []fileMount{{filePath: OpenCodeConfigPath}}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), configMap, fileMounts, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	contextInit := findServerContextInitContainer(deployment)
	if contextInit == nil {
		t.Fatalf("context-init container not found")
	}
	if !serverHasToolsVolumeMount(contextInit) {
		t.Errorf("context-init container should mount /tools volume when skills are configured")
	}

	var foundEnv bool
	for _, env := range deployment.Spec.Template.Spec.Containers[0].Env {
		if env.Name == OpenCodeConfigEnvVar {
			foundEnv = true
			break
		}
	}
	if !foundEnv {
		t.Errorf("OPENCODE_CONFIG env var should be set when skills are configured")
	}
}

// TestBuildServerDeployment_ServerPluginsOnly_MountsToolsVolume verifies that
// when an Agent declares only server-target plugins (no inline config and no
// skills), the context-init init container in the server Deployment still
// receives the /tools volume mount.
// Regression guard for PR #193 / PR #242.
func TestBuildServerDeployment_ServerPluginsOnly_MountsToolsVolume(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{Port: 4096},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		plugins: []kubeadpv1alpha1.PluginSpec{
			{Name: "cc-safety-net", Target: kubeadpv1alpha1.PluginTargetServer},
		},
	}

	configKey := sanitizeConfigMapKey(OpenCodeConfigPath)
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent-server-context",
			Namespace: "default",
		},
		Data: map[string]string{configKey: `{}`},
	}
	fileMounts := []fileMount{{filePath: OpenCodeConfigPath}}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), configMap, fileMounts, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	contextInit := findServerContextInitContainer(deployment)
	if contextInit == nil {
		t.Fatalf("context-init container not found")
	}
	if !serverHasToolsVolumeMount(contextInit) {
		t.Errorf("context-init container should mount /tools volume when server plugins are configured")
	}

	var foundEnv bool
	for _, env := range deployment.Spec.Template.Spec.Containers[0].Env {
		if env.Name == OpenCodeConfigEnvVar {
			foundEnv = true
			break
		}
	}
	if !foundEnv {
		t.Errorf("OPENCODE_CONFIG env var should be set when server plugins are configured")
	}
}

// TestBuildServerDeployment_TUIPluginsOnly_NoToolsMount verifies that when an
// Agent declares only TUI-target plugins (no inline config and no skills),
// the /tools volume is NOT mounted into context-init, because TUI plugins
// do not require opencode.json to be materialized at /tools/opencode.json.
func TestBuildServerDeployment_TUIPluginsOnly_NoToolsMount(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{Port: 4096},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		plugins: []kubeadpv1alpha1.PluginSpec{
			{Name: "tui-theme", Target: kubeadpv1alpha1.PluginTargetTUI},
		},
	}

	contextFilePath := cfg.workspaceDir + "/" + ContextFileRelPath
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent-server-context",
			Namespace: "default",
		},
		Data: map[string]string{
			sanitizeConfigMapKey(contextFilePath): "<context>placeholder</context>",
		},
	}
	fileMounts := []fileMount{{filePath: contextFilePath}}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), configMap, fileMounts, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	contextInit := findServerContextInitContainer(deployment)
	if contextInit == nil {
		t.Fatalf("context-init container not found")
	}
	if serverHasToolsVolumeMount(contextInit) {
		t.Errorf("context-init container should NOT mount /tools volume when only TUI plugins are configured")
	}
}

func TestBuildServerDeployment_SkipsOPENCODE_PERMISSIONWhenConfigHasPermission(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		config:       &runtime.RawExtension{Raw: []byte(`{"permission": "ask", "model": "gpt-4"}`)},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	container := deployment.Spec.Template.Spec.Containers[0]

	// Verify OPENCODE_PERMISSION env var is NOT set
	for _, env := range container.Env {
		if env.Name == OpenCodePermissionEnvVar {
			t.Errorf("OPENCODE_PERMISSION should not be set when config has permission field")
		}
	}
}

func TestBuildServerDeployment_SetsOPENCODE_PERMISSIONWhenConfigHasNoPermission(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		config:       &runtime.RawExtension{Raw: []byte(`{"model": "gpt-4"}`)},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	container := deployment.Spec.Template.Spec.Containers[0]

	// Verify OPENCODE_PERMISSION env var is set
	var foundPermissionEnv bool
	for _, env := range container.Env {
		if env.Name == OpenCodePermissionEnvVar {
			foundPermissionEnv = true
			if env.Value != DefaultOpenCodePermission {
				t.Errorf("OPENCODE_PERMISSION = %q, want %q", env.Value, DefaultOpenCodePermission)
			}
		}
	}
	if !foundPermissionEnv {
		t.Errorf("OPENCODE_PERMISSION env var should be set when config has no permission field")
	}
}

func TestBuildServerDeploymentWithProxy(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		proxy: &kubeadpv1alpha1.ProxyConfig{
			HttpProxy:  "http://proxy:8080",
			HttpsProxy: "http://proxy:8443",
			NoProxy:    "localhost,127.0.0.1",
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	hasProxyEnv := func(envs []corev1.EnvVar) bool {
		for _, env := range envs {
			if env.Name == "HTTP_PROXY" || env.Name == "HTTPS_PROXY" {
				return true
			}
		}
		return false
	}

	// Verify all init containers have proxy env vars
	for _, ic := range deployment.Spec.Template.Spec.InitContainers {
		if !hasProxyEnv(ic.Env) {
			t.Errorf("init container %q missing proxy env vars", ic.Name)
		}
	}

	// Verify main container has proxy env vars
	container := deployment.Spec.Template.Spec.Containers[0]
	if !hasProxyEnv(container.Env) {
		t.Errorf("server container missing proxy env vars")
	}

	// Verify NO_PROXY includes .svc,.cluster.local
	for _, env := range container.Env {
		if env.Name == "NO_PROXY" {
			if env.Value != "localhost,127.0.0.1,.svc" {
				t.Errorf("NO_PROXY = %q, want %q", env.Value, "localhost,127.0.0.1,.svc")
			}
		}
	}
}

func TestBuildServerDeploymentWithImagePullSecrets(t *testing.T) {
	tests := []struct {
		name             string
		imagePullSecrets []corev1.LocalObjectReference
		wantCount        int
	}{
		{
			name: "single imagePullSecret",
			imagePullSecrets: []corev1.LocalObjectReference{
				{Name: "my-registry-secret"},
			},
			wantCount: 1,
		},
		{
			name: "multiple imagePullSecrets",
			imagePullSecrets: []corev1.LocalObjectReference{
				{Name: "harbor-secret"},
				{Name: "gcr-secret"},
			},
			wantCount: 2,
		},
		{
			name:             "empty list - no imagePullSecrets",
			imagePullSecrets: nil,
			wantCount:        0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-agent",
					Namespace: "default",
				},
				Spec: kubeadpv1alpha1.AgentSpec{
					Port: 4096,
				},
			}

			cfg := agentConfig{
				workspaceDir:     "/workspace",
				imagePullSecrets: tt.imagePullSecrets,
			}

			deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

			if deployment == nil {
				t.Fatal("BuildServerDeployment returned nil")
			}

			podSpec := deployment.Spec.Template.Spec

			if tt.wantCount == 0 {
				if len(podSpec.ImagePullSecrets) != 0 {
					t.Errorf("ImagePullSecrets count = %d, want 0", len(podSpec.ImagePullSecrets))
				}
				return
			}

			if len(podSpec.ImagePullSecrets) != tt.wantCount {
				t.Fatalf("ImagePullSecrets count = %d, want %d", len(podSpec.ImagePullSecrets), tt.wantCount)
			}

			for i, secret := range tt.imagePullSecrets {
				if podSpec.ImagePullSecrets[i].Name != secret.Name {
					t.Errorf("ImagePullSecrets[%d].Name = %q, want %q", i, podSpec.ImagePullSecrets[i].Name, secret.Name)
				}
			}
		})
	}
}

func TestBuildServerDeploymentWithSecurityContext(t *testing.T) {
	t.Run("default security context applied", func(t *testing.T) {
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-agent",
				Namespace: "default",
			},
			Spec: kubeadpv1alpha1.AgentSpec{
				Port: 4096,
			},
		}

		cfg := agentConfig{
			workspaceDir: "/workspace",
		}

		deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

		if deployment == nil {
			t.Fatal("BuildServerDeployment returned nil")
		}

		container := deployment.Spec.Template.Spec.Containers[0]
		if container.SecurityContext == nil {
			t.Fatal("server container SecurityContext should not be nil")
		}
		if container.SecurityContext.AllowPrivilegeEscalation == nil || *container.SecurityContext.AllowPrivilegeEscalation != false {
			t.Errorf("AllowPrivilegeEscalation should be false")
		}
		if container.SecurityContext.Capabilities == nil || len(container.SecurityContext.Capabilities.Drop) != 1 || container.SecurityContext.Capabilities.Drop[0] != "ALL" {
			t.Errorf("Capabilities.Drop should be [ALL]")
		}

		// Init containers should also have default security context
		for _, ic := range deployment.Spec.Template.Spec.InitContainers {
			if ic.SecurityContext == nil {
				t.Errorf("init container %q SecurityContext should not be nil", ic.Name)
				continue
			}
			if ic.SecurityContext.AllowPrivilegeEscalation == nil || *ic.SecurityContext.AllowPrivilegeEscalation != false {
				t.Errorf("init container %q AllowPrivilegeEscalation should be false", ic.Name)
			}
		}
	})

	t.Run("custom security context on server container", func(t *testing.T) {
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-agent",
				Namespace: "default",
			},
			Spec: kubeadpv1alpha1.AgentSpec{
				Port: 4096,
			},
		}

		runAsNonRoot := true
		cfg := agentConfig{
			workspaceDir: "/workspace",
			podSpec: &kubeadpv1alpha1.AgentPodSpec{
				SecurityContext: &corev1.SecurityContext{
					RunAsNonRoot: &runAsNonRoot,
				},
			},
		}

		deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

		if deployment == nil {
			t.Fatal("BuildServerDeployment returned nil")
		}

		container := deployment.Spec.Template.Spec.Containers[0]
		if container.SecurityContext == nil {
			t.Fatal("server container SecurityContext should not be nil")
		}
		if container.SecurityContext.RunAsNonRoot == nil || *container.SecurityContext.RunAsNonRoot != true {
			t.Errorf("custom SecurityContext RunAsNonRoot should be true")
		}

		// Init containers should still use default security context
		for _, ic := range deployment.Spec.Template.Spec.InitContainers {
			if ic.SecurityContext == nil {
				t.Errorf("init container %q SecurityContext should not be nil", ic.Name)
				continue
			}
			if ic.SecurityContext.AllowPrivilegeEscalation == nil || *ic.SecurityContext.AllowPrivilegeEscalation != false {
				t.Errorf("init container %q should use default AllowPrivilegeEscalation=false", ic.Name)
			}
		}
	})
}

func TestBuildServerDeploymentWithCABundle(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		caBundle: &kubeadpv1alpha1.CABundleConfig{
			ConfigMapRef: &kubeadpv1alpha1.CABundleReference{
				Name: "corp-ca-bundle",
				Key:  "ca-bundle.crt",
			},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	// Verify CA bundle volume exists
	var foundCAVolume bool
	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		if vol.Name == CABundleVolumeName {
			foundCAVolume = true
			if vol.ConfigMap == nil {
				t.Fatalf("CA bundle volume should have ConfigMap source")
			}
			if vol.ConfigMap.Name != "corp-ca-bundle" {
				t.Errorf("CA volume ConfigMap.Name = %q, want %q", vol.ConfigMap.Name, "corp-ca-bundle")
			}
		}
	}
	if !foundCAVolume {
		t.Fatalf("CA bundle volume %q not found", CABundleVolumeName)
	}

	// Verify all init containers have the CA mount and env
	for _, ic := range deployment.Spec.Template.Spec.InitContainers {
		var hasCAMount bool
		for _, vm := range ic.VolumeMounts {
			if vm.Name == CABundleVolumeName && vm.MountPath == CABundleMountPath && vm.ReadOnly {
				hasCAMount = true
			}
		}
		if !hasCAMount {
			t.Errorf("init container %q missing CA bundle volume mount", ic.Name)
		}

		var hasCAEnv bool
		for _, env := range ic.Env {
			if env.Name == CustomCACertEnvVar && env.Value == CABundleMountPath+"/"+CABundleFileName {
				hasCAEnv = true
			}
		}
		if !hasCAEnv {
			t.Errorf("init container %q missing %s env var", ic.Name, CustomCACertEnvVar)
		}
	}

	// Verify server container has the CA mount and env
	container := deployment.Spec.Template.Spec.Containers[0]
	var hasCAMount bool
	for _, vm := range container.VolumeMounts {
		if vm.Name == CABundleVolumeName && vm.MountPath == CABundleMountPath && vm.ReadOnly {
			hasCAMount = true
		}
	}
	if !hasCAMount {
		t.Errorf("server container missing CA bundle volume mount")
	}

	var hasCAEnv bool
	for _, env := range container.Env {
		if env.Name == CustomCACertEnvVar && env.Value == CABundleMountPath+"/"+CABundleFileName {
			hasCAEnv = true
		}
	}
	if !hasCAEnv {
		t.Errorf("server container missing %s env var", CustomCACertEnvVar)
	}
}

func TestBuildServerSessionPVC(t *testing.T) {
	storageClass := "gp3"

	tests := []struct {
		name             string
		persistence      *kubeadpv1alpha1.PersistenceConfig
		wantNil          bool
		wantSize         string
		wantStorageClass *string
	}{
		{
			name:        "no persistence",
			persistence: nil,
			wantNil:     false,
			wantSize:    DefaultSessionPVCSize,
		},
		{
			name:        "persistence with nil sessions",
			persistence: &kubeadpv1alpha1.PersistenceConfig{},
			wantNil:     false,
			wantSize:    DefaultSessionPVCSize,
		},
		{
			name: "sessions with defaults",
			persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{},
			},
			wantNil:  false,
			wantSize: DefaultSessionPVCSize,
		},
		{
			name: "sessions with custom size and storage class",
			persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{
					Size:             "5Gi",
					StorageClassName: &storageClass,
				},
			},
			wantNil:          false,
			wantSize:         "5Gi",
			wantStorageClass: &storageClass,
		},
	}

	// Test invalid size returns error instead of panicking
	t.Run("invalid size returns error", func(t *testing.T) {
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-agent",
				Namespace: "default",
			},
			Spec: kubeadpv1alpha1.AgentSpec{
				Port: 4096,
				Persistence: &kubeadpv1alpha1.PersistenceConfig{
					Sessions: &kubeadpv1alpha1.VolumePersistence{
						Size: "invalid-size",
					},
				},
			},
		}
		pvc, err := BuildServerSessionPVC(agent)
		if err == nil {
			t.Fatal("expected error for invalid size, got nil")
		}
		if pvc != nil {
			t.Fatal("expected nil PVC on error")
		}
	})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-agent",
					Namespace: "default",
				},
				Spec: kubeadpv1alpha1.AgentSpec{
					Port:        4096,
					Persistence: tt.persistence,
				},
			}

			pvc, err := BuildServerSessionPVC(agent)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if pvc == nil {
				t.Fatal("expected non-nil PVC")
			}

			// Verify name
			expectedName := "test-agent" + ServerSessionPVCSuffix
			if pvc.Name != expectedName {
				t.Errorf("PVC name = %q, want %q", pvc.Name, expectedName)
			}

			// Verify namespace
			if pvc.Namespace != "default" {
				t.Errorf("PVC namespace = %q, want %q", pvc.Namespace, "default")
			}

			// Verify access mode
			if len(pvc.Spec.AccessModes) != 1 || pvc.Spec.AccessModes[0] != corev1.ReadWriteOnce {
				t.Errorf("PVC access modes = %v, want [ReadWriteOnce]", pvc.Spec.AccessModes)
			}

			// Verify size
			storageReq := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
			if storageReq.String() != tt.wantSize {
				t.Errorf("PVC size = %q, want %q", storageReq.String(), tt.wantSize)
			}

			// Verify storage class
			if tt.wantStorageClass != nil {
				if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != *tt.wantStorageClass {
					t.Errorf("PVC storageClassName = %v, want %q", pvc.Spec.StorageClassName, *tt.wantStorageClass)
				}
			} else {
				if pvc.Spec.StorageClassName != nil {
					t.Errorf("PVC storageClassName = %q, want nil", *pvc.Spec.StorageClassName)
				}
			}

			// Verify labels
			if pvc.Labels[AgentLabelKey] != "test-agent" {
				t.Errorf("PVC agent label = %q, want %q", pvc.Labels[AgentLabelKey], "test-agent")
			}
		})
	}
}

func TestBuildServerDeployment_WithSessionPersistence(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Port: 4096,
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{
					Size: "2Gi",
				},
			},
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	// Verify session PVC volume exists
	var foundVolume bool
	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		if vol.Name == ServerSessionVolumeName {
			foundVolume = true
			if vol.PersistentVolumeClaim == nil {
				t.Error("session volume should be a PVC")
			} else if vol.PersistentVolumeClaim.ClaimName != ServerSessionPVCName("test-agent") {
				t.Errorf("PVC claim name = %q, want %q", vol.PersistentVolumeClaim.ClaimName, ServerSessionPVCName("test-agent"))
			}
		}
	}
	if !foundVolume {
		t.Error("session PVC volume not found")
	}

	// Verify session volume mount exists on server container
	container := deployment.Spec.Template.Spec.Containers[0]
	var foundMount bool
	for _, mount := range container.VolumeMounts {
		if mount.Name == ServerSessionVolumeName {
			foundMount = true
			if mount.MountPath != ServerSessionMountPath {
				t.Errorf("mount path = %q, want %q", mount.MountPath, ServerSessionMountPath)
			}
		}
	}
	if !foundMount {
		t.Error("session volume mount not found on server container")
	}

	// Verify AGENT_RUN_STATE_ROOT env var points at the mounted session path
	var foundEnv bool
	for _, env := range container.Env {
		if env.Name == "AGENT_RUN_STATE_ROOT" {
			foundEnv = true
			if env.Value != ServerSessionMountPath {
				t.Errorf("%s = %q, want %q", "AGENT_RUN_STATE_ROOT", env.Value, ServerSessionMountPath)
			}
		}
	}
	if !foundEnv {
		t.Errorf("AGENT_RUN_STATE_ROOT env var not found")
	}
}

func TestBuildServerDeployment_WithoutSessionPersistence(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	// Verify session PVC volume is always created
	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		if vol.Name == ServerSessionVolumeName && vol.PersistentVolumeClaim == nil {
			t.Error("session PVC volume should always be present")
		}
		if vol.Name == ServerSessionVolumeName && vol.EmptyDir != nil {
			t.Error("session volume should not be emptyDir")
		}
	}

	// Verify no OPENCODE_DB env var (the worker now persists under
	// AGENT_RUN_STATE_ROOT; the legacy OPENCODE_DB is gone).
	container := deployment.Spec.Template.Spec.Containers[0]
	for _, env := range container.Env {
		if env.Name == "OPENCODE_DB" {
			t.Errorf("OPENCODE_DB env var should not be present")
		}
	}
}

func TestBuildServerWorkspacePVC(t *testing.T) {
	storageClass := "gp3"

	tests := []struct {
		name             string
		persistence      *kubeadpv1alpha1.PersistenceConfig
		wantNil          bool
		wantSize         string
		wantStorageClass *string
	}{
		{
			name:        "no persistence",
			persistence: nil,
			wantNil:     false,
			wantSize:    DefaultWorkspacePVCSize,
		},
		{
			name:        "persistence with nil workspace",
			persistence: &kubeadpv1alpha1.PersistenceConfig{},
			wantNil:     false,
			wantSize:    DefaultWorkspacePVCSize,
		},
		{
			name: "workspace with defaults",
			persistence: &kubeadpv1alpha1.PersistenceConfig{
				Workspace: &kubeadpv1alpha1.VolumePersistence{},
			},
			wantNil:  false,
			wantSize: DefaultWorkspacePVCSize,
		},
		{
			name: "workspace with custom size and storage class",
			persistence: &kubeadpv1alpha1.PersistenceConfig{
				Workspace: &kubeadpv1alpha1.VolumePersistence{
					Size:             "50Gi",
					StorageClassName: &storageClass,
				},
			},
			wantNil:          false,
			wantSize:         "50Gi",
			wantStorageClass: &storageClass,
		},
	}

	t.Run("invalid size returns error", func(t *testing.T) {
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Port: 4096,
				Persistence: &kubeadpv1alpha1.PersistenceConfig{
					Workspace: &kubeadpv1alpha1.VolumePersistence{Size: "invalid"},
				},
			},
		}
		pvc, err := BuildServerWorkspacePVC(agent)
		if err == nil {
			t.Fatal("expected error for invalid size")
		}
		if pvc != nil {
			t.Fatal("expected nil PVC on error")
		}
	})

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
				Spec: kubeadpv1alpha1.AgentSpec{
					Port:        4096,
					Persistence: tt.persistence,
				},
			}

			pvc, err := BuildServerWorkspacePVC(agent)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if pvc == nil {
				t.Fatal("expected non-nil PVC")
			}

			expectedName := "test-agent" + ServerWorkspacePVCSuffix
			if pvc.Name != expectedName {
				t.Errorf("PVC name = %q, want %q", pvc.Name, expectedName)
			}
			if len(pvc.Spec.AccessModes) != 1 || pvc.Spec.AccessModes[0] != corev1.ReadWriteOnce {
				t.Errorf("PVC access modes = %v, want [ReadWriteOnce]", pvc.Spec.AccessModes)
			}
			storageReq := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
			if storageReq.String() != tt.wantSize {
				t.Errorf("PVC size = %q, want %q", storageReq.String(), tt.wantSize)
			}
			if tt.wantStorageClass != nil {
				if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != *tt.wantStorageClass {
					t.Errorf("PVC storageClassName = %v, want %q", pvc.Spec.StorageClassName, *tt.wantStorageClass)
				}
			}
		})
	}
}

func TestBuildServerDeployment_WithWorkspacePersistence(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Port: 4096,
			Persistence: &kubeadpv1alpha1.PersistenceConfig{
				Workspace: &kubeadpv1alpha1.VolumePersistence{Size: "20Gi"},
			},
		},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	// Verify workspace volume is a PVC (not EmptyDir)
	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		if vol.Name == WorkspaceVolumeName {
			if vol.PersistentVolumeClaim == nil {
				t.Error("workspace volume should be a PVC when persistence is configured")
			} else if vol.PersistentVolumeClaim.ClaimName != ServerWorkspacePVCName("test-agent") {
				t.Errorf("workspace PVC claim = %q, want %q", vol.PersistentVolumeClaim.ClaimName, ServerWorkspacePVCName("test-agent"))
			}
			if vol.EmptyDir != nil {
				t.Error("workspace volume should not be EmptyDir when persistence is configured")
			}
			return
		}
	}
	t.Error("workspace volume not found")
}

func TestBuildServerDeployment_SuspendedAgentStillBuildsDeployment(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Port:    4096,
			Suspend: true,
		},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment should return non-nil even when suspended")
	}
	// BuildServerDeployment always sets replicas=1; controller overrides for suspend
	if *deployment.Spec.Replicas != 1 {
		t.Errorf("replicas = %d, want 1", *deployment.Spec.Replicas)
	}
}

func TestBuildServerDeployment_WithoutWorkspacePersistence(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	// Verify workspace volume is PVC (always persistent)
	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		if vol.Name == WorkspaceVolumeName {
			if vol.EmptyDir != nil {
				t.Error("workspace volume should not be EmptyDir")
			}
			if vol.PersistentVolumeClaim == nil {
				t.Error("workspace volume should be PVC")
			}
			return
		}
	}
	t.Error("workspace volume not found")
}

// TestBuildServerDeployment_WithPodSpecAnnotations verifies that user-provided
// podSpec.annotations are applied to the Deployment pod template and merged
// with controller-managed (git-hash) annotations. See issue #280.
func TestBuildServerDeployment_WithPodSpecAnnotations(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "annot-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{Port: 4096},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
		podSpec: &kubeadpv1alpha1.AgentPodSpec{
			Annotations: map[string]string{
				"checksum/config": "deadbeef",
			},
		},
	}

	gitMounts := []gitMount{
		{
			contextName:  "agent-config",
			repository:   "https://github.com/org/config.git",
			ref:          "main",
			mountPath:    "/workspace/config",
			depth:        1,
			syncEnabled:  true,
			syncInterval: 10 * time.Minute,
		},
	}
	gitHashAnnotations := map[string]string{
		"kubeadp.io/git-hash-agent-config": "abc123def456",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, gitMounts, gitHashAnnotations)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	ann := deployment.Spec.Template.Annotations
	if ann == nil {
		t.Fatal("expected pod template annotations, got nil")
	}
	// Controller-managed annotation preserved
	if ann["kubeadp.io/git-hash-agent-config"] != "abc123def456" {
		t.Errorf("git hash annotation = %q, want %q", ann["kubeadp.io/git-hash-agent-config"], "abc123def456")
	}
	// User annotation present
	if ann["checksum/config"] != "deadbeef" {
		t.Errorf("user annotation checksum/config = %q, want %q", ann["checksum/config"], "deadbeef")
	}
}

// TestBuildServerDeployment_PodSpecAnnotationsNoGitHash verifies user
// annotations are applied even when there are no controller-managed annotations.
func TestBuildServerDeployment_PodSpecAnnotationsNoGitHash(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "annot-agent-2",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{Port: 4096},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
		podSpec: &kubeadpv1alpha1.AgentPodSpec{
			Annotations: map[string]string{
				"owner": "team-ai",
			},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	ann := deployment.Spec.Template.Annotations
	if ann == nil {
		t.Fatal("expected pod template annotations, got nil")
	}
	if ann["owner"] != "team-ai" {
		t.Errorf("user annotation owner = %q, want %q", ann["owner"], "team-ai")
	}
}

// TestBuildServerDeployment_NoAnnotationsStaysNil verifies that when neither
// controller-managed annotations nor user podSpec.annotations are provided, the
// pod template Annotations stay nil (matching pre-#280 behavior) instead of
// becoming an empty map, so the change does not needlessly churn the pod
// template on upgrade.
func TestBuildServerDeployment_NoAnnotationsStaysNil(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "no-annot-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{Port: 4096},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	if deployment.Spec.Template.Annotations != nil {
		t.Errorf("expected pod template Annotations to stay nil when no annotations are configured, got %v", deployment.Spec.Template.Annotations)
	}
}

func TestHashConfigMapData(t *testing.T) {
	tests := []struct {
		name      string
		data      map[string]string
		wantEmpty bool
	}{
		{
			name:      "nil map returns empty",
			data:      nil,
			wantEmpty: true,
		},
		{
			name:      "empty map returns empty",
			data:      map[string]string{},
			wantEmpty: true,
		},
		{
			name: "single entry produces hash",
			data: map[string]string{
				"config.json": `{"model":"test"}`,
			},
			wantEmpty: false,
		},
		{
			name: "multiple entries produce hash",
			data: map[string]string{
				"config.json": `{"model":"test"}`,
				"context.md":  "some context",
			},
			wantEmpty: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := hashConfigMapData(tt.data)
			if tt.wantEmpty {
				if got != "" {
					t.Errorf("hashConfigMapData() = %q, want empty", got)
				}
				return
			}
			if got == "" {
				t.Error("hashConfigMapData() returned empty, want non-empty hash")
			}
			if len(got) != 16 {
				t.Errorf("hashConfigMapData() length = %d, want 16", len(got))
			}
		})
	}

	// Determinism: same data produces same hash
	t.Run("deterministic", func(t *testing.T) {
		data := map[string]string{
			"a": "1",
			"b": "2",
			"c": "3",
		}
		h1 := hashConfigMapData(data)
		h2 := hashConfigMapData(data)
		if h1 != h2 {
			t.Errorf("hashConfigMapData() not deterministic: %q != %q", h1, h2)
		}
	})

	// Different data produces different hash
	t.Run("different data produces different hash", func(t *testing.T) {
		data1 := map[string]string{"config.json": `{"model":"a"}`}
		data2 := map[string]string{"config.json": `{"model":"b"}`}
		h1 := hashConfigMapData(data1)
		h2 := hashConfigMapData(data2)
		if h1 == h2 {
			t.Errorf("hashConfigMapData() produced same hash for different data: %q", h1)
		}
	})

	// Key change produces different hash
	t.Run("different keys produce different hash", func(t *testing.T) {
		data1 := map[string]string{"key1": "value"}
		data2 := map[string]string{"key2": "value"}
		h1 := hashConfigMapData(data1)
		h2 := hashConfigMapData(data2)
		if h1 == h2 {
			t.Errorf("hashConfigMapData() produced same hash for different keys: %q", h1)
		}
	})
}

func TestBuildServerDeployment_ContextHashAnnotation(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-ctx-hash",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
	}
	sysCfg := systemConfig{}

	// Simulate what the agent controller does: compute hash and inject into annotations
	configMapData := map[string]string{
		"tools-opencode.json": `{"skills":{"paths":["/skills/official-skills/skill-creator","/skills/official-skills/frontend-design"]}}`,
	}
	contextConfigMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-ctx-hash-server-context",
			Namespace: "default",
		},
		Data: configMapData,
	}

	annotations := map[string]string{
		ContextHashAnnotationKey: hashConfigMapData(configMapData),
	}

	deployment := BuildServerDeployment(agent, cfg, sysCfg, contextConfigMap, nil, nil, nil, annotations)

	// Verify annotation is present on pod template
	podAnnotations := deployment.Spec.Template.Annotations
	if podAnnotations == nil {
		t.Fatal("expected pod template annotations, got nil")
	}
	hash, ok := podAnnotations[ContextHashAnnotationKey]
	if !ok {
		t.Error("expected context hash annotation on pod template")
	}
	if len(hash) != 16 {
		t.Errorf("expected 16-char hash, got %q (len=%d)", hash, len(hash))
	}

	// Now change the config content and verify hash changes
	configMapData2 := map[string]string{
		"tools-opencode.json": `{"skills":{"paths":["/skills/official-skills/skill-creator","/skills/official-skills/frontend-design","/skills/official-skills/doc-coauthoring"]}}`,
	}
	annotations2 := map[string]string{
		ContextHashAnnotationKey: hashConfigMapData(configMapData2),
	}

	deployment2 := BuildServerDeployment(agent, cfg, sysCfg, contextConfigMap, nil, nil, nil, annotations2)
	hash2 := deployment2.Spec.Template.Annotations[ContextHashAnnotationKey]

	if hash == hash2 {
		t.Error("context hash should differ when ConfigMap content changes")
	}
}

func TestBuildServerService_WithExtraPorts(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "dind-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
			ExtraPorts: []kubeadpv1alpha1.ExtraPort{
				{Name: "webapp", Port: 3000},
				{Name: "vscode", Port: 8080, Protocol: corev1.ProtocolTCP},
			},
		},
	}

	service := BuildServerService(agent)
	if service == nil {
		t.Fatal("BuildServerService returned nil")
	}

	// Should have main port + 2 extra ports = 3 total
	if len(service.Spec.Ports) != 3 {
		t.Fatalf("expected 3 service ports, got %d", len(service.Spec.Ports))
	}

	// Main port
	if service.Spec.Ports[0].Name != "http" || service.Spec.Ports[0].Port != 4096 {
		t.Errorf("expected main port http:4096, got %s:%d", service.Spec.Ports[0].Name, service.Spec.Ports[0].Port)
	}
	if service.Spec.Ports[0].TargetPort.IntVal != 4096 {
		t.Errorf("expected main targetPort 4096, got %d", service.Spec.Ports[0].TargetPort.IntVal)
	}

	// Extra port 1
	if service.Spec.Ports[1].Name != "webapp" || service.Spec.Ports[1].Port != 3000 {
		t.Errorf("expected webapp:3000, got %s:%d", service.Spec.Ports[1].Name, service.Spec.Ports[1].Port)
	}
	if service.Spec.Ports[1].TargetPort.IntVal != 3000 {
		t.Errorf("expected webapp targetPort 3000, got %d", service.Spec.Ports[1].TargetPort.IntVal)
	}

	// Extra port 2
	if service.Spec.Ports[2].Name != "vscode" || service.Spec.Ports[2].Port != 8080 {
		t.Errorf("expected vscode:8080, got %s:%d", service.Spec.Ports[2].Name, service.Spec.Ports[2].Port)
	}
}

func TestBuildServerService_WithoutExtraPorts(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "simple-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	service := BuildServerService(agent)
	if len(service.Spec.Ports) != 1 {
		t.Fatalf("expected 1 service port, got %d", len(service.Spec.Ports))
	}
	if service.Spec.Ports[0].Name != "http" || service.Spec.Ports[0].Port != 4096 {
		t.Errorf("expected main port http:4096, got %s:%d", service.Spec.Ports[0].Name, service.Spec.Ports[0].Port)
	}
}

func TestBuildServerService_ExtraPortDefaultProtocol(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "proto-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Port: 4096,
			ExtraPorts: []kubeadpv1alpha1.ExtraPort{
				{Name: "no-proto", Port: 9090},                               // no protocol specified
				{Name: "udp-port", Port: 5353, Protocol: corev1.ProtocolUDP}, // explicit UDP
			},
		},
	}

	service := BuildServerService(agent)
	if len(service.Spec.Ports) != 3 {
		t.Fatalf("expected 3 service ports, got %d", len(service.Spec.Ports))
	}

	// Default protocol should be TCP
	if service.Spec.Ports[1].Protocol != corev1.ProtocolTCP {
		t.Errorf("expected default protocol TCP for no-proto, got %s", service.Spec.Ports[1].Protocol)
	}

	// Explicit UDP should be preserved
	if service.Spec.Ports[2].Protocol != corev1.ProtocolUDP {
		t.Errorf("expected UDP protocol for udp-port, got %s", service.Spec.Ports[2].Protocol)
	}
}

func TestBuildServerDeployment_WithExtraPorts(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "dind-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
			ExtraPorts: []kubeadpv1alpha1.ExtraPort{
				{Name: "webapp", Port: 3000},
				{Name: "vscode", Port: 8080, Protocol: corev1.ProtocolTCP},
				{Name: "metrics", Port: 9090, Protocol: corev1.ProtocolTCP},
			},
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		extraPorts:   agent.Spec.ExtraPorts,
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	container := deployment.Spec.Template.Spec.Containers[0]

	// Should have main port + 3 extra ports + liveness = 5 total
	if len(container.Ports) != 5 {
		t.Fatalf("expected 5 container ports, got %d", len(container.Ports))
	}

	// Main port
	if container.Ports[0].Name != "http" || container.Ports[0].ContainerPort != 4096 {
		t.Errorf("expected main port http:4096, got %s:%d", container.Ports[0].Name, container.Ports[0].ContainerPort)
	}

	// Extra ports
	expectedPorts := []struct {
		name     string
		port     int32
		protocol corev1.Protocol
	}{
		{"webapp", 3000, corev1.ProtocolTCP},
		{"vscode", 8080, corev1.ProtocolTCP},
		{"metrics", 9090, corev1.ProtocolTCP},
	}

	for i, expected := range expectedPorts {
		actual := container.Ports[i+1]
		if actual.Name != expected.name {
			t.Errorf("port[%d] name = %q, want %q", i+1, actual.Name, expected.name)
		}
		if actual.ContainerPort != expected.port {
			t.Errorf("port[%d] containerPort = %d, want %d", i+1, actual.ContainerPort, expected.port)
		}
		if actual.Protocol != expected.protocol {
			t.Errorf("port[%d] protocol = %q, want %q", i+1, actual.Protocol, expected.protocol)
		}
	}

	// Liveness port (dedicated endpoint probed by the kubelet)
	if container.Ports[4].Name != "liveness" ||
		container.Ports[4].ContainerPort != 4096+LivenessPortOffset {
		t.Errorf("expected liveness port liveness:%d, got %s:%d",
			4096+LivenessPortOffset, container.Ports[4].Name, container.Ports[4].ContainerPort)
	}
}

func TestBuildServerDeployment_WithoutExtraPorts(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "simple-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	container := deployment.Spec.Template.Spec.Containers[0]

	// Should have the main port and the liveness port
	if len(container.Ports) != 2 {
		t.Fatalf("expected 2 container ports, got %d", len(container.Ports))
	}
	if container.Ports[0].Name != "http" || container.Ports[0].ContainerPort != 4096 {
		t.Errorf("expected main port http:4096, got %s:%d", container.Ports[0].Name, container.Ports[0].ContainerPort)
	}
	if container.Ports[1].Name != "liveness" ||
		container.Ports[1].ContainerPort != 4096+LivenessPortOffset {
		t.Errorf("expected liveness port liveness:%d, got %s:%d",
			4096+LivenessPortOffset, container.Ports[1].Name, container.Ports[1].ContainerPort)
	}
}

func TestBuildServerDeployment_WithLifecycle(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vscode-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Port: 4096,
			PodSpec: &kubeadpv1alpha1.AgentPodSpec{
				Lifecycle: &corev1.Lifecycle{
					PostStart: &corev1.LifecycleHandler{
						Exec: &corev1.ExecAction{
							Command: []string{"/usr/local/bin/start-code-server.sh"},
						},
					},
				},
			},
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		podSpec:      agent.Spec.PodSpec,
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	container := deployment.Spec.Template.Spec.Containers[0]

	if container.Lifecycle == nil {
		t.Fatal("expected Lifecycle to be set on server container")
	}
	if container.Lifecycle.PostStart == nil {
		t.Fatal("expected PostStart to be set")
	}
	if container.Lifecycle.PostStart.Exec == nil {
		t.Fatal("expected PostStart.Exec to be set")
	}
	if len(container.Lifecycle.PostStart.Exec.Command) != 1 || container.Lifecycle.PostStart.Exec.Command[0] != "/usr/local/bin/start-code-server.sh" {
		t.Errorf("unexpected PostStart command: %v", container.Lifecycle.PostStart.Exec.Command)
	}
}

func TestBuildServerDeployment_WithoutLifecycle(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "simple-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	container := deployment.Spec.Template.Spec.Containers[0]

	if container.Lifecycle != nil {
		t.Errorf("expected Lifecycle to be nil when not configured, got %v", container.Lifecycle)
	}
}

func TestBuildServerDeployment_WithExtraVolumesAndMounts(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		podSpec: &kubeadpv1alpha1.AgentPodSpec{
			ExtraVolumes: []corev1.Volume{
				{
					Name: "shared-skills",
					VolumeSource: corev1.VolumeSource{
						NFS: &corev1.NFSVolumeSource{
							Server: "nfs.example.com",
							Path:   "/exports/skills",
						},
					},
				},
			},
			ExtraVolumeMounts: []corev1.VolumeMount{
				{
					Name:      "shared-skills",
					MountPath: "/workspace/.opencode/skills",
					ReadOnly:  true,
				},
			},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

	// Verify extra volumes are in deployment pod spec
	volumeNames := make(map[string]bool)
	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		volumeNames[vol.Name] = true
	}
	if !volumeNames["shared-skills"] {
		t.Error("expected 'shared-skills' volume in deployment pod spec")
	}
	// Controller-managed volumes should still be present
	if !volumeNames["tools"] {
		t.Error("expected 'tools' volume to still be present")
	}
	if !volumeNames["workspace"] {
		t.Error("expected 'workspace' volume to still be present")
	}

	// Verify extra volume mounts are on the server container
	container := deployment.Spec.Template.Spec.Containers[0]
	mountPaths := make(map[string]string)
	for _, vm := range container.VolumeMounts {
		mountPaths[vm.Name] = vm.MountPath
	}
	if mountPaths["shared-skills"] != "/workspace/.opencode/skills" {
		t.Errorf("expected 'shared-skills' mount at /workspace/.opencode/skills, got %q", mountPaths["shared-skills"])
	}

	// Verify extra volume mounts are NOT on init containers
	for _, initC := range deployment.Spec.Template.Spec.InitContainers {
		for _, vm := range initC.VolumeMounts {
			if vm.Name == "shared-skills" {
				t.Errorf("extra volume mount %q should not be on init container %q", vm.Name, initC.Name)
			}
		}
	}
}

func TestBuildServerDeployment_WithoutExtraVolumes(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)

	for _, vol := range deployment.Spec.Template.Spec.Volumes {
		if vol.Name == "shared-skills" {
			t.Errorf("unexpected extra volume %q when podSpec is nil", vol.Name)
		}
	}
}

func TestBuildServerDeployment_WithPlugins(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		plugins: []kubeadpv1alpha1.PluginSpec{
			{Name: "@example/my-plugin", Target: "server"},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	podSpec := deployment.Spec.Template.Spec

	// Should have plugin-init container
	hasPluginInit := false
	for _, c := range podSpec.InitContainers {
		if c.Name == "plugin-init" {
			hasPluginInit = true
		}
	}
	if !hasPluginInit {
		t.Error("expected plugin-init container in Deployment")
	}

	// Should have plugins volume
	hasPluginsVolume := false
	for _, v := range podSpec.Volumes {
		if v.Name == PluginsVolumeName {
			hasPluginsVolume = true
		}
	}
	if !hasPluginsVolume {
		t.Error("expected plugins volume in Deployment")
	}

	// Main container should have plugins mount (read-only)
	mainContainer := podSpec.Containers[0]
	hasPluginsMount := false
	for _, vm := range mainContainer.VolumeMounts {
		if vm.Name == PluginsVolumeName {
			hasPluginsMount = true
			if !vm.ReadOnly {
				t.Error("plugins mount should be read-only on main container")
			}
		}
	}
	if !hasPluginsMount {
		t.Error("expected plugins volume mount on main container")
	}
}

func TestBuildServerDeployment_WithTUIPlugins(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	t.Run("TUI plugin sets OPENCODE_TUI_CONFIG", func(t *testing.T) {
		cfg := agentConfig{
			workspaceDir: "/workspace",
			plugins: []kubeadpv1alpha1.PluginSpec{
				{Name: "@example/tui-plugin", Target: "tui"},
			},
		}
		deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
		mainContainer := deployment.Spec.Template.Spec.Containers[0]
		hasTUIConfig := false
		for _, env := range mainContainer.Env {
			if env.Name == OpenCodeTUIConfigEnvVar {
				hasTUIConfig = true
				if env.Value != OpenCodeTUIConfigPath {
					t.Errorf("OPENCODE_TUI_CONFIG = %q, want %q", env.Value, OpenCodeTUIConfigPath)
				}
			}
		}
		if !hasTUIConfig {
			t.Error("expected OPENCODE_TUI_CONFIG for TUI plugins")
		}
	})

	t.Run("server-only plugins do not set OPENCODE_TUI_CONFIG", func(t *testing.T) {
		cfg := agentConfig{
			workspaceDir: "/workspace",
			plugins: []kubeadpv1alpha1.PluginSpec{
				{Name: "@example/server-plugin", Target: "server"},
			},
		}
		deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
		mainContainer := deployment.Spec.Template.Spec.Containers[0]
		for _, env := range mainContainer.Env {
			if env.Name == OpenCodeTUIConfigEnvVar {
				t.Error("OPENCODE_TUI_CONFIG should not be set for server-only plugins")
			}
		}
	})
}

// --- Tests for extraEnv and systemContainers ---

func TestBuildServerDeployment_ExtraEnvAllContainers(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Port: 4096},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
		extraEnv: []corev1.EnvVar{
			{Name: "CORP_REGISTRY", Value: "registry.corp.example.com"},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	podSpec := deployment.Spec.Template.Spec

	// Executor container must have extraEnv
	mainContainer := podSpec.Containers[0]
	if !hasEnvVar(mainContainer.Env, "CORP_REGISTRY", "registry.corp.example.com") {
		t.Error("executor container missing CORP_REGISTRY from extraEnv")
	}

	// All init containers must have extraEnv
	for _, ic := range podSpec.InitContainers {
		if !hasEnvVar(ic.Env, "CORP_REGISTRY", "registry.corp.example.com") {
			t.Errorf("init container %q missing CORP_REGISTRY from extraEnv", ic.Name)
		}
	}
}

func TestBuildServerDeployment_DefaultPort(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-default-port-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			// Port not specified — should use DefaultServerPort
		},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}
	container := deployment.Spec.Template.Spec.Containers[0]
	if container.Ports[0].ContainerPort != DefaultServerPort {
		t.Errorf("expected default port %d, got %d", DefaultServerPort, container.Ports[0].ContainerPort)
	}
}

func TestBuildServerDeployment_OTelEnabled(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "myns",
		},
		Spec: kubeadpv1alpha1.AgentSpec{},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	sysCfg := systemConfig{
		systemImage:           DefaultOperatorImage,
		systemImagePullPolicy: corev1.PullIfNotPresent,
		observability: &kubeadpv1alpha1.ObservabilitySpec{
			OpenTelemetry: &kubeadpv1alpha1.OpenTelemetryConfig{
				Enabled:  true,
				Endpoint: "http://otel-collector.observability:4318",
				ResourceAttributes: map[string]string{
					"kubeadp.cluster.name": "production",
				},
			},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, sysCfg, nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}

	container := deployment.Spec.Template.Spec.Containers[0]

	// Verify OTEL_EXPORTER_OTLP_ENDPOINT
	foundEndpoint := false
	for _, env := range container.Env {
		if env.Name == OtelExporterEndpointEnvVar {
			foundEndpoint = true
			if env.Value != "http://otel-collector.observability:4318" {
				t.Errorf("expected endpoint http://otel-collector.observability:4318, got %s", env.Value)
			}
		}
	}
	if !foundEndpoint {
		t.Error("expected OTEL_EXPORTER_OTLP_ENDPOINT to be set")
	}

	// Verify OTEL_RESOURCE_ATTRIBUTES contains agent info and Downward API pod name reference
	foundAttrs := false
	for _, env := range container.Env {
		if env.Name == OtelResourceAttributesEnvVar {
			foundAttrs = true
			for _, expected := range []string{
				"kubeadp.agent.name=test-agent",
				"k8s.namespace.name=myns",
				"kubeadp.cluster.name=production",
				"k8s.pod.name=$(OTEL_POD_NAME)",
			} {
				if !strings.Contains(env.Value, expected) {
					t.Errorf("expected OTEL_RESOURCE_ATTRIBUTES to contain %q, got %q", expected, env.Value)
				}
			}
			// Server-mode should NOT have kubeadp.job.name
			if strings.Contains(env.Value, "kubeadp.job.name=") {
				t.Errorf("OTEL_RESOURCE_ATTRIBUTES should not contain kubeadp.job.name for server-mode, got: %s", env.Value)
			}
		}
	}
	if !foundAttrs {
		t.Error("expected OTEL_RESOURCE_ATTRIBUTES to be set")
	}

	// Verify OTEL_POD_NAME env var uses Downward API (fieldRef: metadata.name)
	foundPodNameEnv := false
	for _, env := range container.Env {
		if env.Name == OtelPodNameEnvVar {
			foundPodNameEnv = true
			if env.ValueFrom == nil || env.ValueFrom.FieldRef == nil {
				t.Error("expected OTEL_POD_NAME to use Downward API fieldRef")
			}
			if env.ValueFrom.FieldRef.FieldPath != "metadata.name" {
				t.Errorf("expected OTEL_POD_NAME fieldRef metadata.name, got %s", env.ValueFrom.FieldRef.FieldPath)
			}
		}
	}
	if !foundPodNameEnv {
		t.Error("expected OTEL_POD_NAME env var to be set")
	}
}

func TestBuildServerDeployment_OTelEnableLLMTraces(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{},
	}
	cfg := agentConfig{
		workspaceDir: "/workspace",
	}

	sysCfg := systemConfig{
		systemImage:           DefaultOperatorImage,
		systemImagePullPolicy: corev1.PullIfNotPresent,
		observability: &kubeadpv1alpha1.ObservabilitySpec{
			OpenTelemetry: &kubeadpv1alpha1.OpenTelemetryConfig{
				Enabled:         true,
				Endpoint:        "http://otel-collector.observability:4318",
				EnableLLMTraces: true,
			},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, sysCfg, nil, nil, nil, nil, nil)
	container := deployment.Spec.Template.Spec.Containers[0]

	// Verify OPENCODE_CONFIG_CONTENT contains experimental.openTelemetry
	foundConfigContent := false
	for _, env := range container.Env {
		if env.Name == OpenCodeConfigContentEnvVar {
			foundConfigContent = true
			if !strings.Contains(env.Value, "openTelemetry") {
				t.Errorf("expected OPENCODE_CONFIG_CONTENT to contain openTelemetry, got %s", env.Value)
			}
		}
	}
	if !foundConfigContent {
		t.Error("expected OPENCODE_CONFIG_CONTENT to be set when enableLLMTraces is true")
	}
}

func TestBuildServerDeployment_Orchestrator(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orch-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			WorkspaceDir: "/workspace",
			Contexts: []kubeadpv1alpha1.ContextItem{
				{
					Type:      kubeadpv1alpha1.ContextTypeGit,
					MountPath: "repo",
					Git: &kubeadpv1alpha1.GitContext{
						Repository: "https://github.com/example/repo.git",
					},
				},
			},
		},
	}

	gm := []gitMount{{contextName: "repo", repository: "https://github.com/example/repo.git", mountPath: "/workspace/repo"}}
	dep := BuildServerDeployment(agent, agentConfig{}, systemConfig{}, nil, nil, nil, gm, nil)
	if len(dep.Spec.Template.Spec.Containers) == 0 {
		t.Fatal("expected at least one container")
	}
	main := dep.Spec.Template.Spec.Containers[0]
	if !strings.Contains(strings.Join(main.Command, " "), "kubeadp-agent orchestrator") {
		t.Fatalf("expected main container command to run kubeadp-agent orchestrator, got %v", main.Command)
	}

	var foundRoleEnv bool
	for _, e := range main.Env {
		if e.Name == "KUBEADP_ROLE" && e.Value == "orchestrator" {
			foundRoleEnv = true
			break
		}
	}
	if !foundRoleEnv {
		t.Fatalf("expected KUBEADP_ROLE=orchestrator in env, got %+v", main.Env)
	}

	volNames := map[string]bool{}
	for _, v := range dep.Spec.Template.Spec.Volumes {
		volNames[v.Name] = true
	}
	if !volNames[RepoSyncConfigVolumeName] {
		t.Fatalf("expected volume %q", RepoSyncConfigVolumeName)
	}

	var foundRepoSyncSidecar bool
	for _, c := range dep.Spec.Template.Spec.Containers {
		if c.Name == RepoSyncContainerName {
			foundRepoSyncSidecar = true
			var hasMount bool
			for _, m := range c.VolumeMounts {
				if m.MountPath == RepoSyncConfigPath {
					hasMount = true
					break
				}
			}
			if !hasMount {
				t.Fatalf("expected repo-sync sidecar to mount %q", RepoSyncConfigPath)
			}
		}
	}
	if !foundRepoSyncSidecar {
		t.Fatal("expected repo-sync sidecar container")
	}
}

func TestBuildServerDeployment_NoGitSyncOrGitInit(t *testing.T) {
	for _, hosts := range [][]kubeadpv1alpha1.AgentHost{{kubeadpv1alpha1.AgentHostJobs}, {kubeadpv1alpha1.AgentHostSessions}} {
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "agent-" + string(hosts[0]),
				Namespace: "default",
			},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:        hosts,
				WorkspaceDir: "/workspace",
				Contexts: []kubeadpv1alpha1.ContextItem{
					{
						Type:      kubeadpv1alpha1.ContextTypeGit,
						MountPath: "repo",
						Git: &kubeadpv1alpha1.GitContext{
							Repository: "https://github.com/example/repo.git",
						},
					},
				},
			},
		}
		gm := []gitMount{{contextName: "repo", repository: "https://github.com/example/repo.git", mountPath: "/workspace/repo"}}
		dep := BuildServerDeployment(agent, agentConfig{}, systemConfig{}, nil, nil, nil, gm, nil)
		for _, c := range append(dep.Spec.Template.Spec.InitContainers, dep.Spec.Template.Spec.Containers...) {
			if c.Name == "git-sync" || c.Name == "git-init" {
				t.Fatalf("hosts %v: unexpected legacy container %q", hosts, c.Name)
			}
		}
	}
}

func TestBuildServerDeployment_FSGroupDefaulting(t *testing.T) {
	int64Ptr := func(v int64) *int64 { return &v }
	boolPtr := func(v bool) *bool { return &v }

	tests := []struct {
		name           string
		persistence    *kubeadpv1alpha1.PersistenceConfig
		inputSC        *corev1.PodSecurityContext
		wantNilSC      bool
		wantFSGroup    *int64
		wantRunAsUser  *int64
		wantRunAsNonRt *bool
	}{
		{
			name:        "no persistence -> fsGroup 1000 still added (always persistent)",
			persistence: nil,
			inputSC:     &corev1.PodSecurityContext{RunAsUser: int64Ptr(1000), RunAsNonRoot: boolPtr(true)},
			wantFSGroup: int64Ptr(1000),
		},
		{
			name: "persistence + runAsUser 1000 and no fsGroup -> fsGroup 1000",
			persistence: &kubeadpv1alpha1.PersistenceConfig{
				Workspace: &kubeadpv1alpha1.VolumePersistence{Size: "10Gi"},
			},
			inputSC:     &corev1.PodSecurityContext{RunAsUser: int64Ptr(1000), RunAsNonRoot: boolPtr(true)},
			wantFSGroup: int64Ptr(1000),
		},
		{
			name: "persistence + runAsUser 2000 + runAsGroup 3000 -> fsGroup 3000",
			persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "2Gi"},
			},
			inputSC:     &corev1.PodSecurityContext{RunAsUser: int64Ptr(2000), RunAsGroup: int64Ptr(3000)},
			wantFSGroup: int64Ptr(3000),
		},
		{
			name: "explicit fsGroup 4000 kept",
			persistence: &kubeadpv1alpha1.PersistenceConfig{
				Workspace: &kubeadpv1alpha1.VolumePersistence{Size: "10Gi"},
			},
			inputSC:     &corev1.PodSecurityContext{RunAsUser: int64Ptr(1000), FSGroup: int64Ptr(4000)},
			wantFSGroup: int64Ptr(4000),
		},
		{
			name: "persistence + nil security context -> only fsGroup 1000",
			persistence: &kubeadpv1alpha1.PersistenceConfig{
				Sessions: &kubeadpv1alpha1.VolumePersistence{Size: "2Gi"},
			},
			inputSC:        nil,
			wantFSGroup:    int64Ptr(1000),
			wantRunAsUser:  nil,
			wantRunAsNonRt: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
				Spec: kubeadpv1alpha1.AgentSpec{
					Port:        4096,
					Persistence: tt.persistence,
				},
			}
			var podSpecCfg *kubeadpv1alpha1.AgentPodSpec
			if tt.inputSC != nil {
				podSpecCfg = &kubeadpv1alpha1.AgentPodSpec{PodSecurityContext: tt.inputSC}
			}
			cfg := agentConfig{
				workspaceDir: "/workspace",
				podSpec:      podSpecCfg,
			}

			dep := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
			if dep == nil {
				t.Fatal("BuildServerDeployment returned nil")
			}

			gotSC := dep.Spec.Template.Spec.SecurityContext
			if tt.wantNilSC {
				if gotSC != nil {
					t.Fatalf("SecurityContext = %+v, want nil", gotSC)
				}
				return
			}
			if gotSC == nil {
				t.Fatal("SecurityContext = nil, want non-nil")
			}
			if tt.wantFSGroup == nil {
				if gotSC.FSGroup != nil {
					t.Errorf("FSGroup = %d, want nil", *gotSC.FSGroup)
				}
			} else if gotSC.FSGroup == nil || *gotSC.FSGroup != *tt.wantFSGroup {
				t.Errorf("FSGroup = %v, want %d", gotSC.FSGroup, *tt.wantFSGroup)
			}

			if tt.inputSC == nil {
				if gotSC.RunAsUser != nil {
					t.Errorf("RunAsUser = %d, want nil", *gotSC.RunAsUser)
				}
				if gotSC.RunAsNonRoot != nil {
					t.Errorf("RunAsNonRoot = %v, want nil", *gotSC.RunAsNonRoot)
				}
			} else if tt.wantFSGroup != nil && tt.inputSC.FSGroup == nil {
				if tt.inputSC.FSGroup != nil {
					t.Errorf("input agentConfig PodSecurityContext.FSGroup was mutated to %d", *tt.inputSC.FSGroup)
				}
			}
		})
	}
}

// TestBuildServerDeployment_SandboxROPathsDefault verifies the operator-rendered
// default KUBEADP_SANDBOX_RO_PATHS: the Agent's context mount paths plus the
// built-in read-only directories, de-duplicated and sorted. An explicit
// worker.sandbox.roPaths or a KUBEADP_SANDBOX_RO_PATHS in podSpec.extraEnv is
// merged in without duplicates; invalid (relative or '..') entries are skipped.
func TestBuildServerDeployment_SandboxROPathsDefault(t *testing.T) {
	tests := []struct {
		name       string
		fileMounts []fileMount
		dirMounts  []dirMount
		worker     *kubeadpv1alpha1.WorkerConfig
		extraEnv   []corev1.EnvVar
		want       []string
	}{
		{
			name: "defaults only",
			want: []string{"/plugins", "/skills", "/tools", "/workspace/.kubeadp"},
		},
		{
			name:       "relative file mount joined to workspace",
			fileMounts: []fileMount{{filePath: "docs/context.md"}},
			want:       []string{"/plugins", "/skills", "/tools", "/workspace/.kubeadp", "/workspace/docs/context.md"},
		},
		{
			name:       "absolute file mount",
			fileMounts: []fileMount{{filePath: "/etc/motd"}},
			want:       []string{"/etc/motd", "/plugins", "/skills", "/tools", "/workspace/.kubeadp"},
		},
		{
			name:      "directory mount",
			dirMounts: []dirMount{{dirPath: "data", configMapName: "data-cm"}},
			want:      []string{"/plugins", "/skills", "/tools", "/workspace/.kubeadp", "/workspace/data"},
		},
		{
			name:   "explicit roPaths merged without duplicates",
			worker: &kubeadpv1alpha1.WorkerConfig{Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{ROPaths: []string{"/etc/ssl", "/skills"}}},
			want:   []string{"/etc/ssl", "/plugins", "/skills", "/tools", "/workspace/.kubeadp"},
		},
		{
			name:     "extraEnv ro paths merged",
			extraEnv: []corev1.EnvVar{{Name: "KUBEADP_SANDBOX_RO_PATHS", Value: "/etc/extra"}},
			want:     []string{"/etc/extra", "/plugins", "/skills", "/tools", "/workspace/.kubeadp"},
		},
		{
			name:   "invalid roPaths skipped fail closed",
			worker: &kubeadpv1alpha1.WorkerConfig{Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{ROPaths: []string{"relative", "/etc/a/../b", "/etc/ssl"}}},
			want:   []string{"/etc/ssl", "/plugins", "/skills", "/tools", "/workspace/.kubeadp"},
		},
		{
			name:   "dots in a name are not a traversal",
			worker: &kubeadpv1alpha1.WorkerConfig{Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{ROPaths: []string{"/srv/a..b"}}},
			want:   []string{"/plugins", "/skills", "/srv/a..b", "/tools", "/workspace/.kubeadp"},
		},
		{
			name:     "dots in an extraEnv ro path are not a traversal",
			extraEnv: []corev1.EnvVar{{Name: "KUBEADP_SANDBOX_RO_PATHS", Value: "/srv/a..b"}},
			want:     []string{"/plugins", "/skills", "/srv/a..b", "/tools", "/workspace/.kubeadp"},
		},
		{
			name:     "invalid extraEnv ro paths skipped",
			extraEnv: []corev1.EnvVar{{Name: "KUBEADP_SANDBOX_RO_PATHS", Value: "relative:/etc/ssl"}},
			want:     []string{"/etc/ssl", "/plugins", "/skills", "/tools", "/workspace/.kubeadp"},
		},
		{
			name:     "dedup across sources",
			worker:   &kubeadpv1alpha1.WorkerConfig{Sandbox: &kubeadpv1alpha1.WorkerSandboxConfig{ROPaths: []string{"/etc/ssl", "/skills"}}},
			extraEnv: []corev1.EnvVar{{Name: "KUBEADP_SANDBOX_RO_PATHS", Value: "/etc/ssl"}},
			want:     []string{"/etc/ssl", "/plugins", "/skills", "/tools", "/workspace/.kubeadp"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
				Spec:       kubeadpv1alpha1.AgentSpec{Port: 4096},
			}
			cfg := agentConfig{
				workspaceDir: "/workspace",
				worker:       tt.worker,
				extraEnv:     tt.extraEnv,
			}
			deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, tt.fileMounts, tt.dirMounts, nil, nil)
			if deployment == nil {
				t.Fatal("BuildServerDeployment returned nil")
			}

			var got string
			found := false
			for _, env := range deployment.Spec.Template.Spec.Containers[0].Env {
				if env.Name == "KUBEADP_SANDBOX_RO_PATHS" {
					got = env.Value
					found = true
					break
				}
			}
			if !found {
				t.Fatal("KUBEADP_SANDBOX_RO_PATHS env var not found")
			}
			gotPaths := strings.Split(got, ":")
			want := append([]string(nil), tt.want...)
			if !reflect.DeepEqual(gotPaths, want) {
				t.Errorf("KUBEADP_SANDBOX_RO_PATHS = %v, want %v", gotPaths, want)
			}
		})
	}
}

func TestBuildServerDeployment_WithMCPServers(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Port:  4096,
		},
	}

	cfg := agentConfig{
		workspaceDir: "/workspace",
		mcpServers: []kubeadpv1alpha1.MCPServerSpec{
			{Name: "filesystem", Package: "@modelcontextprotocol/server-filesystem", Args: []string{"/workspace"}},
		},
	}

	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	podSpec := deployment.Spec.Template.Spec

	// MCP-only agents also get the plugin-init container (the shared install).
	hasPluginInit := false
	for _, c := range podSpec.InitContainers {
		if c.Name == "plugin-init" {
			hasPluginInit = true
		}
	}
	if !hasPluginInit {
		t.Error("expected plugin-init container in Deployment")
	}

	// The server list reaches the worker as JSON env var.
	var mcpEnv string
	for _, env := range podSpec.Containers[0].Env {
		if env.Name == MCPServersEnvName {
			mcpEnv = env.Value
		}
	}
	if mcpEnv == "" {
		t.Fatal("expected KUBEADP_MCP_SERVERS env var on the main container")
	}
	if !strings.Contains(mcpEnv, `"name":"filesystem"`) || !strings.Contains(mcpEnv, `"package":"@modelcontextprotocol/server-filesystem"`) {
		t.Errorf("KUBEADP_MCP_SERVERS = %q, missing the server payload", mcpEnv)
	}
}

func TestBuildServerDeployment_LivenessProbesOnDedicatedPort(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "ag", Namespace: "ns"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}, Port: 4096},
	}
	cfg := agentConfig{
		kubeadpImage:  "kubeadp:v1",
		workspaceDir:  "/workspace",
		emptyProjects: []string{"app"},
	}
	deployment := BuildServerDeployment(agent, cfg, defaultSystemConfig(), nil, nil, nil, nil, nil)
	if deployment == nil {
		t.Fatal("BuildServerDeployment returned nil")
	}
	var c *corev1.Container
	for i := range deployment.Spec.Template.Spec.Containers {
		if deployment.Spec.Template.Spec.Containers[i].Name == ServerContainerName {
			c = &deployment.Spec.Template.Spec.Containers[i]
		}
	}
	if c == nil {
		t.Fatal("server container not found")
	}

	apiPort := intstr.FromInt32(4096)
	livenessPort := intstr.FromInt32(4096 + LivenessPortOffset)

	// The startup and liveness probes target the dedicated liveness port so
	// they do not depend on the daemon's main runtime; the readiness probe
	// keeps the richer check on the API port.
	if c.StartupProbe == nil || c.StartupProbe.HTTPGet == nil ||
		c.StartupProbe.HTTPGet.Path != ServerStartupHealthPath ||
		c.StartupProbe.HTTPGet.Port != livenessPort {
		t.Errorf("startup probe = %+v, want /healthz on the liveness port", c.StartupProbe)
	}
	if c.LivenessProbe == nil || c.LivenessProbe.HTTPGet == nil ||
		c.LivenessProbe.HTTPGet.Path != ServerStartupHealthPath ||
		c.LivenessProbe.HTTPGet.Port != livenessPort {
		t.Errorf("liveness probe = %+v, want /healthz on the liveness port", c.LivenessProbe)
	}
	if c.LivenessProbe != nil {
		if c.LivenessProbe.PeriodSeconds != DefaultLivenessPeriodSeconds {
			t.Errorf("liveness period = %d, want %d", c.LivenessProbe.PeriodSeconds, DefaultLivenessPeriodSeconds)
		}
		if c.LivenessProbe.TimeoutSeconds != DefaultLivenessTimeoutSeconds {
			t.Errorf("liveness timeout = %d, want %d", c.LivenessProbe.TimeoutSeconds, DefaultLivenessTimeoutSeconds)
		}
		if c.LivenessProbe.FailureThreshold != DefaultLivenessFailureThreshold {
			t.Errorf("liveness failure threshold = %d, want %d", c.LivenessProbe.FailureThreshold, DefaultLivenessFailureThreshold)
		}
	}
	if c.ReadinessProbe == nil || c.ReadinessProbe.HTTPGet == nil ||
		c.ReadinessProbe.HTTPGet.Path != ServerHealthPath ||
		c.ReadinessProbe.HTTPGet.Port != apiPort {
		t.Errorf("readiness probe = %+v, want /readyz on the API port", c.ReadinessProbe)
	}

	// The daemon is told where to listen for the liveness endpoint.
	if v, ok := envValue(c.Env, LivenessListenEnv); !ok || v != fmt.Sprintf("0.0.0.0:%d", 4096+LivenessPortOffset) {
		t.Errorf("%s env = %q (ok=%v), want 0.0.0.0:%d", LivenessListenEnv, v, ok, 4096+LivenessPortOffset)
	}

	// The liveness port is declared on the container (probes only, never in
	// the Service).
	found := false
	for _, p := range c.Ports {
		if p.Name == "liveness" && p.ContainerPort == 4096+LivenessPortOffset {
			found = true
		}
	}
	if !found {
		t.Errorf("container ports %+v missing the liveness port %d", c.Ports, 4096+LivenessPortOffset)
	}
}

func TestApplyOrchestrator_LivenessProbesBackOnMainPort(t *testing.T) {
	agent := orchestratorTestAgent("orch-liveness")
	dep := BuildServerDeployment(agent, agentConfig{}, defaultSystemConfig(), nil, nil, nil, nil, nil)
	applyOrchestrator(dep, agent, agentConfig{}, nil, "hash", "")

	c := &dep.Spec.Template.Spec.Containers[0]
	mainPort := intstr.FromInt32(orchestratorPort(agent))

	// The orchestrator has no liveness thread: its probes go back to the
	// main port, whose /healthz is served by the orchestrator's own
	// dedicated HTTP thread.
	if c.StartupProbe == nil || c.StartupProbe.HTTPGet == nil ||
		c.StartupProbe.HTTPGet.Port != mainPort {
		t.Errorf("orchestrator startup probe = %+v, want the main port", c.StartupProbe)
	}
	if c.LivenessProbe == nil || c.LivenessProbe.HTTPGet == nil ||
		c.LivenessProbe.HTTPGet.Port != mainPort {
		t.Errorf("orchestrator liveness probe = %+v, want the main port", c.LivenessProbe)
	}
	if c.ReadinessProbe == nil || c.ReadinessProbe.HTTPGet == nil ||
		c.ReadinessProbe.HTTPGet.Port != mainPort {
		t.Errorf("orchestrator readiness probe = %+v, want the main port", c.ReadinessProbe)
	}
}
