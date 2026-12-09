// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestJobProject(t *testing.T) {
	mk := func(annotations map[string]string) *kubeadpv1alpha1.Job {
		return &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "ns", Annotations: annotations}}
	}
	tests := []struct {
		name   string
		job    *kubeadpv1alpha1.Job
		mounts []gitMount
		want   string
	}{
		{"default without git contexts", mk(nil), nil, DefaultJobProject},
		{"annotation wins", mk(map[string]string{JobProjectAnnotation: "my-repo"}), []gitMount{{mountPath: "/workspace/other"}}, "my-repo"},
		{"annotation path is reduced to its base name", mk(map[string]string{JobProjectAnnotation: "../../etc/passwd"}), nil, "passwd"},
		{"the only git mount below the workspace", mk(nil), []gitMount{{mountPath: "/workspace/app"}}, "app"},
		{"two mounts of one repository directory", mk(nil), []gitMount{{mountPath: "/workspace/app/a"}, {mountPath: "app/b"}}, "app"},
		{"several repositories pick none", mk(nil), []gitMount{{mountPath: "/workspace/app"}, {mountPath: "/workspace/lib"}}, DefaultJobProject},
		{"nested mount path uses the first segment", mk(nil), []gitMount{{mountPath: "/workspace/app/sub/dir"}}, "app"},
		{"relative mount path", mk(nil), []gitMount{{mountPath: "app"}}, "app"},
		{"mount outside the workspace is ignored", mk(nil), []gitMount{{mountPath: "/opt/skills"}}, DefaultJobProject},
		{"mount at the workspace root is ignored", mk(nil), []gitMount{{mountPath: "/workspace"}}, DefaultJobProject},
		{"empty mount path is skipped", mk(nil), []gitMount{{mountPath: ""}, {mountPath: "/workspace/second"}}, "second"},
		{"relative projects mount", mk(nil), []gitMount{{mountPath: "projects/j1-proj"}}, "j1-proj"},
		{"nested projects mount", mk(nil), []gitMount{{mountPath: "projects/j1-proj/sub"}}, "j1-proj"},
		{"absolute projects mount", mk(nil), []gitMount{{mountPath: "/workspace/projects/j1-proj"}}, "j1-proj"},
		{"mix of two repos in projects and root", mk(nil), []gitMount{{mountPath: "projects/j1-proj"}, {mountPath: "/workspace/other"}}, DefaultJobProject},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := jobProject(tt.job, "/workspace", tt.mounts); got != tt.want {
				t.Errorf("jobProject = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBuildJobSubmitCommand(t *testing.T) {
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "ns"}}
	cfg := agentConfig{workspaceDir: "/work"}
	cmd := buildJobSubmitCommand(job, cfg, "http://agent.ns.svc:4096", "proj")

	want := []string{
		"/kubeadp", "job-submit",
		"--url", "http://agent.ns.svc:4096",
		"--job-file", "/work/job.md",
		"--token-file", KubeadpClientMountPath + "/" + KubeadpAPITokenKey,
		"--project", "proj",
		"--engine", "opencode",
	}
	if strings.Join(cmd, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("command = %v, want %v", cmd, want)
	}
	if strings.Contains(strings.Join(cmd, " "), "opencode run") || strings.Contains(strings.Join(cmd, " "), "--attach") {
		t.Errorf("the Job command must not use the opencode server API: %v", cmd)
	}

	job.Annotations = map[string]string{JobModelAnnotation: "prov/model-1"}
	job.Spec.Timeout = &metav1.Duration{Duration: 90 * time.Minute}
	cmd = buildJobSubmitCommand(job, cfg, "http://x", "p")
	joined := strings.Join(cmd, " ")
	if !strings.Contains(joined, "--model prov/model-1") || !strings.Contains(joined, "--timeout 5400s") {
		t.Errorf("model and timeout must be passed: %v", cmd)
	}
}

func TestBuildJobSubmitCommandTimeoutRoundsUpToOneSecond(t *testing.T) {
	job := &kubeadpv1alpha1.Job{Spec: kubeadpv1alpha1.JobSpec{Timeout: &metav1.Duration{Duration: 100 * time.Millisecond}}}
	joined := strings.Join(buildJobSubmitCommand(job, agentConfig{workspaceDir: "/w"}, "http://x", "p"), " ")
	if !strings.Contains(joined, "--timeout 1s") {
		t.Errorf("sub-second timeouts must become 1s: %s", joined)
	}
}

func TestBuildKubeadpClientVolumeProjectsOnlyTheToken(t *testing.T) {
	v := buildKubeadpClientVolume(KubeadpSecretName("my-agent"))
	if v.Name != KubeadpClientVolumeName || v.Secret == nil {
		t.Fatalf("unexpected volume: %+v", v)
	}
	if v.Secret.SecretName != "my-agent"+KubeadpSecretSuffix {
		t.Errorf("secret name = %q", v.Secret.SecretName)
	}
	if len(v.Secret.Items) != 1 || v.Secret.Items[0].Key != KubeadpAPITokenKey {
		t.Errorf("only the api token may be projected: %+v", v.Secret.Items)
	}
	for _, it := range v.Secret.Items {
		if it.Key == KubeadpJobsetRootKeyKey {
			t.Error("the jobset root key must never reach Job Pods")
		}
	}
	if v.Secret.DefaultMode == nil || *v.Secret.DefaultMode != 0o444 {
		t.Errorf("token file mode must be 0444: %v", v.Secret.DefaultMode)
	}
}

func TestWorkspaceInitScript(t *testing.T) {
	s := workspaceInitScript("/workspace", "exec /tools/kubeadp-agent worker")
	for _, want := range []string{
		"mkdir -p '/workspace/projects'",
		"mv '/workspace/workspace' '/workspace/projects/workspace'",
		"[ ! -d '/workspace/projects/workspace'/.git ]",
		"git -C '/workspace/projects/workspace' init -q -b main",
		"commit -q --allow-empty",
		"ln -sfn '/workspace/projects/workspace' '/workspace/workspace'",
		"exec /tools/kubeadp-agent worker",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("init script lacks %q:\n%s", want, s)
		}
	}
	if !strings.HasSuffix(s, "exec /tools/kubeadp-agent worker") {
		t.Errorf("the worker command must come last: %s", s)
	}
}

// A pre-existing default repository at the legacy direct path must be moved
// into the projects directory (data preserved) and the legacy path left as a
// compatibility symlink.
func TestWorkspaceInitScriptMovesTheLegacyDefaultRepository(t *testing.T) {
	s := workspaceInitScript("/workspace", "worker")
	// move only when the legacy repo exists and the projects one does not
	if !strings.Contains(s, "if [ -d '/workspace/workspace'/.git ] && [ ! -d '/workspace/projects/workspace' ]; then mv '/workspace/workspace' '/workspace/projects/workspace'; fi") {
		t.Errorf("the legacy default repository must be moved, got:\n%s", s)
	}
	// the symlink is only created when the legacy path is absent
	if !strings.Contains(s, "if [ ! -L '/workspace/workspace' ] && [ ! -d '/workspace/workspace' ]; then ln -sfn '/workspace/projects/workspace' '/workspace/workspace'; fi") {
		t.Errorf("the compatibility symlink guard is wrong:\n%s", s)
	}
}

func TestBuildPodAgentRefUsesJobSubmitAndSystemImage(t *testing.T) {
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"}},
	}
	cfg := agentConfig{
		executorImage: "devbox:v1",
		workspaceDir:  "/workspace", serviceAccountName: "sa",
	}
	sys := defaultSystemConfig()
	pod := buildPod(job, "t-pod", cfg, nil, nil, nil, nil, sys, "http://my-agent.default.svc:4096")

	c := pod.Spec.Containers[0]
	if c.Image != sys.systemImage {
		t.Errorf("image = %q, want the system image %q", c.Image, sys.systemImage)
	}
	if len(c.Command) < 2 || c.Command[0] != "/kubeadp" || c.Command[1] != "job-submit" {
		t.Fatalf("command = %v", c.Command)
	}

	var found bool
	for _, vm := range c.VolumeMounts {
		if vm.Name == KubeadpClientVolumeName && vm.MountPath == KubeadpClientMountPath && vm.ReadOnly {
			found = true
		}
	}
	if !found {
		t.Errorf("token volume must be mounted read-only: %+v", c.VolumeMounts)
	}
	var vol *corev1.Volume
	for i := range pod.Spec.Volumes {
		if pod.Spec.Volumes[i].Name == KubeadpClientVolumeName {
			vol = &pod.Spec.Volumes[i]
		}
	}
	if vol == nil || vol.Secret == nil || vol.Secret.SecretName != "my-agent"+KubeadpSecretSuffix {
		t.Errorf("token Secret volume missing or wrong: %+v", vol)
	}
}

func TestBuildPodAgentRefWithCustomCommandKeepsExecutorImage(t *testing.T) {
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
	}
	cfg := agentConfig{
		executorImage: "devbox:v1", workspaceDir: "/workspace",
		command: []string{"sh", "-c", "echo custom"},
	}
	pod := buildPod(job, "t-pod", cfg, nil, nil, nil, nil, defaultSystemConfig(), "http://a.default.svc:4096")
	c := pod.Spec.Containers[0]
	if c.Image != "devbox:v1" {
		t.Errorf("a custom command keeps the executor image, got %q", c.Image)
	}
	for _, v := range pod.Spec.Volumes {
		if v.Name == KubeadpClientVolumeName {
			t.Error("a custom command must not get the token volume")
		}
	}
}

func TestJobIDFromPod(t *testing.T) {
	podWith := func(name, msg string, terminated bool) *corev1.Pod {
		cs := corev1.ContainerStatus{Name: name}
		if terminated {
			cs.State.Terminated = &corev1.ContainerStateTerminated{Message: msg}
		}
		return &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{cs}}}
	}
	tests := []struct {
		name string
		pod  *corev1.Pod
		want string
	}{
		{"nil pod", nil, ""},
		{"published id", podWith("agent", `{"jobId":"a1b2c3d4"}`, true), "a1b2c3d4"},
		{"not terminated", podWith("agent", `{"jobId":"a1b2c3d4"}`, false), ""},
		{"other container", podWith("sidecar", `{"jobId":"a1b2c3d4"}`, true), ""},
		{"garbage message", podWith("agent", "OOMKilled", true), ""},
		{"empty id", podWith("agent", `{"jobId":""}`, true), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := jobIDFromPod(tt.pod); got != tt.want {
				t.Errorf("jobIDFromPod = %q, want %q", got, tt.want)
			}
		})
	}
}
