// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/base64"
	"fmt"
	"path"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// jobContextsFeature is the worker feature that writes contexts into the worktree of a job.
const jobContextsFeature = "job.contexts"

// jobInputs resolves what a Job reads from other objects: its patch and its contexts. A context
// with a path becomes a file or directory of the job's worktree, one without a path is added to the
// prompt. Git and URL contexts are fetched by the worker.
func (r *JobReconciler) jobInputs(ctx context.Context, job *kubeadpv1alpha1.Job, cfg agentConfig, req *kubeadp.StartRequest) error {
	if patch := job.Spec.FromPatch; patch != nil && patch.ConfigMapKeyRef != nil {
		ref := patch.ConfigMapKeyRef
		content, err := getConfigMapKeyFromReader(r.Client, ctx, job.Namespace, ref.Name, ref.Key, ref.Optional)
		if err != nil {
			return fmt.Errorf("fromPatch: %w", err)
		}
		req.FromPatchContent = content
	}

	var project *kubeadpv1alpha1.Project
	var projectCtxs []kubeadpv1alpha1.ContextItem
	if job.Spec.Project != "" {
		var proj kubeadpv1alpha1.Project
		if err := r.Get(ctx, types.NamespacedName{Namespace: job.Namespace, Name: job.Spec.Project}, &proj); err != nil {
			return fmt.Errorf("project %q contexts: %w", job.Spec.Project, err)
		}
		project = &proj
		projectCtxs = proj.Spec.Contexts
	}
	mergedCtxs := make([]kubeadpv1alpha1.ContextItem, 0, len(projectCtxs)+len(job.Spec.Contexts))
	// mergedFrom names, per merged context, the Project it comes from (nil for the run's own).
	mergedFrom := make([]*kubeadpv1alpha1.Project, 0, len(projectCtxs)+len(job.Spec.Contexts))
	jobNamed := make(map[string]struct{}, len(job.Spec.Contexts))
	for _, c := range job.Spec.Contexts {
		if c.Name != "" {
			jobNamed[c.Name] = struct{}{}
		}
	}
	for _, c := range projectCtxs {
		if c.Name != "" {
			if _, overridden := jobNamed[c.Name]; overridden {
				continue
			}
		}
		mergedCtxs = append(mergedCtxs, c)
		mergedFrom = append(mergedFrom, project)
	}
	mergedCtxs = append(mergedCtxs, job.Spec.Contexts...)
	mergedFrom = append(mergedFrom, make([]*kubeadpv1alpha1.Project, len(job.Spec.Contexts))...)

	var contexts kubeadp.JobContexts
	used := map[string]string{}
	for i := range mergedCtxs {
		item := &mergedCtxs[i]
		name := defaultString(item.Name, fmt.Sprintf("context-%d", i+1))
		var added kubeadp.JobContexts
		if err := r.addJobContext(ctx, job.Namespace, cfg, name, item, mergedFrom[i], req, &added); err != nil {
			return fmt.Errorf("context %q: %w", name, err)
		}
		for _, p := range added.Paths() {
			if other, ok := used[p]; ok {
				return fmt.Errorf("contexts %q and %q have the same path %q", other, name, p)
			}
			used[p] = name
		}
		contexts.Files = append(contexts.Files, added.Files...)
		contexts.Repositories = append(contexts.Repositories, added.Repositories...)
		contexts.URLs = append(contexts.URLs, added.URLs...)
	}
	if len(used) > 0 {
		req.Contexts = &contexts
	}
	return nil
}

// buildSessionContexts resolves Project and AgentSession contexts into the
// same JobContexts wire form used by Jobs, and returns the text of the contexts
// without a path.
func buildSessionContexts(
	ctx context.Context,
	r *JobReconciler,
	namespace string,
	projectName string,
	sessionContexts []kubeadpv1alpha1.ContextItem,
	cfg agentConfig,
) (*kubeadp.JobContexts, string, error) {
	var project *kubeadpv1alpha1.Project
	var projectCtxs []kubeadpv1alpha1.ContextItem
	if projectName != "" {
		var proj kubeadpv1alpha1.Project
		if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: projectName}, &proj); err != nil {
			return nil, "", fmt.Errorf("project %q contexts: %w", projectName, err)
		}
		project = &proj
		projectCtxs = proj.Spec.Contexts
	}
	mergedCtxs := make([]kubeadpv1alpha1.ContextItem, 0, len(projectCtxs)+len(sessionContexts))
	// mergedFrom names, per merged context, the Project it comes from (nil for the run's own).
	mergedFrom := make([]*kubeadpv1alpha1.Project, 0, len(projectCtxs)+len(sessionContexts))
	sessNamed := make(map[string]struct{}, len(sessionContexts))
	for _, c := range sessionContexts {
		if c.Name != "" {
			sessNamed[c.Name] = struct{}{}
		}
	}
	for _, c := range projectCtxs {
		if c.Name != "" {
			if _, overridden := sessNamed[c.Name]; overridden {
				continue
			}
		}
		mergedCtxs = append(mergedCtxs, c)
		mergedFrom = append(mergedFrom, project)
	}
	mergedCtxs = append(mergedCtxs, sessionContexts...)
	mergedFrom = append(mergedFrom, make([]*kubeadpv1alpha1.Project, len(sessionContexts))...)
	if len(mergedCtxs) == 0 {
		return nil, "", nil
	}

	var contexts kubeadp.JobContexts
	var req kubeadp.StartRequest
	used := map[string]string{}
	for i := range mergedCtxs {
		item := &mergedCtxs[i]
		name := defaultString(item.Name, fmt.Sprintf("context-%d", i+1))
		var added kubeadp.JobContexts
		if err := r.addJobContext(ctx, namespace, cfg, name, item, mergedFrom[i], &req, &added); err != nil {
			return nil, "", fmt.Errorf("context %q: %w", name, err)
		}
		for _, p := range added.Paths() {
			if other, ok := used[p]; ok {
				return nil, "", fmt.Errorf("contexts %q and %q have the same path %q", other, name, p)
			}
			used[p] = name
		}
		contexts.Files = append(contexts.Files, added.Files...)
		contexts.Repositories = append(contexts.Repositories, added.Repositories...)
		contexts.URLs = append(contexts.URLs, added.URLs...)
	}
	if len(used) == 0 {
		return nil, req.Prompt, nil
	}
	return &contexts, req.Prompt, nil
}

// addJobContext resolves one context of a run. fromProject names the Project the context comes
// from, nil for a context of the run itself; the error of a Git context with an unresolvable
// Secret then points to spec.repos of that Project.
func (r *JobReconciler) addJobContext(ctx context.Context, namespace string, cfg agentConfig, name string, item *kubeadpv1alpha1.ContextItem, fromProject *kubeadpv1alpha1.Project, req *kubeadp.StartRequest, contexts *kubeadp.JobContexts) error {
	target := ""
	if item.MountPath != "" && item.Type != kubeadpv1alpha1.ContextTypeRuntime {
		var err error
		if target, err = worktreePath(item.MountPath, cfg.workspaceDir); err != nil {
			return err
		}
	}
	toPrompt := func(content string) {
		req.Prompt = strings.TrimSpace(fmt.Sprintf("%s\n\n<context name=%q type=%q>\n%s\n</context>", req.Prompt, name, item.Type, content))
	}

	switch {
	case item.Type == kubeadpv1alpha1.ContextTypeGit && item.Git != nil:
		git := item.Git
		if target == "" {
			return fmt.Errorf("a Git context needs a mountPath")
		}
		if gitHost(git.Repository) == "" {
			return fmt.Errorf("repository %q is not an https URL", git.Repository)
		}
		if git.SecretRef != nil && !agentUsesGitSecret(cfg, git.SecretRef.Name, git.Repository) {
			if fromProject != nil {
				if _, err := projectGitContextProblem(fromProject, name, item); err != nil {
					return err
				}
			}
			return fmt.Errorf("the Agent has no Git repository on this host with Secret %q; a job uses only credentials of its Agent", git.SecretRef.Name)
		}
		contexts.Repositories = append(contexts.Repositories, kubeadp.ContextRepository{
			Path: target, URL: git.Repository, GitRef: git.Ref, Subpath: git.Path,
			Submodules: git.RecurseSubmodules, Authenticate: git.SecretRef != nil,
		})
		return nil

	case item.Type == kubeadpv1alpha1.ContextTypeURL && item.URL != nil:
		if target == "" {
			target = urlContextPath(name)
			toPrompt(urlContextNote(target))
		}
		headers, err := r.contextURLHeaders(ctx, namespace, cfg, item.URL)
		if err != nil {
			return err
		}
		contexts.URLs = append(contexts.URLs, kubeadp.ContextURL{
			Path: target, URL: item.URL.Source, Headers: headers, Mode: item.FileMode,
			Insecure: item.URL.InsecureSkipTLSVerify, TimeoutSeconds: item.URL.Timeout,
		})
		return nil

	case item.Type == kubeadpv1alpha1.ContextTypeConfigMap && item.ConfigMap != nil && item.ConfigMap.Key == "" && target != "":
		ref := item.ConfigMap
		cm := &corev1.ConfigMap{}
		if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, cm); err != nil {
			if ref.Optional != nil && *ref.Optional {
				return nil
			}
			return err
		}
		keys := make([]string, 0, len(cm.Data))
		for key := range cm.Data {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			contexts.Files = append(contexts.Files, kubeadp.ContextFile{Path: path.Join(target, key), Content: cm.Data[key], Mode: item.FileMode})
		}
		return nil

	case item.Type == kubeadpv1alpha1.ContextTypeText,
		item.Type == kubeadpv1alpha1.ContextTypeRuntime,
		item.Type == kubeadpv1alpha1.ContextTypeConfigMap && item.ConfigMap != nil:
		content, _, _, err := resolveContextContentFromReader(r.Client, ctx, namespace, name, cfg.workspaceDir, item, target)
		if err != nil {
			return err
		}
		if target != "" {
			contexts.Files = append(contexts.Files, kubeadp.ContextFile{Path: target, Content: content, Mode: item.FileMode})
		} else if content != "" {
			toPrompt(content)
		}
		return nil

	default:
		return fmt.Errorf("a %s context is not possible on a job, or its settings are missing", item.Type)
	}
}

// worktreePath is the path of a context below the worktree of the job.
func worktreePath(mountPath, workspaceDir string) (string, error) {
	p := path.Clean(mountPath)
	if path.IsAbs(p) {
		p = strings.TrimPrefix(p, path.Clean(workspaceDir)+"/")
	}
	if path.IsAbs(p) || p == "." || p == ".." || strings.HasPrefix(p, "../") || p == ".git" || strings.HasPrefix(p, ".git/") {
		return "", fmt.Errorf("mountPath %q is not a path below the worktree of the job", mountPath)
	}
	return p, nil
}

// agentUsesGitSecret reports whether the Agent reads repositories of the same host with the Secret,
// so that its worker holds that credential.
func agentUsesGitSecret(cfg agentConfig, secret, repository string) bool {
	host := gitHost(repository)
	for _, item := range cfg.contexts {
		if g := item.Git; g != nil && g.SecretRef != nil && g.SecretRef.Name == secret && gitHost(g.Repository) == host {
			return true
		}
	}
	return false
}

// contextURLHeaders adds the credential of a URL context to its headers.
func (r *JobReconciler) contextURLHeaders(ctx context.Context, namespace string, cfg agentConfig, u *kubeadpv1alpha1.URLContext) (map[string]string, error) {
	headers := map[string]string{}
	for k, v := range u.Headers {
		if u.SecretRef == nil || !strings.EqualFold(k, "Authorization") {
			headers[k] = v
		}
	}
	if u.SecretRef == nil {
		return headers, nil
	}
	name := u.SecretRef.Name
	found := false
	for _, c := range cfg.credentials {
		found = found || c.SecretRef.Name == name
	}
	if !found {
		return nil, fmt.Errorf("the Agent has no credential from Secret %q; a job uses only credentials of its Agent", name)
	}
	secret := &corev1.Secret{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, secret); err != nil {
		return nil, err
	}
	value := func(key string) string { return strings.TrimSpace(string(secret.Data[key])) }
	switch {
	case value("token") != "":
		headers["Authorization"] = "Bearer " + value("token")
	case value("username") != "" && value("password") != "":
		headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(value("username")+":"+value("password")))
	default:
		return nil, fmt.Errorf("the Secret %q has neither token nor username and password", name)
	}
	return headers, nil
}
