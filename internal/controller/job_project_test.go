// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestResolveJobRepository(t *testing.T) {
	for name, tt := range map[string]struct {
		project, repository string
		agentProjects       []string
		projectRepos        map[string][]string
		want                string
		wantErr             string
	}{
		"no project is an error": {
			project: "", agentProjects: []string{"app"}, projectRepos: map[string][]string{"app": {"api"}},
			wantErr: "project not attached",
		},
		"project not attached to the agent": {
			project: "other", agentProjects: []string{"app"}, projectRepos: map[string][]string{"other": {"api"}},
			wantErr: "not attached to agent",
		},
		"project does not exist": {
			project: "app", agentProjects: []string{"app"}, projectRepos: map[string][]string{},
			wantErr: "does not exist",
		},
		"the single repository of the project is picked": {
			project: "app", agentProjects: []string{"app"}, projectRepos: map[string][]string{"app": {"api"}},
			want: "api",
		},
		"spec.repository names one of the project repositories": {
			project: "app", repository: "ui", agentProjects: []string{"app"}, projectRepos: map[string][]string{"app": {"api", "ui"}},
			want: "ui",
		},
		"several repositories without spec.repository is an error": {
			project: "app", agentProjects: []string{"app"}, projectRepos: map[string][]string{"app": {"api", "ui"}},
			wantErr: `name one with spec.repository`,
		},
		"spec.repository not among the project repositories is an error": {
			project: "app", repository: "other", agentProjects: []string{"app"}, projectRepos: map[string][]string{"app": {"api"}},
			wantErr: "is not one of them",
		},
		"project without repositories resolves to its own name": {
			project: "app", agentProjects: []string{"app"}, projectRepos: map[string][]string{"app": {}},
			want: "app",
		},
		"spec.repository equal to the project name of an empty project is accepted": {
			project: "app", repository: "app", agentProjects: []string{"app"}, projectRepos: map[string][]string{"app": {}},
			want: "app",
		},
	} {
		t.Run(name, func(t *testing.T) {
			scheme := kubeadpTestScheme(t)
			agent := testProjectAgent(tt.agentProjects...)
			objs := []client.Object{agent}
			for pname, repos := range tt.projectRepos {
				objs = append(objs, testProject(pname, repos...))
			}
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()

			job := &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Namespace: "ns"},
				Spec: kubeadpv1alpha1.JobSpec{
					Project:    tt.project,
					Repository: tt.repository,
				},
			}
			got, err := resolveJobRepository(context.Background(), c, job, agent)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("resolveJobRepository error = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveJobRepository: %v", err)
			}
			if got != tt.want {
				t.Fatalf("resolveJobRepository = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProjectErrorReason(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"not attached": {err: errProjectNotAttached, want: kubeadpv1alpha1.ReasonProjectNotAttached},
		"not found":    {err: errProjectNotFound, want: kubeadpv1alpha1.ReasonProjectNotAttached},
		"repository":   {err: errRepositoryRequired, want: kubeadpv1alpha1.ReasonRepositoryRequired},
		"transient":    {err: errors.New("boom"), want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := projectErrorReason(tt.err); got != tt.want {
				t.Fatalf("projectErrorReason = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestProjectOfWorkerRepo(t *testing.T) {
	agent := testProjectAgent("web", "data")
	c := fake.NewClientBuilder().WithScheme(kubeadpTestScheme(t)).WithObjects(
		agent, testProject("web", "api"), testProject("data", "warehouse"),
	).Build()

	for repo, want := range map[string][2]string{
		"api":       {"web", "api"},
		"warehouse": {"data", "warehouse"},
		"own":       {"web", ""},
	} {
		project, repository, err := projectOfWorkerRepo(context.Background(), c, agent, repo)
		if err != nil || project != want[0] || repository != want[1] {
			t.Fatalf("projectOfWorkerRepo(%q) = %q, %q, %v, want %v", repo, project, repository, err, want)
		}
	}

	// An Agent stored before spec.projects was required has no Project to give.
	if project, _, err := projectOfWorkerRepo(context.Background(), c, testProjectAgent(), "api"); err != nil || project != "" {
		t.Fatalf("agent without projects: got %q, %v", project, err)
	}
}

func TestWorkspaceInitScript(t *testing.T) {
	s := workspaceInitScript("/workspace", "exec /tools/kubeadp-agent worker", []string{"data"})
	for _, want := range []string{
		"mkdir -p '/workspace/projects'",
		"git -C '/workspace/projects/data' init -q -b main",
		"commit -q --allow-empty",
		"exec /tools/kubeadp-agent worker",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("init script lacks %q:\n%s", want, s)
		}
	}
	// The legacy compatibility symlink is still handled.
	for _, want := range []string{
		"mv '/workspace/workspace' '/workspace/projects/workspace'",
		"ln -sfn '/workspace/projects/workspace' '/workspace/workspace'",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("init script lacks legacy handling %q:\n%s", want, s)
		}
	}
	if !strings.HasSuffix(s, "exec /tools/kubeadp-agent worker") {
		t.Errorf("the worker command must come last: %s", s)
	}
}

// A pre-existing default repository at the legacy direct path must be moved
// into the projects directory (data preserved) and the legacy path left as a
// compatibility symlink.
func TestWorkspaceInitScriptMovesTheLegacyDefaultRepository(t *testing.T) {
	s := workspaceInitScript("/workspace", "worker", nil)
	// move only when the legacy repo exists and the projects one does not
	if !strings.Contains(s, "if [ -d '/workspace/workspace'/.git ] && [ ! -d '/workspace/projects/workspace' ]; then mv '/workspace/workspace' '/workspace/projects/workspace'; fi") {
		t.Errorf("the legacy default repository must be moved, got:\n%s", s)
	}
	// the symlink is only created when the legacy path is absent AND the
	// target exists (no dangling symlink on a brand new pod)
	if !strings.Contains(s, "if [ ! -L '/workspace/workspace' ] && [ ! -d '/workspace/workspace' ] && [ -d '/workspace/projects/workspace' ]; then ln -sfn '/workspace/projects/workspace' '/workspace/workspace'; fi") {
		t.Errorf("the compatibility symlink guard is wrong:\n%s", s)
	}
	// no empty project was requested, so none is created
	if strings.Contains(s, "projects/data'/.git") {
		t.Errorf("no empty repository should be created without an empty project:\n%s", s)
	}
}

func TestResolveJobGitRefOrder(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	project := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec: kubeadpv1alpha1.ProjectSpec{
			Repos: []kubeadpv1alpha1.ProjectRepo{
				{Name: "api", BaseBranch: "develop", Git: kubeadpv1alpha1.GitContext{Repository: "https://example.com/api.git"}},
				{Name: "ui", Git: kubeadpv1alpha1.GitContext{Repository: "https://example.com/ui.git"}},
			},
		},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(project).Build()

	tests := []struct {
		name       string
		repository string
		gitRef     string
		wantRepo   string
		wantRef    string
	}{
		{
			name:       "job gitRef overrides project baseBranch",
			repository: "api",
			gitRef:     "feature/login",
			wantRepo:   "api",
			wantRef:    "feature/login",
		},
		{
			name:       "project baseBranch used when job gitRef is empty",
			repository: "api",
			gitRef:     "",
			wantRepo:   "api",
			wantRef:    "develop",
		},
		{
			name:       "empty ref uses remote default branch when neither is set",
			repository: "ui",
			gitRef:     "",
			wantRepo:   "ui",
			wantRef:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
				Spec: kubeadpv1alpha1.JobSpec{
					Project:    "web",
					Repository: tt.repository,
					GitRef:     tt.gitRef,
				},
			}
			gotRepo, baseBranch, err := resolveJobRepositoryWithBaseBranch(context.Background(), c, job, agent)
			if err != nil {
				t.Fatalf("resolveJobRepositoryWithBaseBranch: %v", err)
			}
			if gotRepo != tt.wantRepo {
				t.Errorf("repo = %q, want %q", gotRepo, tt.wantRepo)
			}
			if gotRef := resolveJobGitRef(job.Spec.GitRef, baseBranch); gotRef != tt.wantRef {
				t.Errorf("gitRef = %q, want %q", gotRef, tt.wantRef)
			}
		})
	}
}
