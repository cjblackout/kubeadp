// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// RepoSyncConfigMapSuffix is appended to the Agent name for the repo-sync ConfigMap.
	RepoSyncConfigMapSuffix = "-repo-sync"

	// RepoSyncConfigKey is the ConfigMap key holding the repo-sync configuration.
	RepoSyncConfigKey = "repo-sync.toml"

	// RepoSyncConfigPath is where kubeadp-agent repo-sync reads its configuration.
	RepoSyncConfigPath = "/etc/kubeadp-agent/repo-sync.toml"

	// RepoSyncConfigVolumeName is the volume holding the repo-sync ConfigMap.
	RepoSyncConfigVolumeName = "repo-sync-config"

	// RepoSyncHashAnnotationKey carries the repo-sync configuration hash on the pod template.
	RepoSyncHashAnnotationKey = "kubeadp.io/repo-sync-hash"

	// RepoSyncContainerName is the name of the sidecar (and init) container.
	RepoSyncContainerName = "repo-sync"

	// DefaultRepoSyncPeriodSeconds is the default sync period (sync.interval).
	DefaultRepoSyncPeriodSeconds = 300

	// MinRepoSyncPeriodSeconds is the minimum period accepted by repo-sync.
	MinRepoSyncPeriodSeconds = 30

	// IdleRepoSyncPeriodSeconds is the period of contexts without sync.enabled (one refresh per day).
	IdleRepoSyncPeriodSeconds = 86400

	// ProjectsDirName is the directory below the workspace root that holds the
	// checkouts of Git contexts with a relative mount path and of the default
	// project. The old direct path <workspaceDir>/<name> is kept as a symlink
	// to <workspaceDir>/projects/<name> so existing references keep working.
	ProjectsDirName = "projects"
)

// ProjectsDir is the directory that holds the project checkouts of the
// workspace.
func ProjectsDir(workspaceDir string) string {
	return path.Join(workspaceDir, ProjectsDirName)
}

// isRelativeProjectsMount reports whether a Git context checkout lives in the
// projects directory: its mount path is a single relative component resolved
// directly under the workspace root. Sub-path mounts (a deeper relative path)
// and absolute mount paths are not moved.
func isRelativeProjectsMount(workspaceDir, mountPath string) bool {
	rel := strings.TrimPrefix(path.Clean(mountPath), path.Clean(workspaceDir)+"/")
	if rel == path.Clean(mountPath) || rel == "" {
		return false
	}
	return !strings.ContainsRune(rel, '/')
}

// repoSyncRepo is one repository of the repo-sync configuration.
type repoSyncRepo struct {
	name, url, ref, root, link string
	periodSecs                 int64
	depth                      int
	recurseSubmodules          bool
	tokenEnv                   string // env var with this repo's token (empty: anonymous)
	usernameEnv                string // env var with this repo's username (empty: default)
	gm                         gitMount
}

// repoSyncPlan is the repo-sync configuration derived from the Git contexts of an Agent.
type repoSyncPlan struct {
	repos []repoSyncRepo
	creds []gitCredential // one per Git host; each repo uses the token of its host
	links []string        // commands that keep the paths of an earlier release
}

// RepoSyncConfigMapName returns the ConfigMap name of an Agent's repo-sync configuration.
func RepoSyncConfigMapName(agentName string) string {
	return agentName + RepoSyncConfigMapSuffix
}

// planRepoSync derives the repo-sync configuration. It is pure; validateRepoSync
// reports what cannot be expressed.
func planRepoSync(workspaceDir string, gms []gitMount) *repoSyncPlan {
	plan := &repoSyncPlan{}
	// An ambiguous host is reported by validateRepoSync; the plan keeps the first Secret of a host.
	plan.creds, _ = planGitCredentials(gms)
	plan.links = legacyRepositoryLinks(workspaceDir, gms)
	seen := map[string]bool{}
	for i, gm := range gms {
		name := sanitizeRepoName(gm.contextName)
		if seen[name] {
			name = fmt.Sprintf("%s-%d", name, i)
		}
		seen[name] = true

		link := gm.mountPath
		if gm.repoPath != "" || len(gm.names) > 0 {
			link = path.Join(workspaceDir, ".repos", name)
		} else if isRelativeProjectsMount(workspaceDir, gm.mountPath) {
			// A relative single-component mount: the checkout lives in the
			// projects directory (named by the mount's basename, which is the
			// project name Jobs use); symlinkScript keeps the old path as a
			// compatibility symlink to it.
			link = path.Join(ProjectsDir(workspaceDir), path.Base(gm.mountPath))
		}
		period := int64(IdleRepoSyncPeriodSeconds)
		if gm.syncEnabled {
			period = max(int64(gm.syncInterval.Seconds()), MinRepoSyncPeriodSeconds)
		}
		repo := repoSyncRepo{
			name: name, url: gm.repository, ref: gm.ref, link: link,
			root:              path.Join(workspaceDir, ".roots", name),
			periodSecs:        period,
			depth:             max(gm.depth, DefaultGitDepth),
			recurseSubmodules: gm.recurseSubmodules,
			gm:                gm,
		}
		if gm.secretName != "" {
			if c, ok := credentialFor(plan.creds, gm.repository); ok {
				repo.tokenEnv = c.tokenEnv()
				repo.usernameEnv = c.usernameEnv()
			}
		}
		plan.repos = append(plan.repos, repo)
	}
	return plan
}

func sanitizeRepoName(s string) string {
	b := []byte(strings.ToLower(s))
	for i, c := range b {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '.' && c != '_' {
			b[i] = '-'
		}
	}
	if len(b) == 0 || b[0] == '-' || b[0] == '.' {
		b = append([]byte("r"), b...)
	}
	return string(b)
}

// validateRepoSync reports Git contexts repo-sync cannot serve.
func validateRepoSync(workspaceDir string, gms []gitMount) error {
	if _, err := planGitCredentials(gms); err != nil {
		return err
	}
	for _, gm := range gms {
		if filepath.Clean(gm.mountPath) == filepath.Clean(workspaceDir) {
			return fmt.Errorf("git context %q: repo-sync cannot link the workspace root; use a subdirectory as mountPath", gm.contextName)
		}
		if path.Dir(path.Clean(gm.mountPath)) == "/" && !isUnderPath(gm.mountPath, workspaceDir) {
			return fmt.Errorf("git context %q: mountPath %q must not be a direct child of /", gm.contextName, gm.mountPath)
		}
		if path.Clean(gm.mountPath) == ProjectsDir(workspaceDir) {
			return fmt.Errorf("git context %q: mountPath %q is the projects directory and cannot be a project name; use a different name", gm.contextName, gm.mountPath)
		}
	}
	return nil
}

// renderConfig renders repo-sync.toml.
func (p *repoSyncPlan) renderConfig() string {
	var b strings.Builder
	b.WriteString("[repo_sync]\n")
	for _, r := range p.repos {
		fmt.Fprintf(&b, "\n[[repo_sync.repos]]\nname = %s\nurl = %s\nref = %s\nroot = %s\nlink = %s\nperiod_secs = %d\ndepth = %d\n",
			strconv.Quote(r.name), strconv.Quote(r.url), strconv.Quote(r.ref),
			strconv.Quote(r.root), strconv.Quote(r.link), r.periodSecs, r.depth)
		if r.recurseSubmodules {
			b.WriteString("recurse_submodules = true\n")
		}
		if r.tokenEnv != "" {
			fmt.Fprintf(&b, "token_env = %s\n", strconv.Quote(r.tokenEnv))
		}
		if r.usernameEnv != "" {
			fmt.Fprintf(&b, "username_env = %s\n", strconv.Quote(r.usernameEnv))
		}
	}
	return b.String()
}

// symlinkScript links mountPaths that point into a subdirectory of a repository
// (repoPath or names) to the repo-sync link; plain mounts are linked by repo-sync itself.
// A checkout linked into the projects directory is additionally linked from the
// legacy direct path (the relative mount path) to the projects checkout.
func (p *repoSyncPlan) symlinkScript() string {
	var cmds []string
	for _, r := range p.repos {
		if r.link == r.gm.mountPath {
			continue
		}
		src := path.Join(r.link, r.gm.repoPath)
		if len(r.gm.names) == 0 {
			cmds = append(cmds, symlinkCmd(src, r.gm.mountPath))
			continue
		}
		for _, n := range r.gm.names {
			cmds = append(cmds, symlinkCmd(path.Join(src, n), path.Join(r.gm.mountPath, n)))
		}
	}
	return strings.Join(append(cmds, p.links...), "; ")
}

func symlinkCmd(src, dst string) string {
	return fmt.Sprintf("mkdir -p %s && ln -sfn %s %s", shellQuote(path.Dir(dst)), shellQuote(src), shellQuote(dst))
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// externalDirs lists the directories outside workspaceDir that must be shared
// (emptyDir) between the repo-sync containers and the server container.
func (p *repoSyncPlan) externalDirs(workspaceDir string) []string {
	set := map[string]bool{}
	for _, r := range p.repos {
		for _, t := range []string{r.link, r.gm.mountPath} {
			if !isUnderPath(t, workspaceDir) {
				set[path.Dir(path.Clean(t))] = true
			}
		}
	}
	dirs := make([]string, 0, len(set))
	for d := range set {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	return dirs
}

// BuildRepoSyncConfigMap creates the ConfigMap with the repo-sync configuration.
func BuildRepoSyncConfigMap(agent *kubeadpv1alpha1.Agent, config string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      RepoSyncConfigMapName(agent.Name),
			Namespace: agent.Namespace,
			Labels:    getServerLabels(agent.Name),
		},
		Data: map[string]string{RepoSyncConfigKey: config},
	}
}

// buildRepoSyncContainer builds the repo-sync container; args is "--once" (init
// container) or "--loop" (sidecar). bin is the kubeadp-agent binary path.
func buildRepoSyncContainer(args, bin, image string, plan *repoSyncPlan, workspaceDir string, mounts []corev1.VolumeMount, agentCfg agentConfig) corev1.Container {
	c := corev1.Container{
		Name:            RepoSyncContainerName,
		Image:           image,
		ImagePullPolicy: kubeadpImagePullPolicy(image),
		Command:         []string{bin, "repo-sync", args},
		Env:             []corev1.EnvVar{{Name: "HOME", Value: DefaultHomeDir}},
		VolumeMounts: append([]corev1.VolumeMount{
			{Name: WorkspaceVolumeName, MountPath: workspaceDir},
			{Name: RepoSyncConfigVolumeName, MountPath: RepoSyncConfigPath, SubPath: RepoSyncConfigKey, ReadOnly: true},
		}, mounts...),
		SecurityContext:          defaultSecurityContext(),
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}
	c.Env = append(c.Env, tokenEnvVars(plan.creds)...)
	if args == "--loop" {
		c.Resources = corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
			Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("200m"), corev1.ResourceMemory: resource.MustParse("256Mi")},
		}
	} else {
		c.Name = RepoSyncContainerName + "-init"
	}
	return c
}
