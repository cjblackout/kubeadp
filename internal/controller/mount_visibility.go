// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Mount visibility detection.
//
// A worker job runs in a sandbox with its own private /tmp and its own HOME:
// it only sees a read-only view (the default read roots /usr, /lib, /bin,
// /sbin, /etc, /opt/tools, the context mounts, /skills, /plugins, /tools and
// the paths listed in worker.sandbox.roPaths plus any extra
// KUBEADP_SANDBOX_RO_PATHS), a read-write worktree, the server HOME as a shared
// rw path, and its private per-session tmpfs mounted at
// /tmp/agent-sandbox-<jobid>. Anything else mounted on the worker pod's
// filesystem — in particular under the server's /tmp, which jobs replace with a
// fresh private tmpfs — is invisible to jobs.
//
// detectMountVisibility looks for such invisible mounts and environment
// variables and reports a human-readable finding for each one so the operator
// can surface them on the Agent. It only inspects the Agent's own wiring
// (podSpec.extraVolumeMounts/extraEnv, credentials, worker.sandbox); the
// server-only mounts the controller itself creates (/tools, the workspace, the
// session volume at /data/sessions — including the persisted HOME
// /data/sessions/home — /etc/kubeadp, /etc/kubeadp-agent, the context and
// CA-bundle mounts, /skills, /plugins) are always visible to jobs and are never
// reported.

// serverOnlyMountRoots are the mount roots the controller creates itself for
// the worker pod. They are either on the default read list and therefore
// always visible to jobs, or are the session/workspace volumes jobs are meant
// to use. They must never be reported as invisible.
var serverOnlyMountRoots = []string{
	"/tools",
	"/data/sessions",
	"/etc/kubeadp",
	"/etc/kubeadp-agent",
	"/etc/ssl/certs/custom-ca",
	"/configmap-files",
	"/skills",
	"/plugins",
}

// defaultReadRoots are the read-only roots the job sandbox exposes by default
// (mirrors the worker policy), independent of worker.sandbox.roPaths.
var defaultReadRoots = []string{
	"/usr",
	"/lib",
	"/bin",
	"/sbin",
	"/etc",
	"/opt/tools",
}

// privateTmpFSPrefix is the per-session private tmpfs directory inside the job
// sandbox. The job id is only known at run time, so any path below this prefix
// is treated as the sandbox's own private /tmp and never reported.
const privateTmpFSPrefix = "/tmp/agent-sandbox-"

// detectMountVisibility inspects the resolved Agent configuration and returns
// a list of human-readable findings for mounts and environment variables that
// a job sandbox cannot see. It returns nil when everything is visible.
func detectMountVisibility(cfg agentConfig) []string {
	roPaths := effectiveROPaths(cfg)
	envAllow := effectiveEnvAllow(cfg)

	var findings []string

	// 1. Extra volume mounts (podSpec.extraVolumeMounts) and credential file
	//    mounts mounted where a job cannot reach them.
	for _, m := range extraVolumeMounts(cfg) {
		if msg := isInvisibleMount(m.MountPath, roPaths); msg != "" {
			findings = append(findings, fmt.Sprintf("mount at %s: %s", m.MountPath, msg))
		}
	}
	for _, cred := range cfg.credentials {
		if cred.MountPath == nil || *cred.MountPath == "" {
			continue
		}
		if msg := isInvisibleMount(*cred.MountPath, roPaths); msg != "" {
			findings = append(findings, fmt.Sprintf("mount at %s: %s", *cred.MountPath, msg))
		}
	}

	// 2. Environment variables that point at a file under an invisible mount:
	//    the job gets the variable (its name is allow-listed) but cannot read
	//    the file it names.
	for _, ev := range extraEnvVars(cfg) {
		path := strings.TrimSpace(ev.Value)
		if ev.ValueFrom != nil || path == "" || !strings.HasPrefix(path, "/") {
			continue
		}
		if !envIsAllowed(envAllow, ev.Name) {
			// Not allow-listed: jobs never see the variable at all, so the
			// file it points at is not advertised to them. No finding.
			continue
		}
		if msg := isInvisibleMount(path, roPaths); msg != "" {
			findings = append(findings, fmt.Sprintf(
				"env var %s points at %s, which jobs cannot see (%s); move the file outside the sandbox tmp and list its parent directory in worker.sandbox.roPaths",
				ev.Name, path, msg))
		}
	}

	return findings
}

// effectiveROPaths returns the read-only roots jobs see, replicating the
// KUBEADP_SANDBOX_RO_PATHS computation in BuildServerDeployment: the
// controller-managed roots, plus worker.sandbox.roPaths and any extra
// KUBEADP_SANDBOX_RO_PATHS override.
func effectiveROPaths(cfg agentConfig) []string {
	set := make(map[string]bool)
	add := func(p string) {
		if p == "" {
			return
		}
		set[filepath.Clean(p)] = true
	}
	add(filepath.Join(cfg.workspaceDir, ".kubeadp"))
	add(DefaultSkillsMountBase)
	add(DefaultPluginsMountBase)
	add(filepath.Dir(OpenCodeConfigPath))
	if cfg.worker != nil && cfg.worker.Sandbox != nil {
		for _, p := range cfg.worker.Sandbox.ROPaths {
			if filepath.IsAbs(p) && !strings.Contains(p, "..") {
				add(p)
			}
		}
	}
	for _, ev := range extraEnvVars(cfg) {
		if ev.Name == "KUBEADP_SANDBOX_RO_PATHS" && ev.Value != "" {
			for _, p := range strings.Split(ev.Value, ":") {
				p = strings.TrimSpace(p)
				if filepath.IsAbs(p) && !strings.Contains(p, "..") {
					add(p)
				}
			}
		}
	}
	var list []string
	for p := range set {
		if p != filepath.Clean(cfg.workspaceDir) && p != "/" {
			list = append(list, p)
		}
	}
	sort.Strings(list)
	return list
}

// effectiveEnvAllow returns the environment variable allow-list jobs see,
// replicating the KUBEADP_SANDBOX_ENV_ALLOW computation in
// BuildServerDeployment.
func effectiveEnvAllow(cfg agentConfig) []string {
	list := []string{"OPENCODE_*"}
	for _, cred := range cfg.credentials {
		if cred.Env != nil && *cred.Env != "" {
			list = append(list, *cred.Env)
		}
	}
	if cfg.worker != nil && cfg.worker.Sandbox != nil {
		list = append(list, cfg.worker.Sandbox.EnvAllow...)
	}
	if cfg.proxy != nil {
		list = append(list, "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy")
	}
	// Names the operator sets via extraEnv are auto-allowed (mirroring
	// BuildServerDeployment); hard-denied secret names are never advertised.
	for _, ev := range extraEnvVars(cfg) {
		if envNameDenied(ev.Name, ev.Value) {
			continue
		}
		list = append(list, ev.Name)
	}
	return uniqueStrings(list)
}

// extraVolumeMounts returns the user-supplied volume mounts on the executor
// container. System-container overrides are ignored: they mount onto init
// containers, not the running sandbox.
func extraVolumeMounts(cfg agentConfig) []corev1.VolumeMount {
	if cfg.podSpec == nil {
		return nil
	}
	return cfg.podSpec.ExtraVolumeMounts
}

// extraEnvVars returns the user-supplied environment variables.
func extraEnvVars(cfg agentConfig) []corev1.EnvVar {
	if cfg.podSpec != nil && len(cfg.podSpec.ExtraEnv) > 0 {
		return cfg.podSpec.ExtraEnv
	}
	return cfg.extraEnv
}

// isInvisibleMount reports whether a mount at mountPath (or a file below it)
// is unreachable from inside a job sandbox. It returns "" when the mount is
// visible, or a short reason when it is invisible. A mount is invisible when it
// sits under the server /tmp (which jobs replace with a fresh private tmpfs)
// without being covered by the documented fix (worker.sandbox.roPaths). Mounts
// the controller creates, the default read roots and /etc are always visible.
func isInvisibleMount(mountPath string, roPaths []string) string {
	p := strings.TrimSuffix(filepath.Clean(mountPath), "/")
	if p == "" || p == "/" {
		return ""
	}
	// Controller-managed mounts are always visible.
	if isUnderKnownRoot(p, serverOnlyMountRoots) {
		return ""
	}
	// Default read roots are visible.
	if isUnderKnownRoot(p, defaultReadRoots) {
		return ""
	}
	// The private per-session tmpfs is the sandbox's own /tmp and is visible.
	if strings.HasPrefix(p, privateTmpFSPrefix) {
		return ""
	}
	// A path covered by roPaths is the documented fix and treated as visible.
	if isCoveredByRO(p, roPaths) {
		return ""
	}
	// Anything else under /tmp is the server's own tmp (this includes the
	// ephemeral server HOME /tmp when session persistence is off): jobs get a
	// fresh private tmpfs instead.
	if isUnderPath(p, "/tmp") {
		return "mount is under /tmp, which jobs replace with a private tmpfs; add its directory to worker.sandbox.roPaths or move it outside /tmp"
	}
	return ""
}

// isUnderKnownRoot reports whether path p is at or below one of the named roots.
func isUnderKnownRoot(p string, roots []string) bool {
	for _, r := range roots {
		if isUnderPath(p, r) {
			return true
		}
	}
	return false
}

// isCoveredByRO reports whether p is at or below one of the effective read-only paths.
func isCoveredByRO(p string, roPaths []string) bool {
	for _, r := range roPaths {
		if isUnderPath(p, r) {
			return true
		}
	}
	return false
}

// envIsAllowed reports whether an env var name is allowed by an allow-list of
// exact names and suffix wildcard patterns (e.g. "OPENCODE_*").
func envIsAllowed(envAllow []string, name string) bool {
	for _, pattern := range envAllow {
		if envMatchesPattern(pattern, name) {
			return true
		}
	}
	return false
}

// envMatchesPattern reports whether name matches an allow-list pattern: a
// pattern ending in '*' matches any name with that prefix, otherwise the match
// is exact.
func envMatchesPattern(pattern, name string) bool {
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == name
}
