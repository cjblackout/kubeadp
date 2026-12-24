// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// defaultSystemConfig returns a systemConfig with default values for testing.
func defaultSystemConfig() systemConfig {
	return systemConfig{
		systemImage:           DefaultOperatorImage,
		systemImagePullPolicy: corev1.PullIfNotPresent,
	}
}

func TestSanitizeConfigMapKey(t *testing.T) {
	tests := []struct {
		name     string
		filePath string
		want     string
	}{
		{
			name:     "simple path",
			filePath: "/workspace/job.md",
			want:     "workspace-job.md",
		},
		{
			name:     "nested path",
			filePath: "/workspace/guides/standards.md",
			want:     "workspace-guides-standards.md",
		},
		{
			name:     "deeply nested path",
			filePath: "/home/agent/.config/settings.json",
			want:     "home-agent-.config-settings.json",
		},
		{
			name:     "no leading slash",
			filePath: "workspace/job.md",
			want:     "workspace-job.md",
		},
		{
			name:     "single file",
			filePath: "/job.md",
			want:     "job.md",
		},
		{
			name:     "empty string",
			filePath: "",
			want:     "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitizeConfigMapKey(tt.filePath)
			if got != tt.want {
				t.Errorf("sanitizeConfigMapKey(%q) = %q, want %q", tt.filePath, got, tt.want)
			}
		})
	}
}

func TestInferImagePullPolicy(t *testing.T) {
	tests := []struct {
		image string
		want  corev1.PullPolicy
	}{
		{"ghcr.io/cjblackout/agent:latest", corev1.PullAlways},
		{"ghcr.io/cjblackout/agent", corev1.PullAlways},
		{"ghcr.io/cjblackout/agent:v0.0.18", corev1.PullIfNotPresent},
		{"ghcr.io/cjblackout/agent:1.3.13", corev1.PullIfNotPresent},
		{"ghcr.io/cjblackout/agent@sha256:abc123", corev1.PullIfNotPresent},
		{"registry.example.com:5000/image:latest", corev1.PullAlways},
		{"registry.example.com:5000/image", corev1.PullAlways},
		{"registry.example.com:5000/image:v1.0", corev1.PullIfNotPresent},
	}
	for _, tt := range tests {
		t.Run(tt.image, func(t *testing.T) {
			got := inferImagePullPolicy(tt.image)
			if got != tt.want {
				t.Errorf("inferImagePullPolicy(%q) = %v, want %v", tt.image, got, tt.want)
			}
		})
	}
}

func TestBoolPtr(t *testing.T) {
	trueVal := boolPtr(true)
	if trueVal == nil || *trueVal != true {
		t.Errorf("boolPtr(true) = %v, want *true", trueVal)
	}

	falseVal := boolPtr(false)
	if falseVal == nil || *falseVal != false {
		t.Errorf("boolPtr(false) = %v, want *false", falseVal)
	}
}

func TestGetParentDir(t *testing.T) {
	tests := []struct {
		name     string
		filePath string
		want     string
	}{
		{
			name:     "simple path",
			filePath: "/etc/github-app/script.sh",
			want:     "/etc/github-app",
		},
		{
			name:     "nested path",
			filePath: "/workspace/guides/standards.md",
			want:     "/workspace/guides",
		},
		{
			name:     "root level file",
			filePath: "/job.md",
			want:     "/",
		},
		{
			name:     "single file without path",
			filePath: "job.md",
			want:     "/",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getParentDir(tt.filePath)
			if got != tt.want {
				t.Errorf("getParentDir(%q) = %q, want %q", tt.filePath, got, tt.want)
			}
		})
	}
}

func TestIsUnderPath(t *testing.T) {
	tests := []struct {
		name     string
		filePath string
		basePath string
		want     bool
	}{
		{
			name:     "file under workspace",
			filePath: "/workspace/job.md",
			basePath: "/workspace",
			want:     true,
		},
		{
			name:     "nested file under workspace",
			filePath: "/workspace/guides/readme.md",
			basePath: "/workspace",
			want:     true,
		},
		{
			name:     "file not under workspace",
			filePath: "/etc/github-app/script.sh",
			basePath: "/workspace",
			want:     false,
		},
		{
			name:     "similar prefix but different path",
			filePath: "/workspace-foo/job.md",
			basePath: "/workspace",
			want:     false,
		},
		{
			name:     "exact match",
			filePath: "/workspace",
			basePath: "/workspace",
			want:     true,
		},
		{
			name:     "basePath with trailing slash",
			filePath: "/workspace/job.md",
			basePath: "/workspace/",
			want:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isUnderPath(tt.filePath, tt.basePath)
			if got != tt.want {
				t.Errorf("isUnderPath(%q, %q) = %v, want %v", tt.filePath, tt.basePath, got, tt.want)
			}
		})
	}
}

func TestSanitizeVolumeName(t *testing.T) {
	tests := []struct {
		name    string
		dirPath string
		want    string
	}{
		{
			name:    "simple path",
			dirPath: "/etc/github-app",
			want:    "ctx-etc-github-app",
		},
		{
			name:    "nested path",
			dirPath: "/home/user/.config",
			want:    "ctx-home-user-.config",
		},
		{
			name:    "uppercase path",
			dirPath: "/ETC/Config",
			want:    "ctx-etc-config",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sanitizeVolumeName(tt.dirPath)
			if got != tt.want {
				t.Errorf("sanitizeVolumeName(%q) = %q, want %q", tt.dirPath, got, tt.want)
			}
		})
	}
}

func TestBuildContextInitContainer(t *testing.T) {
	tests := []struct {
		name         string
		workspaceDir string
		fileMounts   []fileMount
		dirMounts    []dirMount
		wantEnvVars  map[string]string
	}{
		{
			name:         "with file mounts only",
			workspaceDir: "/workspace",
			fileMounts: []fileMount{
				{filePath: "/workspace/job.md"},
				{filePath: "/workspace/guides/readme.md"},
			},
			dirMounts: nil,
			wantEnvVars: map[string]string{
				"WORKSPACE_DIR":  "/workspace",
				"CONFIGMAP_PATH": "/configmap-files",
				"FILE_MAPPINGS":  `[{"key":"workspace-job.md","targetPath":"/workspace/job.md"},{"key":"workspace-guides-readme.md","targetPath":"/workspace/guides/readme.md"}]`,
			},
		},
		{
			name:         "with dir mounts only",
			workspaceDir: "/workspace",
			fileMounts:   nil,
			dirMounts: []dirMount{
				{dirPath: "/workspace/config", configMapName: "config-cm"},
				{dirPath: "/workspace/scripts", configMapName: "scripts-cm"},
			},
			wantEnvVars: map[string]string{
				"WORKSPACE_DIR":  "/workspace",
				"CONFIGMAP_PATH": "/configmap-files",
				"DIR_MAPPINGS":   `[{"sourcePath":"/configmap-dir-0","targetPath":"/workspace/config"},{"sourcePath":"/configmap-dir-1","targetPath":"/workspace/scripts"}]`,
			},
		},
		{
			name:         "with both file and dir mounts",
			workspaceDir: "/workspace",
			fileMounts: []fileMount{
				{filePath: "/workspace/job.md"},
			},
			dirMounts: []dirMount{
				{dirPath: "/workspace/guides", configMapName: "guides-cm"},
			},
			wantEnvVars: map[string]string{
				"WORKSPACE_DIR":  "/workspace",
				"CONFIGMAP_PATH": "/configmap-files",
				"FILE_MAPPINGS":  `[{"key":"workspace-job.md","targetPath":"/workspace/job.md"}]`,
				"DIR_MAPPINGS":   `[{"sourcePath":"/configmap-dir-0","targetPath":"/workspace/guides"}]`,
			},
		},
		{
			name:         "with custom workspace dir",
			workspaceDir: "/home/agent/work",
			fileMounts: []fileMount{
				{filePath: "/home/agent/work/job.md"},
			},
			dirMounts: nil,
			wantEnvVars: map[string]string{
				"WORKSPACE_DIR":  "/home/agent/work",
				"CONFIGMAP_PATH": "/configmap-files",
				"FILE_MAPPINGS":  `[{"key":"home-agent-work-job.md","targetPath":"/home/agent/work/job.md"}]`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			container := buildContextInitContainer(tt.workspaceDir, tt.fileMounts, tt.dirMounts, defaultSystemConfig())

			// Verify container name
			if container.Name != "context-init" {
				t.Errorf("Container.Name = %q, want %q", container.Name, "context-init")
			}

			// Verify image
			if container.Image != DefaultOperatorImage {
				t.Errorf("Container.Image = %q, want %q", container.Image, DefaultOperatorImage)
			}

			// Verify command uses /kubeadp context-init
			if len(container.Command) != 2 {
				t.Fatalf("len(Container.Command) = %d, want 2", len(container.Command))
			}
			if container.Command[0] != "/kubeadp" {
				t.Errorf("Container.Command[0] = %q, want %q", container.Command[0], "/kubeadp")
			}
			if container.Command[1] != "context-init" {
				t.Errorf("Container.Command[1] = %q, want %q", container.Command[1], "context-init")
			}

			// Verify environment variables
			envMap := make(map[string]string)
			for _, env := range container.Env {
				envMap[env.Name] = env.Value
			}

			for key, wantValue := range tt.wantEnvVars {
				gotValue, ok := envMap[key]
				if !ok {
					t.Errorf("Missing expected env var: %s", key)
					continue
				}
				if gotValue != wantValue {
					t.Errorf("Env[%s] = %q, want %q", key, gotValue, wantValue)
				}
			}

			// Verify no unexpected env vars for FILE_MAPPINGS/DIR_MAPPINGS
			if len(tt.fileMounts) == 0 {
				if _, ok := envMap["FILE_MAPPINGS"]; ok {
					t.Errorf("FILE_MAPPINGS should not be set when there are no file mounts")
				}
			}
			if len(tt.dirMounts) == 0 {
				if _, ok := envMap["DIR_MAPPINGS"]; ok {
					t.Errorf("DIR_MAPPINGS should not be set when there are no dir mounts")
				}
			}
		})
	}
}

// TestResolveMountPath tests the Tekton-style path resolution for mountPath.
// Paths starting with "/" are absolute, paths without "/" prefix are relative
// and get prefixed with workspaceDir.
func TestResolveMountPath(t *testing.T) {
	tests := []struct {
		name         string
		mountPath    string
		workspaceDir string
		want         string
	}{
		{
			name:         "empty path returns empty",
			mountPath:    "",
			workspaceDir: "/workspace",
			want:         "",
		},
		{
			name:         "absolute path unchanged",
			mountPath:    "/etc/config/app.conf",
			workspaceDir: "/workspace",
			want:         "/etc/config/app.conf",
		},
		{
			name:         "absolute path with workspace prefix unchanged",
			mountPath:    "/workspace/job.md",
			workspaceDir: "/workspace",
			want:         "/workspace/job.md",
		},
		{
			name:         "relative path gets prefixed",
			mountPath:    "guides/readme.md",
			workspaceDir: "/workspace",
			want:         "/workspace/guides/readme.md",
		},
		{
			name:         "simple filename gets prefixed",
			mountPath:    "job-context.md",
			workspaceDir: "/workspace",
			want:         "/workspace/job-context.md",
		},
		{
			name:         "dot-slash relative path gets prefixed",
			mountPath:    "./guides/readme.md",
			workspaceDir: "/workspace",
			want:         "/workspace/./guides/readme.md",
		},
		{
			name:         "relative path with custom workspaceDir",
			mountPath:    "config/settings.yaml",
			workspaceDir: "/home/agent",
			want:         "/home/agent/config/settings.yaml",
		},
		{
			name:         "deeply nested relative path",
			mountPath:    "a/b/c/d/file.txt",
			workspaceDir: "/workspace",
			want:         "/workspace/a/b/c/d/file.txt",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveMountPath(tt.mountPath, tt.workspaceDir)
			if got != tt.want {
				t.Errorf("resolveMountPath(%q, %q) = %q, want %q", tt.mountPath, tt.workspaceDir, got, tt.want)
			}
		})
	}
}

func TestBuildCABundleVolumeMountEnv_ConfigMap(t *testing.T) {
	caBundle := &kubeadpv1alpha1.CABundleConfig{
		ConfigMapRef: &kubeadpv1alpha1.CABundleReference{
			Name: "my-ca-bundle",
			Key:  "custom-ca.pem",
		},
	}

	volume, mount, env := buildCABundleVolumeMountEnv(caBundle)

	// Verify volume
	if volume.Name != CABundleVolumeName {
		t.Errorf("Volume.Name = %q, want %q", volume.Name, CABundleVolumeName)
	}
	if volume.ConfigMap == nil {
		t.Fatalf("Volume.ConfigMap should not be nil")
	}
	if volume.ConfigMap.Name != "my-ca-bundle" {
		t.Errorf("Volume.ConfigMap.Name = %q, want %q", volume.ConfigMap.Name, "my-ca-bundle")
	}
	if len(volume.ConfigMap.Items) != 1 {
		t.Fatalf("len(Volume.ConfigMap.Items) = %d, want 1", len(volume.ConfigMap.Items))
	}
	if volume.ConfigMap.Items[0].Key != "custom-ca.pem" {
		t.Errorf("Volume.ConfigMap.Items[0].Key = %q, want %q", volume.ConfigMap.Items[0].Key, "custom-ca.pem")
	}
	if volume.ConfigMap.Items[0].Path != CABundleFileName {
		t.Errorf("Volume.ConfigMap.Items[0].Path = %q, want %q", volume.ConfigMap.Items[0].Path, CABundleFileName)
	}

	// Verify mount
	if mount.Name != CABundleVolumeName {
		t.Errorf("Mount.Name = %q, want %q", mount.Name, CABundleVolumeName)
	}
	if mount.MountPath != CABundleMountPath {
		t.Errorf("Mount.MountPath = %q, want %q", mount.MountPath, CABundleMountPath)
	}
	if !mount.ReadOnly {
		t.Errorf("Mount.ReadOnly = false, want true")
	}

	// Verify env
	if env.Name != CustomCACertEnvVar {
		t.Errorf("Env.Name = %q, want %q", env.Name, CustomCACertEnvVar)
	}
	expectedEnvValue := CABundleMountPath + "/" + CABundleFileName
	if env.Value != expectedEnvValue {
		t.Errorf("Env.Value = %q, want %q", env.Value, expectedEnvValue)
	}
}

func TestBuildCABundleVolumeMountEnv_ConfigMapDefaultKey(t *testing.T) {
	caBundle := &kubeadpv1alpha1.CABundleConfig{
		ConfigMapRef: &kubeadpv1alpha1.CABundleReference{
			Name: "my-ca-bundle",
			// Key is empty - should default to DefaultCABundleConfigMapKey
		},
	}

	volume, _, _ := buildCABundleVolumeMountEnv(caBundle)

	if volume.ConfigMap == nil {
		t.Fatalf("Volume.ConfigMap should not be nil")
	}
	if len(volume.ConfigMap.Items) != 1 {
		t.Fatalf("len(Volume.ConfigMap.Items) = %d, want 1", len(volume.ConfigMap.Items))
	}
	if volume.ConfigMap.Items[0].Key != DefaultCABundleConfigMapKey {
		t.Errorf("Volume.ConfigMap.Items[0].Key = %q, want %q (default)", volume.ConfigMap.Items[0].Key, DefaultCABundleConfigMapKey)
	}
	if volume.ConfigMap.Items[0].Path != CABundleFileName {
		t.Errorf("Volume.ConfigMap.Items[0].Path = %q, want %q", volume.ConfigMap.Items[0].Path, CABundleFileName)
	}
}

func TestBuildCABundleVolumeMountEnv_Secret(t *testing.T) {
	caBundle := &kubeadpv1alpha1.CABundleConfig{
		SecretRef: &kubeadpv1alpha1.CABundleReference{
			Name: "my-ca-secret",
			Key:  "custom-ca.pem",
		},
	}

	volume, mount, env := buildCABundleVolumeMountEnv(caBundle)

	// Verify volume
	if volume.Name != CABundleVolumeName {
		t.Errorf("Volume.Name = %q, want %q", volume.Name, CABundleVolumeName)
	}
	if volume.Secret == nil {
		t.Fatalf("Volume.Secret should not be nil")
	}
	if volume.Secret.SecretName != "my-ca-secret" {
		t.Errorf("Volume.Secret.SecretName = %q, want %q", volume.Secret.SecretName, "my-ca-secret")
	}
	if len(volume.Secret.Items) != 1 {
		t.Fatalf("len(Volume.Secret.Items) = %d, want 1", len(volume.Secret.Items))
	}
	if volume.Secret.Items[0].Key != "custom-ca.pem" {
		t.Errorf("Volume.Secret.Items[0].Key = %q, want %q", volume.Secret.Items[0].Key, "custom-ca.pem")
	}
	if volume.Secret.Items[0].Path != CABundleFileName {
		t.Errorf("Volume.Secret.Items[0].Path = %q, want %q", volume.Secret.Items[0].Path, CABundleFileName)
	}

	// Verify mount
	if mount.Name != CABundleVolumeName {
		t.Errorf("Mount.Name = %q, want %q", mount.Name, CABundleVolumeName)
	}
	if mount.MountPath != CABundleMountPath {
		t.Errorf("Mount.MountPath = %q, want %q", mount.MountPath, CABundleMountPath)
	}
	if !mount.ReadOnly {
		t.Errorf("Mount.ReadOnly = false, want true")
	}

	// Verify env
	if env.Name != CustomCACertEnvVar {
		t.Errorf("Env.Name = %q, want %q", env.Name, CustomCACertEnvVar)
	}
	expectedEnvValue := CABundleMountPath + "/" + CABundleFileName
	if env.Value != expectedEnvValue {
		t.Errorf("Env.Value = %q, want %q", env.Value, expectedEnvValue)
	}
}

func TestBuildCABundleVolumeMountEnv_SecretDefaultKey(t *testing.T) {
	caBundle := &kubeadpv1alpha1.CABundleConfig{
		SecretRef: &kubeadpv1alpha1.CABundleReference{
			Name: "my-ca-secret",
			// Key is empty - should default to DefaultCABundleSecretKey
		},
	}

	volume, _, _ := buildCABundleVolumeMountEnv(caBundle)

	if volume.Secret == nil {
		t.Fatalf("Volume.Secret should not be nil")
	}
	if len(volume.Secret.Items) != 1 {
		t.Fatalf("len(Volume.Secret.Items) = %d, want 1", len(volume.Secret.Items))
	}
	if volume.Secret.Items[0].Key != DefaultCABundleSecretKey {
		t.Errorf("Volume.Secret.Items[0].Key = %q, want %q (default)", volume.Secret.Items[0].Key, DefaultCABundleSecretKey)
	}
	if volume.Secret.Items[0].Path != CABundleFileName {
		t.Errorf("Volume.Secret.Items[0].Path = %q, want %q", volume.Secret.Items[0].Path, CABundleFileName)
	}
}

func TestShellEscape(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"simple", "'simple'"},
		{"with space", "'with space'"},
		{"it's", `'it'\''s'`},
		{"a'b'c", `'a'\''b'\''c'`},
		{"", "''"},
	}
	for _, tt := range tests {
		got := shellEscape(tt.input)
		if got != tt.want {
			t.Errorf("shellEscape(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestSessionTitle(t *testing.T) {
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "my-job",
			Namespace: "test-ns",
			UID:       types.UID("abcdef12-3456-7890-abcd-ef1234567890"),
		},
	}
	title := sessionTitle(job)
	expected := "kubeadp/test-ns/my-job/abcdef12"
	if title != expected {
		t.Errorf("sessionTitle = %q, want %q", title, expected)
	}

	// Verify deterministic (same input = same output)
	title2 := sessionTitle(job)
	if title != title2 {
		t.Errorf("sessionTitle should be deterministic, got %q and %q", title, title2)
	}

	// Verify different UID produces different title
	job2 := job.DeepCopy()
	job2.UID = types.UID("99999999-0000-1111-2222-333344445555")
	title3 := sessionTitle(job2)
	if title == title3 {
		t.Errorf("different UIDs should produce different titles, both got %q", title)
	}
}

func TestBuildProxyEnvVars(t *testing.T) {
	tests := []struct {
		name          string
		proxy         *kubeadpv1alpha1.ProxyConfig
		clusterDomain string
		wantEnvs      map[string]string // expected env var name -> value
		wantNil       bool
	}{
		{
			name:          "nil proxy returns nil",
			proxy:         nil,
			clusterDomain: "cluster.local",
			wantNil:       true,
		},
		{
			name: "only httpProxy set",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
			},
			clusterDomain: "cluster.local",
			wantEnvs: map[string]string{
				"HTTP_PROXY": "http://proxy:8080",
				"http_proxy": "http://proxy:8080",
				"NO_PROXY":   ".svc,.cluster.local",
				"no_proxy":   ".svc,.cluster.local",
			},
		},
		{
			name: "only httpProxy set with custom cluster domain",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
			},
			clusterDomain: "custom.local",
			wantEnvs: map[string]string{
				"HTTP_PROXY": "http://proxy:8080",
				"http_proxy": "http://proxy:8080",
				"NO_PROXY":   ".svc,.custom.local",
				"no_proxy":   ".svc,.custom.local",
			},
		},
		{
			name: "only httpsProxy set",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpsProxy: "http://proxy:8443",
			},
			clusterDomain: "cluster.local",
			wantEnvs: map[string]string{
				"HTTPS_PROXY": "http://proxy:8443",
				"https_proxy": "http://proxy:8443",
				"NO_PROXY":    ".svc,.cluster.local",
				"no_proxy":    ".svc,.cluster.local",
			},
		},
		{
			name: "only httpsProxy set with custom cluster domain",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpsProxy: "http://proxy:8443",
			},
			clusterDomain: "custom.local",
			wantEnvs: map[string]string{
				"HTTPS_PROXY": "http://proxy:8443",
				"https_proxy": "http://proxy:8443",
				"NO_PROXY":    ".svc,.custom.local",
				"no_proxy":    ".svc,.custom.local",
			},
		},
		{
			name: "full config with all three fields",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy:  "http://proxy:8080",
				HttpsProxy: "http://proxy:8443",
				NoProxy:    "localhost,127.0.0.1",
			},
			clusterDomain: "cluster.local",
			wantEnvs: map[string]string{
				"HTTP_PROXY":  "http://proxy:8080",
				"http_proxy":  "http://proxy:8080",
				"HTTPS_PROXY": "http://proxy:8443",
				"https_proxy": "http://proxy:8443",
				"NO_PROXY":    "localhost,127.0.0.1,.svc,.cluster.local",
				"no_proxy":    "localhost,127.0.0.1,.svc,.cluster.local",
			},
		},
		{
			name: "full config with all three fields and custom cluster domain",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy:  "http://proxy:8080",
				HttpsProxy: "http://proxy:8443",
				NoProxy:    "localhost,127.0.0.1",
			},
			clusterDomain: "custom.local",
			wantEnvs: map[string]string{
				"HTTP_PROXY":  "http://proxy:8080",
				"http_proxy":  "http://proxy:8080",
				"HTTPS_PROXY": "http://proxy:8443",
				"https_proxy": "http://proxy:8443",
				"NO_PROXY":    "localhost,127.0.0.1,.svc,.custom.local",
				"no_proxy":    "localhost,127.0.0.1,.svc,.custom.local",
			},
		},
		{
			name: "noProxy auto-appends .svc,.cluster.local when not present",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
				NoProxy:   "10.0.0.0/8,172.16.0.0/12",
			},
			clusterDomain: "cluster.local",
			wantEnvs: map[string]string{
				"NO_PROXY": "10.0.0.0/8,172.16.0.0/12,.svc,.cluster.local",
				"no_proxy": "10.0.0.0/8,172.16.0.0/12,.svc,.cluster.local",
			},
		},
		{
			name: "noProxy auto-appends .svc,.custom.local when not present and custom cluster domain specified",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
				NoProxy:   "10.0.0.0/8,172.16.0.0/12",
			},
			clusterDomain: "custom.local",
			wantEnvs: map[string]string{
				"NO_PROXY": "10.0.0.0/8,172.16.0.0/12,.svc,.custom.local",
				"no_proxy": "10.0.0.0/8,172.16.0.0/12,.svc,.custom.local",
			},
		},
		{
			name: "noProxy does not duplicate .svc if already present",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
				NoProxy:   "localhost,.svc,.cluster.local",
			},
			clusterDomain: "cluster.local",
			wantEnvs: map[string]string{
				"NO_PROXY": "localhost,.svc,.cluster.local",
				"no_proxy": "localhost,.svc,.cluster.local",
			},
		},
		{
			name: "noProxy does not duplicate .svc if already present and custom cluster domain specified",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
				NoProxy:   "localhost,.svc,.custom.local",
			},
			clusterDomain: "custom.local",
			wantEnvs: map[string]string{
				"NO_PROXY": "localhost,.svc,.custom.local",
				"no_proxy": "localhost,.svc,.custom.local",
			},
		},
		{
			name: "noProxy has .cluster.local but not .svc appends only .svc",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
				NoProxy:   "localhost,.cluster.local",
			},
			clusterDomain: "cluster.local",
			wantEnvs: map[string]string{
				"NO_PROXY": "localhost,.cluster.local,.svc",
				"no_proxy": "localhost,.cluster.local,.svc",
			},
		},
		{
			name: "noProxy has .custom.local but not .svc appends only .svc when custom cluster domain specified",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
				NoProxy:   "localhost,.custom.local",
			},
			clusterDomain: "custom.local",
			wantEnvs: map[string]string{
				"NO_PROXY": "localhost,.custom.local,.svc",
				"no_proxy": "localhost,.custom.local,.svc",
			},
		},
		{
			name: "noProxy entries that only contain the suffixes as substrings still get the suffixes appended",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
				NoProxy:   "foo.svc,bar.cluster.local",
			},
			clusterDomain: "cluster.local",
			wantEnvs: map[string]string{
				"NO_PROXY": "foo.svc,bar.cluster.local,.svc,.cluster.local",
				"no_proxy": "foo.svc,bar.cluster.local,.svc,.cluster.local",
			},
		},
		{
			name: "empty noProxy defaults to .svc,.cluster.local",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
				NoProxy:   "",
			},
			clusterDomain: "cluster.local",
			wantEnvs: map[string]string{
				"NO_PROXY": ".svc,.cluster.local",
				"no_proxy": ".svc,.cluster.local",
			},
		},
		{
			name: "empty noProxy defaults to .svc,.custom.local when custom cluster domain specified",
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://proxy:8080",
				NoProxy:   "",
			},
			clusterDomain: "custom.local",
			wantEnvs: map[string]string{
				"NO_PROXY": ".svc,.custom.local",
				"no_proxy": ".svc,.custom.local",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildProxyEnvVars(tt.proxy, tt.clusterDomain)
			if tt.wantNil {
				if got != nil {
					t.Errorf("buildProxyEnvVars() = %v, want nil", got)
				}
				return
			}
			envMap := make(map[string]string)
			for _, env := range got {
				envMap[env.Name] = env.Value
			}
			for wantName, wantValue := range tt.wantEnvs {
				if gotValue, ok := envMap[wantName]; !ok {
					t.Errorf("missing env var %q", wantName)
				} else if gotValue != wantValue {
					t.Errorf("env %q = %q, want %q", wantName, gotValue, wantValue)
				}
			}
		})
	}
}

func TestDefaultSecurityContext(t *testing.T) {
	sc := defaultSecurityContext()

	if sc == nil {
		t.Fatal("defaultSecurityContext() returned nil")
	}

	// AllowPrivilegeEscalation: false
	if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation != false {
		t.Errorf("AllowPrivilegeEscalation = %v, want false", sc.AllowPrivilegeEscalation)
	}

	// Capabilities: Drop ALL
	if sc.Capabilities == nil {
		t.Fatal("Capabilities should not be nil")
	}
	if len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
		t.Errorf("Capabilities.Drop = %v, want [ALL]", sc.Capabilities.Drop)
	}

	// SeccompProfile: RuntimeDefault
	if sc.SeccompProfile == nil {
		t.Fatal("SeccompProfile should not be nil")
	}
	if sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("SeccompProfile.Type = %q, want %q", sc.SeccompProfile.Type, corev1.SeccompProfileTypeRuntimeDefault)
	}
}

func TestBuildPluginInitContainer(t *testing.T) {
	plugins := []kubeadpv1alpha1.PluginSpec{
		{Name: "@example/plugin-a"},
		{Name: "@example/plugin-b"},
		{Name: "@example/plugin-a"}, // duplicate should be deduped
	}
	sysCfg := defaultSystemConfig()

	container := buildPluginInitContainer(plugins, nil, sysCfg)

	if container.Name != "plugin-init" {
		t.Errorf("name = %q, want plugin-init", container.Name)
	}
	if container.Image != DefaultOperatorImage {
		t.Errorf("image = %q, want %q", container.Image, DefaultOperatorImage)
	}
	if len(container.Command) != 2 || container.Command[1] != "plugin-init" {
		t.Errorf("command = %v, want [/kubeadp plugin-init]", container.Command)
	}

	// Check env vars
	var pluginPackages, pluginDir string
	for _, env := range container.Env {
		switch env.Name {
		case "PLUGIN_PACKAGES":
			pluginPackages = env.Value
		case "PLUGIN_DIR":
			pluginDir = env.Value
		}
	}
	if pluginDir != DefaultPluginsMountBase {
		t.Errorf("PLUGIN_DIR = %q, want %q", pluginDir, DefaultPluginsMountBase)
	}
	// Should contain 2 packages (deduped)
	if !strings.Contains(pluginPackages, "@example/plugin-a") || !strings.Contains(pluginPackages, "@example/plugin-b") {
		t.Errorf("PLUGIN_PACKAGES = %q, missing expected packages", pluginPackages)
	}

	// Check volume mounts
	if len(container.VolumeMounts) != 1 || container.VolumeMounts[0].Name != PluginsVolumeName {
		t.Errorf("expected single volume mount %q, got %v", PluginsVolumeName, container.VolumeMounts)
	}
}

func TestBuildPluginInitContainer_MCPServerPackages(t *testing.T) {
	plugins := []kubeadpv1alpha1.PluginSpec{
		{Name: "@example/plugin-a"},
	}
	mcpServers := []kubeadpv1alpha1.MCPServerSpec{
		{Name: "fs", Package: "server-fs@0.3.0"},
		{Name: "git", Package: "@example/server-git"},
		{Name: "dupe", Package: "@example/plugin-a"}, // same package as the plugin: installed once
	}
	sysCfg := defaultSystemConfig()

	container := buildPluginInitContainer(plugins, mcpServers, sysCfg)

	var pluginPackages string
	for _, env := range container.Env {
		if env.Name == "PLUGIN_PACKAGES" {
			pluginPackages = env.Value
		}
	}
	for _, want := range []string{"@example/plugin-a", "server-fs@0.3.0", "@example/server-git"} {
		if !strings.Contains(pluginPackages, want) {
			t.Errorf("PLUGIN_PACKAGES = %q, missing %q", pluginPackages, want)
		}
	}
	// MCP servers install into the same shared plugins volume.
	for _, vm := range container.VolumeMounts {
		if vm.Name != PluginsVolumeName || vm.MountPath != DefaultPluginsMountBase {
			t.Errorf("volume mount = %v, want %s at %s", container.VolumeMounts, PluginsVolumeName, DefaultPluginsMountBase)
		}
	}
}

func TestApplySystemDefaults(t *testing.T) {
	t.Run("agent proxy nil inherits system proxy", func(t *testing.T) {
		cfg := agentConfig{}
		sys := systemConfig{
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy:  "http://proxy:8080",
				HttpsProxy: "http://proxy:8443",
			},
		}
		cfg.applySystemDefaults(sys)
		if cfg.proxy == nil {
			t.Fatal("expected proxy to be inherited from system")
		}
		if cfg.proxy.HttpProxy != "http://proxy:8080" {
			t.Errorf("HttpProxy = %q, want http://proxy:8080", cfg.proxy.HttpProxy)
		}
	})

	t.Run("agent proxy overrides system proxy", func(t *testing.T) {
		cfg := agentConfig{
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://agent-proxy:9090",
			},
		}
		sys := systemConfig{
			proxy: &kubeadpv1alpha1.ProxyConfig{
				HttpProxy: "http://system-proxy:8080",
			},
		}
		cfg.applySystemDefaults(sys)
		if cfg.proxy.HttpProxy != "http://agent-proxy:9090" {
			t.Errorf("HttpProxy = %q, agent proxy should take precedence", cfg.proxy.HttpProxy)
		}
	})

	t.Run("no system proxy leaves agent proxy nil", func(t *testing.T) {
		cfg := agentConfig{}
		sys := systemConfig{}
		cfg.applySystemDefaults(sys)
		if cfg.proxy != nil {
			t.Error("proxy should remain nil when no system proxy")
		}
	})
}

func TestBuildContextInitContainer_HomeEnv(t *testing.T) {
	sysCfg := defaultSystemConfig()
	c := buildContextInitContainer("/workspace", nil, nil, sysCfg)

	if !hasEnvVar(c.Env, "HOME", DefaultHomeDir) {
		t.Errorf("context-init container missing HOME=%s env var for SCC compatibility", DefaultHomeDir)
	}
	if !hasEnvVar(c.Env, "SHELL", DefaultShell) {
		t.Errorf("context-init container missing SHELL=%s env var for SCC compatibility", DefaultShell)
	}
}

func TestBuildPluginInitContainer_HomeEnv(t *testing.T) {
	sysCfg := defaultSystemConfig()
	plugins := []kubeadpv1alpha1.PluginSpec{
		{Name: "test-plugin@1.0.0"},
	}
	c := buildPluginInitContainer(plugins, nil, sysCfg)

	if !hasEnvVar(c.Env, "HOME", DefaultHomeDir) {
		t.Errorf("plugin-init container missing HOME=%s env var for SCC compatibility", DefaultHomeDir)
	}
	if !hasEnvVar(c.Env, "SHELL", DefaultShell) {
		t.Errorf("plugin-init container missing SHELL=%s env var for SCC compatibility", DefaultShell)
	}
}

func TestApplyInitContainerOverrides_Nil(t *testing.T) {
	c := corev1.Container{Name: "test", Env: []corev1.EnvVar{{Name: "FOO", Value: "bar"}}}
	applyInitContainerOverrides(&c, nil)
	if len(c.Env) != 1 {
		t.Errorf("expected 1 env var after nil overrides, got %d", len(c.Env))
	}
}

func TestApplyInitContainerOverrides_ExtraEnv(t *testing.T) {
	c := corev1.Container{Name: "test"}
	overrides := &kubeadpv1alpha1.InitContainerOverrides{
		ExtraEnv: []corev1.EnvVar{
			{Name: "HOME", Value: "/tmp"},
			{Name: "MY_VAR", Value: "my-value"},
		},
	}
	applyInitContainerOverrides(&c, overrides)
	if !hasEnvVar(c.Env, "HOME", "/tmp") {
		t.Error("expected HOME=/tmp in container env after overrides")
	}
	if !hasEnvVar(c.Env, "MY_VAR", "my-value") {
		t.Error("expected MY_VAR=my-value in container env after overrides")
	}
}

func TestApplyInitContainerOverrides_ExtraVolumeMounts(t *testing.T) {
	c := corev1.Container{Name: "test"}
	overrides := &kubeadpv1alpha1.InitContainerOverrides{
		ExtraVolumeMounts: []corev1.VolumeMount{
			{Name: "corp-ca", MountPath: "/etc/ssl/corp", ReadOnly: true},
		},
	}
	applyInitContainerOverrides(&c, overrides)
	if !hasVolumeMount(c.VolumeMounts, "corp-ca", "/etc/ssl/corp") {
		t.Error("expected corp-ca volume mount in container after overrides")
	}
}

func TestResolveAgentConfig_NilPodSpec_NoExtraEnv(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
			// PodSpec is nil
		},
	}

	cfg := ResolveAgentConfig(agent)

	if cfg.extraEnv != nil {
		t.Errorf("expected extraEnv to be nil when PodSpec is nil, got %v", cfg.extraEnv)
	}
	if cfg.systemContainers != nil {
		t.Errorf("expected systemContainers to be nil when PodSpec is nil")
	}
}

func TestSanitizeOTelHeaderEnvVarName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "simple hyphenated header",
			input:    "x-honeycomb-team",
			expected: "OTEL_HEADER_X_HONEYCOMB_TEAM",
		},
		{
			name:     "header with dots",
			input:    "x.api.key",
			expected: "OTEL_HEADER_X_API_KEY",
		},
		{
			name:     "standard authorization header",
			input:    "authorization",
			expected: "OTEL_HEADER_AUTHORIZATION",
		},
		{
			name:     "mixed special characters",
			input:    "x-custom.header-name",
			expected: "OTEL_HEADER_X_CUSTOM_HEADER_NAME",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sanitizeOTelHeaderEnvVarName(tt.input)
			if result != tt.expected {
				t.Errorf("expected %q, got %q", tt.expected, result)
			}
			// Verify result is a valid Kubernetes env var name
			for _, r := range result {
				if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
					t.Errorf("result %q contains invalid char %q for env var name", result, string(r))
				}
			}
		})
	}
}

func TestMergeOpenCodeConfigContent(t *testing.T) {
	tests := []struct {
		name       string
		existing   string
		additional string
		want       string
	}{
		{
			name:       "nested objects are merged recursively",
			existing:   `{"experimental":{"a":true},"models":{"m1":{"limit":10}}}`,
			additional: `{"experimental":{"openTelemetry":true},"top":"x"}`,
			want:       `{"experimental":{"a":true,"openTelemetry":true},"models":{"m1":{"limit":10}},"top":"x"}`,
		},
		{
			name:       "scalar in additional replaces object in existing",
			existing:   `{"a":{"x":1}}`,
			additional: `{"a":2}`,
			want:       `{"a":2}`,
		},
		{
			name:       "object in additional replaces scalar in existing",
			existing:   `{"a":2}`,
			additional: `{"a":{"x":1}}`,
			want:       `{"a":{"x":1}}`,
		},
		{
			name:       "array in additional replaces array in existing",
			existing:   `{"a":[1,2]}`,
			additional: `{"a":[3]}`,
			want:       `{"a":[3]}`,
		},
		{
			name:       "invalid existing returns additional",
			existing:   `not-json`,
			additional: `{"a":1}`,
			want:       `{"a":1}`,
		},
		{
			name:       "invalid additional keeps existing",
			existing:   `{"a":1}`,
			additional: `not-json`,
			want:       `{"a":1}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeOpenCodeConfigContent(tt.existing, tt.additional)
			var gotMap, wantMap map[string]interface{}
			if err := json.Unmarshal([]byte(got), &gotMap); err != nil {
				t.Fatalf("merged value %q is not a JSON object: %v", got, err)
			}
			if err := json.Unmarshal([]byte(tt.want), &wantMap); err != nil {
				t.Fatalf("test case: %v", err)
			}
			if !reflect.DeepEqual(gotMap, wantMap) {
				t.Errorf("mergeOpenCodeConfigContent() = %q, want %q", got, tt.want)
			}
		})
	}
}
