// Copyright Contributors to the kubeadp project

package controller

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

var notInFileName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// urlContextPath is where the content of a URL context without a mountPath is placed, relative to
// the workspace of an Agent or the worktree of a job.
func urlContextPath(name string) string {
	return path.Join(".kubeadp", "contexts", strings.Trim(notInFileName.ReplaceAllString(name, "-"), "-"))
}

// urlContextNote tells the engine where the content of a URL context is.
func urlContextNote(file string) string {
	return "The content is in the file " + file
}

// urlContextTarget is the file of a URL context of an Agent.
func urlContextTarget(item *kubeadpv1alpha1.ContextItem, workspaceDir string) string {
	if item.MountPath != "" {
		return resolveMountPath(item.MountPath, workspaceDir)
	}
	return path.Join(workspaceDir, urlContextPath(defaultString(item.Name, item.URL.Source)))
}

// buildURLInitContainers returns one container for each URL context of an Agent. It downloads the
// content into the workspace before the worker starts.
func buildURLInitContainers(cfg agentConfig, sysCfg systemConfig) []corev1.Container {
	var containers []corev1.Container
	for i := range cfg.contexts {
		item := &cfg.contexts[i]
		if item.Type != kubeadpv1alpha1.ContextTypeURL || item.URL == nil {
			continue
		}
		env := []corev1.EnvVar{
			{Name: "HOME", Value: DefaultHomeDir},
			{Name: "SHELL", Value: DefaultShell},
			{Name: "URL_SOURCE", Value: item.URL.Source},
			{Name: "URL_TARGET", Value: urlContextTarget(item, cfg.workspaceDir)},
		}
		if len(item.URL.Headers) > 0 {
			headers, _ := json.Marshal(item.URL.Headers) //nolint:errcheck // a map of strings always marshals
			env = append(env, corev1.EnvVar{Name: "URL_HEADERS", Value: string(headers)})
		}
		if item.URL.Timeout != nil {
			env = append(env, corev1.EnvVar{Name: "URL_TIMEOUT", Value: strconv.Itoa(int(*item.URL.Timeout))})
		}
		if item.URL.InsecureSkipTLSVerify {
			env = append(env, corev1.EnvVar{Name: "URL_INSECURE", Value: "true"})
		}
		if item.FileMode != nil {
			env = append(env, corev1.EnvVar{Name: "URL_MODE", Value: strconv.FormatInt(int64(*item.FileMode), 8)})
		}
		if item.URL.SecretRef != nil {
			for _, key := range []string{"token", "username", "password"} {
				env = append(env, corev1.EnvVar{Name: "URL_AUTH_" + strings.ToUpper(key), ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: item.URL.SecretRef.Name},
						Key:                  key,
						Optional:             boolPtr(true),
					},
				}})
			}
		}
		containers = append(containers, corev1.Container{
			Name:            fmt.Sprintf("url-fetch-%d", len(containers)),
			Image:           sysCfg.systemImage,
			ImagePullPolicy: sysCfg.systemImagePullPolicy,
			Command:         []string{"/kubeadp", "url-fetch"},
			Env:             env,
			VolumeMounts:    []corev1.VolumeMount{{Name: WorkspaceVolumeName, MountPath: cfg.workspaceDir}},
		})
	}
	return containers
}
