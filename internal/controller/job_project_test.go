// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"strings"
	"testing"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestJobProject(t *testing.T) {
	repo := func(paths ...string) agentConfig {
		cfg := agentConfig{workspaceDir: "/workspace", contexts: []kubeadpv1alpha1.ContextItem{{Type: kubeadpv1alpha1.ContextTypeText, MountPath: "notes/a.md"}}}
		for _, p := range paths {
			cfg.contexts = append(cfg.contexts, kubeadpv1alpha1.ContextItem{Type: kubeadpv1alpha1.ContextTypeGit, MountPath: p, Git: &kubeadpv1alpha1.GitContext{}})
		}
		return cfg
	}
	for name, tt := range map[string]struct {
		project, annotation string
		cfg                 agentConfig
		want                string
	}{
		"no repository":                            {cfg: repo(), want: DefaultJobProject},
		"spec.project wins":                        {project: "app", annotation: "my-repo", cfg: repo("/workspace/other"), want: "app"},
		"annotation wins over the repository":      {annotation: "my-repo", cfg: repo("/workspace/other"), want: "my-repo"},
		"annotation path is cut to its base name":  {annotation: "../../etc/passwd", cfg: repo(), want: "passwd"},
		"the only repository below the workspace":  {cfg: repo("/workspace/app"), want: "app"},
		"two mounts of one repository directory":   {cfg: repo("/workspace/app/a", "app/b"), want: "app"},
		"several repositories pick none":           {cfg: repo("/workspace/app", "/workspace/lib"), want: DefaultJobProject},
		"nested mount path uses the first segment": {cfg: repo("/workspace/app/sub/dir"), want: "app"},
		"relative mount path":                      {cfg: repo("app"), want: "app"},
		"mount outside the workspace is ignored":   {cfg: repo("/opt/skills"), want: DefaultJobProject},
		"mount at the workspace root is ignored":   {cfg: repo("/workspace"), want: DefaultJobProject},
		"empty mount path is skipped":              {cfg: repo("", "/workspace/second"), want: "second"},
		"relative projects mount":                  {cfg: repo("projects/j1-proj"), want: "j1-proj"},
		"nested projects mount":                    {cfg: repo("projects/j1-proj/sub"), want: "j1-proj"},
		"absolute projects mount":                  {cfg: repo("/workspace/projects/j1-proj"), want: "j1-proj"},
		"two repositories, one in projects":        {cfg: repo("projects/j1-proj", "/workspace/other"), want: DefaultJobProject},
	} {
		t.Run(name, func(t *testing.T) {
			job := &kubeadpv1alpha1.Job{Spec: kubeadpv1alpha1.JobSpec{Project: tt.project}}
			if tt.annotation != "" {
				job.Annotations = map[string]string{JobProjectAnnotation: tt.annotation}
			}
			if got := jobProject(job, tt.cfg); got != tt.want {
				t.Errorf("jobProject = %q, want %q", got, tt.want)
			}
		})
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
