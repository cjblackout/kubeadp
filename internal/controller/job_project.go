// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"path"
	"strings"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// JobProjectAnnotation selects the project a Job runs in. The value is
	// the name of a git repository directory directly under the Agent workspace
	// directory (for example the mount directory of an Agent git context).
	JobProjectAnnotation = "kubeadp.io/project"

	// JobModelAnnotation selects the model (provider/model) a Job uses
	// instead of the engine default from the Agent configuration.
	JobModelAnnotation = "kubeadp.io/model"

	// DefaultJobProject is the project (git repository directory under the
	// worker workspace root) a Job runs in when the Job does not select
	// one and the Agent has no git context. The server Pod creates it once.
	DefaultJobProject = "workspace"
)

// jobAgentName returns the name of the Agent a Job references, or "" for a
// Job without agentRef.
func jobAgentName(job *kubeadpv1alpha1.Job) string {
	if job.Spec.AgentRef == nil {
		return ""
	}
	return job.Spec.AgentRef.Name
}

// jobProject returns the project a Job runs in: explicit spec.project,
// else the explicit annotation, else the repository of the Agent's git contexts
// when there is exactly one below the workspace directory, else the default
// (empty) project. With several repositories none is picked: a Job must not run
// in, and show the files of, a repository nobody selected.
func jobProject(job *kubeadpv1alpha1.Job, cfg agentConfig) string {
	if job.Spec.Project != "" {
		return path.Base(path.Clean(job.Spec.Project))
	}
	if p := strings.TrimSpace(job.Annotations[JobProjectAnnotation]); p != "" {
		return path.Base(path.Clean(p))
	}
	repos := map[string]struct{}{}
	for i := range cfg.contexts {
		item := &cfg.contexts[i]
		if item.Type != kubeadpv1alpha1.ContextTypeGit || item.MountPath == "" {
			continue
		}
		mp := path.Clean(resolveMountPath(item.MountPath, cfg.workspaceDir))
		rel, below := strings.CutPrefix(mp, path.Clean(cfg.workspaceDir)+"/")
		if !below {
			continue
		}
		repos[strings.SplitN(strings.TrimPrefix(rel, "projects/"), "/", 2)[0]] = struct{}{}
	}
	if len(repos) == 1 {
		for repo := range repos {
			return repo
		}
	}
	return DefaultJobProject
}

// workspaceInitScript returns the shell snippet that prepares the default
// project repository and runs the worker command. The job API creates a git
// worktree of a project, so the project must be a repository with at least one
// commit. The default repository lives in the projects directory
// (<workspaceDir>/projects/<DefaultJobProject>); the legacy direct path
// (<workspaceDir>/<DefaultJobProject>) is kept as a compatibility symlink. A
// pre-existing repository at the legacy path is moved into the projects
// directory (data is preserved). When one or more homeDirs are given (e.g. HOME
// on a persistent session volume), each is created first so the shell and the
// engine have a writable home.
func workspaceInitScript(workspaceDir, workerCommand string, homeDirs ...string) string {
	projectsDir := ProjectsDir(workspaceDir)
	repo := path.Join(projectsDir, DefaultJobProject)
	legacy := path.Join(workspaceDir, DefaultJobProject)
	init := fmt.Sprintf(
		`mkdir -p %[1]s; if [ -d %[3]s/.git ] && [ ! -d %[4]s ]; then mv %[3]s %[4]s; fi; `+
			`if [ ! -d %[4]s/.git ]; then mkdir -p %[4]s && git -C %[4]s init -q -b main && git -C %[4]s -c user.name=kubeadp -c user.email=kubeadp@localhost commit -q --allow-empty -m "kubeadp: initial commit"; fi; `+
			`if [ ! -L %[3]s ] && [ ! -d %[3]s ]; then ln -sfn %[4]s %[3]s; fi; %[2]s`,
		shellEscape(projectsDir), workerCommand, shellEscape(legacy), shellEscape(repo))
	for _, home := range homeDirs {
		init = "mkdir -p " + shellEscape(home) + " && " + init
	}
	return init
}
