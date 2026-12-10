// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// KubeadpClientVolumeName is the volume that mounts the Agent's kubeadp
	// Secret (API token only) into Job Pods that submit jobs to the worker.
	KubeadpClientVolumeName = "kubeadp-client"

	// KubeadpClientMountPath is where the API token is mounted in the Job Pod.
	KubeadpClientMountPath = "/etc/kubeadp-client"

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

// buildKubeadpClientVolume returns the read-only Secret volume that gives a
// Job Pod the bearer token of the Agent's kubeadp-agent worker. Only the API
// token key is projected, world-readable (0444) because the submit container
// runs as a non-root user that does not own the mount; the jobset root key
// never leaves the server Pod.
func buildKubeadpClientVolume(secretName string) corev1.Volume {
	mode := int32(0o444)
	return corev1.Volume{
		Name: KubeadpClientVolumeName,
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName:  secretName,
				DefaultMode: &mode,
				Items: []corev1.KeyToPath{
					{Key: KubeadpAPITokenKey, Path: KubeadpAPITokenKey},
				},
			},
		},
	}
}

// jobProject returns the project a Job runs in: explicit spec.project,
// else the explicit annotation, else the repository of the Agent's git contexts
// when there is exactly one below the workspace directory, else the default
// (empty) project. With several repositories none is picked: a Job must not run
// in, and show the files of, a repository nobody selected.
func jobProject(job *kubeadpv1alpha1.Job, workspaceDir string, gitMounts []gitMount) string {
	if job.Spec.Project != "" {
		return path.Base(path.Clean(job.Spec.Project))
	}
	if p := strings.TrimSpace(job.Annotations[JobProjectAnnotation]); p != "" {
		return path.Base(path.Clean(p))
	}
	repos := map[string]struct{}{}
	for _, gm := range gitMounts {
		mp := gm.mountPath
		if mp == "" {
			continue
		}
		if !path.IsAbs(mp) {
			mp = path.Join(workspaceDir, mp)
		}
		rel := strings.TrimPrefix(path.Clean(mp), path.Clean(workspaceDir)+"/")
		if rel == path.Clean(mp) || rel == "" {
			continue // not below the workspace directory
		}
		if strings.HasPrefix(rel, "projects/") {
			rel = strings.TrimPrefix(rel, "projects/")
		}
		repos[strings.SplitN(rel, "/", 2)[0]] = struct{}{}
	}
	if len(repos) == 1 {
		for repo := range repos {
			return repo
		}
	}
	return DefaultJobProject
}

// buildJobSubmitCommand returns the command of the Job Pod container:
// `kubeadp job-submit` with the worker URL, the prompt file written by
// the context init, the token file, the project and the Job timeout.
// BuildDefaultAgentConfig returns an AgentConfigForTesting with default values for testing.
func BuildDefaultAgentConfig(workspaceDir string) AgentConfigForTesting {
	return AgentConfigForTesting{workspaceDir: workspaceDir}
}

// AgentConfigForTesting wraps agentConfig for cross-package testing.
type AgentConfigForTesting = agentConfig

// BuildJobSubmitCommand constructs the argv vector for the Job Pod's container.
// It is exported for testing against cobra command flag registrations.
func BuildJobSubmitCommand(job *kubeadpv1alpha1.Job, cfg AgentConfigForTesting, serverURL, project string) []string {
	return buildJobSubmitCommand(job, cfg, serverURL, project)
}

func buildJobSubmitCommand(job *kubeadpv1alpha1.Job, cfg agentConfig, serverURL, project string) []string {
	engine := "opencode"
	if cfg.engine != nil && *cfg.engine != "" {
		engine = string(*cfg.engine)
	} else if cfg.worker != nil && cfg.worker.DefaultEngine != nil && *cfg.worker.DefaultEngine != "" {
		engine = string(*cfg.worker.DefaultEngine)
	}

	cmd := []string{
		"/kubeadp", "job-submit",
		"--url", serverURL,
		"--job-file", cfg.workspaceDir + "/job.md",
		"--token-file", KubeadpClientMountPath + "/" + KubeadpAPITokenKey,
		"--project", project,
		"--engine", engine,
	}

	model := job.Spec.Model
	if model == "" {
		model = strings.TrimSpace(job.Annotations[JobModelAnnotation])
	}
	if model != "" {
		cmd = append(cmd, "--model", model)
	}

	if job.Spec.Effort != "" {
		cmd = append(cmd, "--effort", job.Spec.Effort)
	}
	if job.Spec.GitRef != "" {
		cmd = append(cmd, "--git-ref", job.Spec.GitRef)
	}
	if job.Spec.Sandbox != nil {
		cmd = append(cmd, "--sandbox="+strconv.FormatBool(*job.Spec.Sandbox))
	}
	if job.Spec.Plan != nil {
		cmd = append(cmd, "--plan="+strconv.FormatBool(*job.Spec.Plan))
	}
	if job.Spec.Proxy != "" {
		cmd = append(cmd, "--proxy", job.Spec.Proxy)
	}
	if job.Spec.Jobset != "" {
		cmd = append(cmd, "--jobset-id", job.Spec.Jobset)
	}
	for _, dir := range job.Spec.AddDirs {
		cmd = append(cmd, "--add-dir", dir)
	}
	if job.Spec.PrintTimeout != nil && job.Spec.PrintTimeout.Duration > 0 {
		cmd = append(cmd, "--print-timeout", job.Spec.PrintTimeout.Duration.String())
	}
	if job.Spec.Hindsight != nil {
		if job.Spec.Hindsight.Enabled != nil {
			val := "off"
			if *job.Spec.Hindsight.Enabled {
				val = "on"
			}
			cmd = append(cmd, "--hindsight="+val)
		}
		if job.Spec.Hindsight.Bank != "" {
			cmd = append(cmd, "--hindsight-bank", job.Spec.Hindsight.Bank)
		} else if job.Status.HindsightBank != "" {
			cmd = append(cmd, "--hindsight-bank", job.Status.HindsightBank)
		}
		if job.Spec.Hindsight.Query != "" {
			cmd = append(cmd, "--hindsight-query", job.Spec.Hindsight.Query)
		}
		if job.Spec.Hindsight.TurnSync != nil {
			val := "false"
			if *job.Spec.Hindsight.TurnSync {
				val = "true"
			}
			cmd = append(cmd, "--hindsight-turn-sync="+val)
		}
	} else if job.Status.HindsightBank != "" {
		cmd = append(cmd, "--hindsight-bank", job.Status.HindsightBank)
	}
	if job.Spec.FromWorktree != "" {
		cmd = append(cmd, "--from-worktree", job.Spec.FromWorktree)
	}
	if job.Spec.FromPatch != nil && job.Spec.FromPatch.Text != "" {
		cmd = append(cmd, "--from-patch-content", job.Spec.FromPatch.Text)
	}

	runtimeLimit := job.Spec.Timeout
	if job.Spec.MaxRuntime != nil && job.Spec.MaxRuntime.Duration > 0 {
		runtimeLimit = job.Spec.MaxRuntime
	}
	if runtimeLimit != nil && runtimeLimit.Duration > 0 {
		// Pass the timeout in whole seconds so the worker enforces max_runtime
		// even if the Pod is not deleted on time.
		secs := int64(runtimeLimit.Duration.Seconds())
		if secs < 1 {
			secs = 1
		}
		cmd = append(cmd, "--timeout", strconv.FormatInt(secs, 10)+"s")
	}
	return cmd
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
