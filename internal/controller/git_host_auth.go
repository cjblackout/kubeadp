// Copyright Contributors to the KubeOpenCode project

package controller

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

const (
	// GitCredentialsEnv tells the kubeadp-agent worker which Git hosts it may authenticate to when it
	// fetches a project's source. It holds env var NAMES only (a JSON array); the tokens come from
	// the Secrets of the Agent's Git contexts through GitTokenEnvPrefix/GitUsernameEnvPrefix variables.
	GitCredentialsEnv = "KUBEADP_GIT_CREDENTIALS"

	// GitTokenEnvPrefix and GitUsernameEnvPrefix prefix the per-host env vars (suffixed with the index
	// of the host) that carry the "password" and "username" keys of a Git context's Secret.
	GitTokenEnvPrefix    = "KUBEADP_GIT_TOKEN_"
	GitUsernameEnvPrefix = "KUBEADP_GIT_USERNAME_"
)

// gitCredential is the credential of one Git host: the Secret (keys "password", optionally "username")
// of the Git contexts that clone from it.
type gitCredential struct {
	host       string
	secretName string
	index      int
}

func (g gitCredential) tokenEnv() string { return fmt.Sprintf("%s%d", GitTokenEnvPrefix, g.index) }
func (g gitCredential) usernameEnv() string {
	return fmt.Sprintf("%s%d", GitUsernameEnvPrefix, g.index)
}

// gitHost returns the lower-case host[:port] of an http(s) repository URL, or "" for any other remote
// (ssh, scp-like, local paths): only HTTPS token authentication is supported.
func gitHost(repository string) string {
	u, err := url.Parse(repository)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Host)
}

// planGitCredentials derives one credential per Git host from the Git contexts that name a Secret.
// Several hosts may be used by one Agent (each with its own Secret); two Secrets for the same host are
// ambiguous and rejected.
func planGitCredentials(gms []gitMount) ([]gitCredential, error) {
	var creds []gitCredential
	byHost := map[string]int{}
	for _, gm := range gms {
		host := gitHost(gm.repository)
		if host == "" || gm.secretName == "" {
			continue
		}
		if i, ok := byHost[host]; ok {
			if creds[i].secretName != gm.secretName {
				return nil, fmt.Errorf("git context %q: Secrets %q and %q are both used for %s; use one Secret per Git host",
					gm.contextName, creds[i].secretName, gm.secretName, host)
			}
			continue
		}
		byHost[host] = len(creds)
		creds = append(creds, gitCredential{host: host, secretName: gm.secretName, index: len(creds)})
	}
	return creds, nil
}

// credentialFor returns the credential of a repository's host.
func credentialFor(creds []gitCredential, repository string) (gitCredential, bool) {
	host := gitHost(repository)
	for _, c := range creds {
		if c.host == host {
			return c, true
		}
	}
	return gitCredential{}, false
}

// tokenEnvVars are the Secret-backed env vars of the credentials ("password" is required for the token
// to be sent; "username" is optional).
func tokenEnvVars(creds []gitCredential) []corev1.EnvVar {
	var envs []corev1.EnvVar
	for _, c := range creds {
		ref := corev1.LocalObjectReference{Name: c.secretName}
		optional := true
		envs = append(envs,
			corev1.EnvVar{Name: c.tokenEnv(), ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: ref, Key: "password", Optional: &optional},
			}},
			corev1.EnvVar{Name: c.usernameEnv(), ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: ref, Key: "username", Optional: &optional},
			}},
		)
	}
	return envs
}

// workerCredentialEnv is the env of the worker container: the Secret-backed variables plus the
// KUBEADP_GIT_CREDENTIALS setting that names them per host.
func workerCredentialEnv(creds []gitCredential) []corev1.EnvVar {
	if len(creds) == 0 {
		return nil
	}
	type entry struct {
		Host        string `json:"host"`
		UsernameEnv string `json:"username_env"`
		TokenEnv    string `json:"token_env"`
	}
	entries := make([]entry, 0, len(creds))
	for _, c := range creds {
		entries = append(entries, entry{Host: c.host, UsernameEnv: c.usernameEnv(), TokenEnv: c.tokenEnv()})
	}
	raw, _ := json.Marshal(entries)
	return append(tokenEnvVars(creds), corev1.EnvVar{Name: GitCredentialsEnv, Value: string(raw)})
}
