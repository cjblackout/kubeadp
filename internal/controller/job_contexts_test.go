// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

func contextsReconciler(t *testing.T) *JobReconciler {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "ns"} }
	return &JobReconciler{Scheme: scheme, Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.ConfigMap{ObjectMeta: meta("guides"), Data: map[string]string{"b.md": "B", "a.md": "A"}},
		&corev1.Secret{ObjectMeta: meta("api"), Data: map[string][]byte{"token": []byte("t0k\n")}},
	).Build()}
}

func contextsAgent() agentConfig {
	return agentConfig{
		workspaceDir: "/workspace",
		credentials:  []kubeadpv1alpha1.Credential{{Name: "api", SecretRef: kubeadpv1alpha1.SecretReference{Name: "api"}}},
		contexts: []kubeadpv1alpha1.ContextItem{{Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "app", Git: &kubeadpv1alpha1.GitContext{
			Repository: "https://git.example.com/team/app.git", SecretRef: &kubeadpv1alpha1.GitSecretReference{Name: "git"},
		}}},
	}
}

func TestJobInputsResolveEveryContextType(t *testing.T) {
	mode := int32(0o755)
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "ns"}, Spec: kubeadpv1alpha1.JobSpec{
		FromPatch: &kubeadpv1alpha1.FromPatchSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "guides"}, Key: "a.md"}},
		Contexts: []kubeadpv1alpha1.ContextItem{
			{Name: "rule", Type: kubeadpv1alpha1.ContextTypeText, Text: "be brief"},
			{Name: "tool", Type: kubeadpv1alpha1.ContextTypeText, Text: "echo", MountPath: "bin/tool", FileMode: &mode},
			{Name: "guide", Type: kubeadpv1alpha1.ContextTypeConfigMap, ConfigMap: &kubeadpv1alpha1.ConfigMapContext{Name: "guides"}, MountPath: "/workspace/docs"},
			{Name: "lib", Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "lib", Git: &kubeadpv1alpha1.GitContext{
				Repository: "https://git.example.com/team/lib.git", Ref: "v1", Path: "src", SecretRef: &kubeadpv1alpha1.GitSecretReference{Name: "git"}}},
			{Name: "spec", Type: kubeadpv1alpha1.ContextTypeURL, URL: &kubeadpv1alpha1.URLContext{
				Source: "https://example.com/spec.json", SecretRef: &kubeadpv1alpha1.URLSecretReference{Name: "api"}}},
		},
	}}
	req := kubeadp.StartRequest{Prompt: "do it"}
	if err := contextsReconciler(t).jobInputs(context.Background(), job, contextsAgent(), &req); err != nil {
		t.Fatal(err)
	}
	if req.FromPatchContent != "A" {
		t.Errorf("patch = %q", req.FromPatchContent)
	}
	for _, want := range []string{"do it", "<context name=\"rule\" type=\"Text\">\nbe brief\n</context>", ".kubeadp/contexts/spec"} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, req.Prompt)
		}
	}
	want := &kubeadp.JobContexts{
		Files: []kubeadp.ContextFile{
			{Path: "bin/tool", Content: "echo", Mode: &mode},
			{Path: "docs/a.md", Content: "A"}, {Path: "docs/b.md", Content: "B"},
		},
		Repositories: []kubeadp.ContextRepository{{Path: "lib", URL: "https://git.example.com/team/lib.git", GitRef: "v1", Subpath: "src", Authenticate: true}},
		URLs:         []kubeadp.ContextURL{{Path: ".kubeadp/contexts/spec", URL: "https://example.com/spec.json", Headers: map[string]string{"Authorization": "Bearer t0k"}}},
	}
	if !reflect.DeepEqual(req.Contexts, want) {
		got, _ := json.Marshal(req.Contexts)
		t.Errorf("contexts = %s", got)
	}
}

func TestJobInputsRefuse(t *testing.T) {
	text := func(path string) kubeadpv1alpha1.ContextItem {
		return kubeadpv1alpha1.ContextItem{Type: kubeadpv1alpha1.ContextTypeText, Text: "x", MountPath: path}
	}
	git := func(repo, secret, path string) kubeadpv1alpha1.ContextItem {
		g := &kubeadpv1alpha1.GitContext{Repository: repo}
		if secret != "" {
			g.SecretRef = &kubeadpv1alpha1.GitSecretReference{Name: secret}
		}
		return kubeadpv1alpha1.ContextItem{Type: kubeadpv1alpha1.ContextTypeGit, Git: g, MountPath: path}
	}
	for name, tc := range map[string]struct {
		contexts []kubeadpv1alpha1.ContextItem
		want     string
	}{
		"a path outside the worktree":     {[]kubeadpv1alpha1.ContextItem{text("../x")}, "not a path below the worktree"},
		"a path outside the workspace":    {[]kubeadpv1alpha1.ContextItem{text("/etc/passwd")}, "not a path below the worktree"},
		"the Git directory":               {[]kubeadpv1alpha1.ContextItem{text(".git/config")}, "not a path below the worktree"},
		"the same path twice":             {[]kubeadpv1alpha1.ContextItem{text("a"), text("b"), text("a")}, `"context-1" and "context-3" have the same path`},
		"a repository without a path":     {[]kubeadpv1alpha1.ContextItem{git("https://git.example.com/a", "", "")}, "needs a mountPath"},
		"a repository over SSH":           {[]kubeadpv1alpha1.ContextItem{git("git@git.example.com:a/b", "", "a")}, "not an https URL"},
		"a Secret the Agent does not use": {[]kubeadpv1alpha1.ContextItem{git("https://git.example.com/a", "other", "a")}, "only credentials of its Agent"},
		"the Secret for another host":     {[]kubeadpv1alpha1.ContextItem{git("https://evil.example.org/a", "git", "a")}, "only credentials of its Agent"},
		"a URL with a foreign Secret": {[]kubeadpv1alpha1.ContextItem{{Type: kubeadpv1alpha1.ContextTypeURL, URL: &kubeadpv1alpha1.URLContext{
			Source: "https://example.com", SecretRef: &kubeadpv1alpha1.URLSecretReference{Name: "other"}}}}, "only credentials of its Agent"},
		"a missing ConfigMap": {[]kubeadpv1alpha1.ContextItem{{Type: kubeadpv1alpha1.ContextTypeConfigMap, MountPath: "a",
			ConfigMap: &kubeadpv1alpha1.ConfigMapContext{Name: "none"}}}, "not found"},
	} {
		t.Run(name, func(t *testing.T) {
			job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "ns"}, Spec: kubeadpv1alpha1.JobSpec{Contexts: tc.contexts}}
			err := contextsReconciler(t).jobInputs(context.Background(), job, contextsAgent(), &kubeadp.StartRequest{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// A Git context of a Project: the Secret must be the Secret of a repository under spec.repos
// of the Project. The error of a run names spec.repos of the Project as the remedy, and a run
// works when a context of the Agent itself holds the credential.
func TestJobInputsGitContextOfAProject(t *testing.T) {
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: "ns"} }
	secretRef := func(secret string) *kubeadpv1alpha1.GitSecretReference {
		return &kubeadpv1alpha1.GitSecretReference{Name: secret}
	}
	project := func() *kubeadpv1alpha1.Project {
		return &kubeadpv1alpha1.Project{ObjectMeta: meta("proj"), Spec: kubeadpv1alpha1.ProjectSpec{Contexts: []kubeadpv1alpha1.ContextItem{{
			Name: "ctx-git", Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "docs",
			Git: &kubeadpv1alpha1.GitContext{Repository: "https://git.example.com/team/docs.git", SecretRef: secretRef("proj-secret")},
		}}}}
	}
	withRepo := func(p *kubeadpv1alpha1.Project) *kubeadpv1alpha1.Project {
		p.Spec.Contexts[0].Git.SecretRef = secretRef("git")
		p.Spec.Repos = []kubeadpv1alpha1.ProjectRepo{{Name: "docs", Git: kubeadpv1alpha1.GitContext{
			Repository: "https://git.example.com/team/docs.git", SecretRef: secretRef("git")}}}
		return p
	}
	remedy := "add the repository to spec.repos of the Project, or remove the secretRef"

	t.Run("the error names spec.repos of the Project", func(t *testing.T) {
		r := contextsReconciler(t)
		if err := r.Create(context.Background(), project()); err != nil {
			t.Fatal(err)
		}
		job := &kubeadpv1alpha1.Job{ObjectMeta: meta("j"), Spec: kubeadpv1alpha1.JobSpec{Project: "proj"}}
		err := r.jobInputs(context.Background(), job, contextsAgent(), &kubeadp.StartRequest{})
		if err == nil || !strings.Contains(err.Error(), `no repository under spec.repos reads host "git.example.com" with Secret "proj-secret"`) ||
			!strings.Contains(err.Error(), remedy) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a repository of the Project", func(t *testing.T) {
		r := contextsReconciler(t)
		if err := r.Create(context.Background(), withRepo(project())); err != nil {
			t.Fatal(err)
		}
		cfg := contextsAgent()
		// The repositories of the Project are contexts of the Agent (applyProjects).
		cfg.contexts = append(cfg.contexts, kubeadpv1alpha1.ContextItem{Type: kubeadpv1alpha1.ContextTypeGit, MountPath: "proj/docs", Git: &kubeadpv1alpha1.GitContext{
			Repository: "https://git.example.com/team/docs.git", SecretRef: secretRef("git")}})
		job := &kubeadpv1alpha1.Job{ObjectMeta: meta("j"), Spec: kubeadpv1alpha1.JobSpec{Project: "proj"}}
		req := &kubeadp.StartRequest{}
		if err := r.jobInputs(context.Background(), job, cfg, req); err != nil {
			t.Fatal(err)
		}
		if len(req.Contexts.Repositories) != 1 || req.Contexts.Repositories[0].URL != "https://git.example.com/team/docs.git" || !req.Contexts.Repositories[0].Authenticate {
			t.Fatalf("repositories = %+v", req.Contexts.Repositories)
		}
	})

	t.Run("the credential of the Agent's own context", func(t *testing.T) {
		r := contextsReconciler(t)
		p := project()
		p.Spec.Contexts[0].Git.SecretRef = secretRef("git") // the Secret of the Agent's own context
		if err := r.Create(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		job := &kubeadpv1alpha1.Job{ObjectMeta: meta("j"), Spec: kubeadpv1alpha1.JobSpec{Project: "proj"}}
		if err := r.jobInputs(context.Background(), job, contextsAgent(), &kubeadp.StartRequest{}); err != nil {
			t.Fatalf("the credential of the Agent's own context must work: %v", err)
		}
	})

	t.Run("the error of a session", func(t *testing.T) {
		r := contextsReconciler(t)
		if err := r.Create(context.Background(), project()); err != nil {
			t.Fatal(err)
		}
		_, _, err := buildSessionContexts(context.Background(), r, "ns", "proj", nil, contextsAgent())
		if err == nil || !strings.Contains(err.Error(), remedy) {
			t.Fatalf("err = %v", err)
		}
	})
}

// The contexts of a job reach the worker; a worker that would drop them gets no job.
func TestSubmitSendsContextsOnlyToAWorkerThatWritesThem(t *testing.T) {
	for name, features := range map[string][]string{"supported": {jobContextsFeature}, "old worker": nil} {
		t.Run(name, func(t *testing.T) {
			var body string
			r, job, agent, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, req *http.Request) {
				b, _ := io.ReadAll(req.Body)
				body = string(b)
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(map[string]string{"job_id": "w-1", "status": "running"})
			})
			project := &kubeadpv1alpha1.Project{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: agent.Namespace}}
			if err := r.Create(context.Background(), project); err != nil {
				t.Fatal(err)
			}
			agent.Status.Worker = &kubeadpv1alpha1.WorkerStatus{Features: features}
			if err := r.Status().Update(context.Background(), agent); err != nil {
				t.Fatal(err)
			}
			job.Spec.Contexts = []kubeadpv1alpha1.ContextItem{{Type: kubeadpv1alpha1.ContextTypeText, Text: "hello", MountPath: "notes.md"}}
			if err := r.Update(context.Background(), job); err != nil {
				t.Fatal(err)
			}
			if _, err := r.submitJobToWorker(context.Background(), job, agentConfig{workspaceDir: "/workspace"}); err != nil {
				t.Fatal(err)
			}
			if features == nil {
				if job.Status.Phase != kubeadpv1alpha1.JobPhaseFailed || body != "" {
					t.Fatalf("phase = %s, body = %s", job.Status.Phase, body)
				}
			} else if job.Status.JobID != "w-1" || !strings.Contains(body, `"path":"notes.md"`) {
				t.Fatalf("status = %+v, body = %s", job.Status, body)
			}
		})
	}
}
