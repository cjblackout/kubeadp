// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// JobModelAnnotation selects the model (provider/model) a Job uses
	// instead of the engine default from the Agent configuration.
	JobModelAnnotation = "kubeadp.io/model"
)

// hashStringList computes a deterministic SHA-256 hash of a sorted list of
// strings, used to roll the Pod when the set of Projects without repositories
// changes. Returns a 16-character hex string, sufficient for change detection.
func hashStringList(items []string) string {
	sorted := slices.Clone(items)
	slices.Sort(sorted)
	h := sha256.New()
	for _, s := range sorted {
		h.Write([]byte(s))
		h.Write([]byte{0}) // null separator between entries
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// jobAgentName returns the name of the Agent a Job references, or "" for a
// Job without agentRef.
func jobAgentName(job *kubeadpv1alpha1.Job) string {
	if job.Spec.AgentRef == nil {
		return ""
	}
	return job.Spec.AgentRef.Name
}

// Sentinel errors for Job project/repository resolution, mapped by
// projectErrorReason to condition reasons.
var (
	errProjectNotAttached = errors.New("project not attached to agent")
	errProjectNotFound    = errors.New("project not found")
	errRepositoryRequired = errors.New("repository required")
)

// resolveJobRepository resolves the repository a Job runs on from its Project
// (spec.project) and optional repository (spec.repository), using the Project
// CR attached to the Agent named in the Job. It returns the repository name
// (which is also the worker project name and the checkout directory name).
func resolveJobRepository(ctx context.Context, reader client.Reader, job *kubeadpv1alpha1.Job, agent *kubeadpv1alpha1.Agent) (string, error) {
	repo, _, err := resolveJobRepositoryWithBaseBranch(ctx, reader, job, agent)
	return repo, err
}

// resolveJobRepositoryWithBaseBranch resolves the repository name and its
// optional baseBranch from the Project CR attached to the Agent.
func resolveJobRepositoryWithBaseBranch(ctx context.Context, reader client.Reader, job *kubeadpv1alpha1.Job, agent *kubeadpv1alpha1.Agent) (string, string, error) {
	if job.Spec.Project == "" {
		return "", "", fmt.Errorf("%w: a job runs in a Project; name one in spec.project", errProjectNotAttached)
	}
	if agent == nil {
		return "", "", fmt.Errorf("%w: project %q has no Agent to check against", errProjectNotAttached, job.Spec.Project)
	}
	if !agentHasProject(agent, job.Spec.Project) {
		return "", "", fmt.Errorf("%w: project %q is not attached to agent %q", errProjectNotAttached, job.Spec.Project, agent.Name)
	}

	var p kubeadpv1alpha1.Project
	if err := reader.Get(ctx, types.NamespacedName{Name: job.Spec.Project, Namespace: job.Namespace}, &p); err != nil {
		if apierrors.IsNotFound(err) {
			return "", "", fmt.Errorf("%w: project %q does not exist in namespace %q", errProjectNotFound, job.Spec.Project, job.Namespace)
		}
		return "", "", err
	}

	if job.Spec.Repository != "" {
		for _, repo := range p.Spec.Repos {
			if repo.Name == job.Spec.Repository {
				return repo.Name, repo.BaseBranch, nil
			}
		}
		// A Project without repositories takes its own name as the repository,
		// so naming it explicitly is accepted too.
		if len(p.Spec.Repos) == 0 && job.Spec.Repository == p.Name {
			return p.Name, "", nil
		}
		return "", "", fmt.Errorf("%w: project %q has repositories %s; %q is not one of them",
			errRepositoryRequired, p.Name, projectRepoNames(&p), job.Spec.Repository)
	}
	switch len(p.Spec.Repos) {
	case 1:
		return p.Spec.Repos[0].Name, p.Spec.Repos[0].BaseBranch, nil
	case 0:
		// A Project without repositories runs as its own repository: the server
		// Pod creates an empty repository named after the Project.
		return p.Name, "", nil
	default:
		return "", "", fmt.Errorf("%w: project %q has %d repositories; name one with spec.repository (%s)",
			errRepositoryRequired, p.Name, len(p.Spec.Repos), projectRepoNames(&p))
	}
}

// resolveJobGitRef chooses the git ref a Job starts from:
// job.spec.gitRef > Project repository baseBranch > "" (remote default branch).
func resolveJobGitRef(jobGitRef, repoBaseBranch string) string {
	if jobGitRef != "" {
		return jobGitRef
	}
	return repoBaseBranch
}

// projectRepoNames returns the comma-joined repository names of a Project, or
// "(none)" when it has none.
func projectRepoNames(p *kubeadpv1alpha1.Project) string {
	names := make([]string, 0, len(p.Spec.Repos))
	for _, repo := range p.Spec.Repos {
		names = append(names, fmt.Sprintf("%q", repo.Name))
	}
	if len(names) == 0 {
		return "(none)"
	}
	return strings.Join(names, ", ")
}

// projectErrorReason maps a resolveJobRepository error to the condition reason
// that fails the Job, or "" for a transient error (requeue, never fail).
func projectErrorReason(err error) string {
	switch {
	case errors.Is(err, errProjectNotAttached):
		return kubeadpv1alpha1.ReasonProjectNotAttached
	case errors.Is(err, errProjectNotFound):
		return kubeadpv1alpha1.ReasonProjectNotAttached
	case errors.Is(err, errRepositoryRequired):
		return kubeadpv1alpha1.ReasonRepositoryRequired
	default:
		return ""
	}
}

// projectOfWorkerRepo returns the Project of the Agent that has the repository,
// and the repository. A repository of no Project (the Agent's own Git contexts)
// counts for the main Project of the Agent, with an empty repository.
func projectOfWorkerRepo(ctx context.Context, reader client.Reader, agent *kubeadpv1alpha1.Agent, repo string) (project, repository string, err error) {
	for _, ref := range agentProjects(agent) {
		var p kubeadpv1alpha1.Project
		if err := reader.Get(ctx, types.NamespacedName{Name: ref.Name, Namespace: agent.Namespace}, &p); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return "", "", err
		}
		for _, r := range p.Spec.Repos {
			if r.Name == repo {
				return p.Name, repo, nil
			}
		}
	}
	return mainProject(agent), "", nil
}

// mainProject is the first Project of an Agent, "" for an Agent stored before
// spec.projects was required.
func mainProject(agent *kubeadpv1alpha1.Agent) string {
	if refs := agentProjects(agent); len(refs) > 0 {
		return refs[0].Name
	}
	return ""
}

// workspaceInitScript returns the shell snippet that prepares the project
// repositories and runs the worker command. The job API creates a git worktree
// of a repository, so every repository must have at least one commit. An empty
// repository is created for each Project without repositories
// (<workspaceDir>/projects/<project>): this is what a Job naming such a Project
// checks out. The legacy default repository that a pre-upgrade server kept at
// the direct path (<workspaceDir>/workspace) is moved into the projects
// directory (data preserved) and the old path kept as a compatibility symlink;
// it is never created here any more. When one or more homeDirs are given (e.g.
// HOME on a persistent session volume), each is created first so the shell and
// the engine have a writable home.
func workspaceInitScript(workspaceDir, workerCommand string, emptyProjects []string, homeDirs ...string) string {
	projectsDir := ProjectsDir(workspaceDir)
	// The legacy default repository (a job without a project) lived at
	// <workspaceDir>/workspace. A real pre-upgrade checkout is moved into the
	// projects directory (data preserved) and the old path left as a
	// compatibility symlink; it is never created any more.
	legacy := path.Join(workspaceDir, "workspace")
	legacyTarget := path.Join(projectsDir, "workspace")
	init := fmt.Sprintf(
		`mkdir -p %[1]s; if [ -d %[3]s/.git ] && [ ! -d %[4]s ]; then mv %[3]s %[4]s; fi; `+
			`if [ ! -L %[3]s ] && [ ! -d %[3]s ] && [ -d %[4]s ]; then ln -sfn %[4]s %[3]s; fi; %[2]s`,
		shellEscape(projectsDir), workerCommand, shellEscape(legacy), shellEscape(legacyTarget))
	// One empty repository per Project without repositories, so a Job that
	// resolves to such a Project has a repository to check out. A pre-existing
	// directory is never changed.
	for _, project := range emptyProjects {
		repo := path.Join(projectsDir, project)
		init = fmt.Sprintf(
			`if [ ! -d %[1]s/.git ]; then mkdir -p %[1]s && git -C %[1]s init -q -b main && git -C %[1]s -c user.name=kubeadp -c user.email=kubeadp@localhost commit -q --allow-empty -m "kubeadp: initial commit for project %[3]s"; fi; %[2]s`,
			shellEscape(repo), init, project)
	}
	for _, home := range homeDirs {
		init = "mkdir -p " + shellEscape(home) + " && " + init
	}
	return init
}
