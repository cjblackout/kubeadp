// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"path"
	"slices"
	"strings"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// The folders of a Project in the workspace of an Agent:
//
//	<workspaceDir>/<project>/contexts/<context>  the repositories, kept current by repo-sync
//	<workspaceDir>/<project>/sessions/<id>       the sessions
//	<workspaceDir>/<project>/jobs/<id>           the jobs
//
// The jobs and sessions of an earlier release keep their folders.
const (
	contextsDirName = "contexts"
	jobsDirName     = "jobs"

	// workspaceLayoutFeature is the daemon capability that names a repository
	// by its key, <project>/<context>.
	workspaceLayoutFeature = "workspace.projects"
)

// reservedProjectNames are the folders of an earlier release in the workspace.
var reservedProjectNames = []string{ProjectsDirName, sessionsDirName}

// RepositoryKey names a repository of a Project for the worker.
func RepositoryKey(project, repository string) string {
	return project + "/" + repository
}

// WorkerRepository is the name the worker of the Agent knows the repository by:
// its key, or the bare name for a daemon of an earlier release.
func WorkerRepository(agent *kubeadpv1alpha1.Agent, project, repository string) string {
	if AgentHasFeature(agent, workspaceLayoutFeature) {
		return RepositoryKey(project, repository)
	}
	return repository
}

// contextMountPath is the mount path of a context of a Project, relative to the
// workspace.
func contextMountPath(project, name string) string {
	return path.Join(project, contextsDirName, name)
}

// legacyRepositoryLinks keeps <workspaceDir>/projects/<name>, the path of a
// repository in an earlier release, as a link to its folder. The name of a
// repository that several Projects have does not say which one is meant.
func legacyRepositoryLinks(workspaceDir string, gms []gitMount) []string {
	byName := map[string][]string{}
	for _, gm := range gms {
		rel := strings.TrimPrefix(path.Clean(gm.mountPath), path.Clean(workspaceDir)+"/")
		if parts := strings.Split(rel, "/"); len(parts) == 3 && parts[1] == contextsDirName {
			byName[parts[2]] = append(byName[parts[2]], gm.mountPath)
		}
	}
	var cmds []string
	for name, targets := range byName {
		if len(targets) > 1 {
			continue
		}
		link := path.Join(ProjectsDir(workspaceDir), name)
		// A folder of its own is a repository that was created there.
		cmds = append(cmds, fmt.Sprintf("{ [ -d %[1]s ] && [ ! -L %[1]s ]; } || { %[2]s; }", shellQuote(link), symlinkCmd(targets[0], link)))
	}
	slices.Sort(cmds)
	return cmds
}

// initialCommitSubject starts the subject of the commit in the empty repository
// of a Project without repositories. repo-sync recognises the repository by it
// (GENERATED_SUBJECT in src/kubeadp-agent/src/core/reposync.rs).
const initialCommitSubject = "kubeadp: initial commit for project "

// workspaceInitScript returns the shell snippet that prepares the folders of
// the Projects and runs the worker command. The folders of the jobs and
// sessions exist from the start, so the sandbox of the first run hides them. A
// Project without repositories gets an empty one of its own name, with one
// commit, because the worktree of a job needs one; an existing one is never
// changed, and the one of an earlier release moves to its folder and stays
// reachable at the old path. homeDirs are created first, so the shell and the
// engine have a writable home.
func workspaceInitScript(workspaceDir, workerCommand string, projects, emptyProjects []string, homeDirs ...string) string {
	var cmds []string
	for _, home := range homeDirs {
		cmds = append(cmds, "mkdir -p "+shellEscape(home))
	}
	legacyRoot := ProjectsDir(workspaceDir)
	cmds = append(cmds, "mkdir -p "+shellEscape(legacyRoot))
	for _, project := range projects {
		dir := path.Join(workspaceDir, project)
		// An earlier release kept a link to the repository of that name here.
		cmds = append(cmds, fmt.Sprintf("if [ -L %[1]s ]; then rm %[1]s; fi", shellEscape(dir)),
			fmt.Sprintf("mkdir -p %s %s %s", shellEscape(path.Join(dir, contextsDirName)),
				shellEscape(path.Join(dir, sessionsDirName)), shellEscape(path.Join(dir, jobsDirName))))
	}
	for _, project := range emptyProjects {
		repo := path.Join(workspaceDir, contextMountPath(project, project))
		legacy := path.Join(legacyRoot, project)
		cmds = append(cmds,
			// The link to a repository the Project had. Its source stays, because
			// earlier runs borrow from it.
			fmt.Sprintf("if [ -L %[1]s ]; then rm %[1]s; fi", shellEscape(repo)),
			fmt.Sprintf(`if [ ! -e %[1]s ] && [ -d %[2]s/.git ] && [ ! -L %[2]s ]; then mv %[2]s %[1]s && ln -s %[1]s %[2]s; fi`,
				shellEscape(repo), shellEscape(legacy)),
			fmt.Sprintf(`if [ ! -d %[1]s/.git ]; then mkdir -p %[1]s && git -C %[1]s init -q -b main && git -C %[1]s -c user.name=kubeadp -c user.email=kubeadp@localhost commit -q --allow-empty -m "%[3]s%[2]s"; fi`,
				shellEscape(repo), project, initialCommitSubject),
			// repo-sync left this when the Project had a repository (place_taken_marker).
			"rm -f "+shellEscape(path.Join(workspaceDir, ".roots", ".place-taken-"+project+"."+project)))
	}
	return strings.Join(append(cmds, workerCommand), "; ")
}
