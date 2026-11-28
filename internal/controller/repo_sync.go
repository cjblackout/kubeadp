// Copyright Contributors to the KubeOpenCode project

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

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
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
	RepoSyncHashAnnotationKey = "kubeopencode.io/repo-sync-hash"

	// RepoSyncContainerName is the name of the sidecar (and init) container.
	RepoSyncContainerName = "repo-sync"

	// RepoSyncTokenEnv is the env var holding the Git token on the repo-sync containers.
	RepoSyncTokenEnv = "KUBEADP_REPO_SYNC_TOKEN"

	// DefaultRepoSyncPeriodSeconds is the default sync period (sync.interval).
	DefaultRepoSyncPeriodSeconds = 300

	// MinRepoSyncPeriodSeconds is the minimum period accepted by repo-sync.
	MinRepoSyncPeriodSeconds = 30

	// IdleRepoSyncPeriodSeconds is the period of contexts without sync.enabled (one refresh per day).
	IdleRepoSyncPeriodSeconds = 86400
)

// repoSyncRepo is one repository of the repo-sync configuration.
type repoSyncRepo struct {
	name, url, ref, root, link string
	periodSecs                 int64
	depth                      int
	gm                         gitMount
}

// repoSyncPlan is the repo-sync configuration derived from the Git contexts of an Agent.
type repoSyncPlan struct {
	repos      []repoSyncRepo
	secretName string // the single Secret whose password key is the Git token
}

// RepoSyncConfigMapName returns the ConfigMap name of an Agent's repo-sync configuration.
func RepoSyncConfigMapName(agentName string) string {
	return agentName + RepoSyncConfigMapSuffix
}

// planRepoSync derives the repo-sync configuration. It is pure; validateRepoSync
// reports what cannot be expressed.
func planRepoSync(workspaceDir string, gms []gitMount) *repoSyncPlan {
	plan := &repoSyncPlan{}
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
		}
		period := int64(IdleRepoSyncPeriodSeconds)
		if gm.syncEnabled {
			period = max(int64(gm.syncInterval.Seconds()), MinRepoSyncPeriodSeconds)
		}
		plan.repos = append(plan.repos, repoSyncRepo{
			name: name, url: gm.repository, ref: gm.ref, link: link,
			root:       path.Join(workspaceDir, ".roots", name),
			periodSecs: period, depth: max(gm.depth, DefaultGitDepth), gm: gm,
		})
		if plan.secretName == "" {
			plan.secretName = gm.secretName
		}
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
	secret := ""
	for _, gm := range gms {
		if filepath.Clean(gm.mountPath) == filepath.Clean(workspaceDir) {
			return fmt.Errorf("git context %q: repo-sync cannot link the workspace root; use a subdirectory as mountPath", gm.contextName)
		}
		if path.Dir(path.Clean(gm.mountPath)) == "/" && !isUnderPath(gm.mountPath, workspaceDir) {
			return fmt.Errorf("git context %q: mountPath %q must not be a direct child of /", gm.contextName, gm.mountPath)
		}
		if gm.secretName != "" {
			if secret != "" && secret != gm.secretName {
				return fmt.Errorf("git context %q: repo-sync supports one token per Agent, but Secrets %q and %q are used", gm.contextName, secret, gm.secretName)
			}
			secret = gm.secretName
		}
	}
	return nil
}

// renderConfig renders repo-sync.toml.
func (p *repoSyncPlan) renderConfig() string {
	var b strings.Builder
	b.WriteString("[repo_sync]\n")
	if p.secretName != "" {
		fmt.Fprintf(&b, "token_env = %s\n", strconv.Quote(RepoSyncTokenEnv))
	}
	for _, r := range p.repos {
		fmt.Fprintf(&b, "\n[[repo_sync.repos]]\nname = %s\nurl = %s\nref = %s\nroot = %s\nlink = %s\nperiod_secs = %d\ndepth = %d\n",
			strconv.Quote(r.name), strconv.Quote(r.url), strconv.Quote(r.ref),
			strconv.Quote(r.root), strconv.Quote(r.link), r.periodSecs, r.depth)
	}
	return b.String()
}

// symlinkScript links mountPaths that point into a subdirectory of a repository
// (repoPath or names) to the repo-sync link; plain mounts are linked by repo-sync itself.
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
	return strings.Join(cmds, "; ")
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
func BuildRepoSyncConfigMap(agent *kubeopenv1alpha1.Agent, config string) *corev1.ConfigMap {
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
		ImagePullPolicy: inferImagePullPolicy(image),
		Command:         []string{bin, "repo-sync", args},
		Env:             []corev1.EnvVar{{Name: "HOME", Value: DefaultHomeDir}},
		VolumeMounts: append([]corev1.VolumeMount{
			{Name: WorkspaceVolumeName, MountPath: workspaceDir},
			{Name: RepoSyncConfigVolumeName, MountPath: RepoSyncConfigPath, SubPath: RepoSyncConfigKey, ReadOnly: true},
		}, mounts...),
		SecurityContext: defaultSecurityContext(),
	}
	if plan.secretName != "" {
		c.Env = append(c.Env, corev1.EnvVar{Name: RepoSyncTokenEnv, ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: plan.secretName}, Key: "password"},
		}})
	}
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
