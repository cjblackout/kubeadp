// Copyright Contributors to the KubeOpenCode project

package controller

import (
	"context"
	"fmt"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

// ConditionTypeProjectValid reports whether a Project's configuration can be given to Agents.
const ConditionTypeProjectValid = "Valid"

// ProjectReconciler maintains the status of Projects (the attached Agents and the validity of the
// configuration). The configuration itself is injected by the Agent controller.
type ProjectReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=kubeopencode.io,resources=projects,verbs=get;list;watch
// +kubebuilder:rbac:groups=kubeopencode.io,resources=projects/status,verbs=get;update;patch

// Reconcile updates the status of a Project.
func (r *ProjectReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var project kubeopenv1alpha1.Project
	if err := r.Get(ctx, req.NamespacedName, &project); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var agents kubeopenv1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(project.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	attached := []string{}
	for i := range agents.Items {
		if agentHasProject(&agents.Items[i], project.Name) {
			attached = append(attached, agents.Items[i].Name)
		}
	}
	slices.Sort(attached)

	cond := metav1.Condition{Type: ConditionTypeProjectValid, Status: metav1.ConditionTrue, Reason: "Valid", Message: "Configuration is valid", ObservedGeneration: project.Generation}
	if err := validateProject(&project); err != nil {
		cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, "InvalidConfiguration", err.Error()
	}
	before := project.Status.DeepCopy()
	project.Status.ObservedGeneration = project.Generation
	project.Status.Agents = attached
	meta.SetStatusCondition(&project.Status.Conditions, cond)
	if equalProjectStatus(before, &project.Status) {
		return ctrl.Result{}, nil
	}
	if err := r.Status().Update(ctx, &project); err != nil && !apierrors.IsConflict(err) {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func equalProjectStatus(a, b *kubeopenv1alpha1.ProjectStatus) bool {
	if a.ObservedGeneration != b.ObservedGeneration || !slices.Equal(a.Agents, b.Agents) || len(a.Conditions) != len(b.Conditions) {
		return false
	}
	for i := range a.Conditions {
		if a.Conditions[i].Type != b.Conditions[i].Type || a.Conditions[i].Status != b.Conditions[i].Status ||
			a.Conditions[i].Reason != b.Conditions[i].Reason || a.Conditions[i].Message != b.Conditions[i].Message ||
			a.Conditions[i].ObservedGeneration != b.Conditions[i].ObservedGeneration {
			return false
		}
	}
	return true
}

// SetupWithManager registers the controller; an Agent change re-evaluates the Projects it names.
func (r *ProjectReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&kubeopenv1alpha1.Project{}).
		Watches(&kubeopenv1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
			a, ok := obj.(*kubeopenv1alpha1.Agent)
			if !ok {
				return nil
			}
			var reqs []reconcile.Request
			for _, p := range a.Spec.Projects {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: a.Namespace, Name: p.Name}})
			}
			return reqs
		})).
		Complete(r)
}

func agentHasProject(a *kubeopenv1alpha1.Agent, project string) bool {
	return slices.ContainsFunc(a.Spec.Projects, func(p kubeopenv1alpha1.ProjectReference) bool { return p.Name == project })
}

// validateProject reports a configuration that cannot be given to Agents: a repository name used
// twice (the name is the checkout directory and the worker project name).
func validateProject(p *kubeopenv1alpha1.Project) error {
	seen := map[string]bool{}
	for _, repo := range p.Spec.Repos {
		if seen[repo.Name] {
			return fmt.Errorf("repository %q is listed twice", repo.Name)
		}
		seen[repo.Name] = true
		if repo.Git.Repository == "" {
			return fmt.Errorf("repository %q has no git.repository", repo.Name)
		}
	}
	return nil
}

// projectContexts turns a Project into what an Agent receives: every repository as a Git context
// checked out at ${WORKSPACE_DIR}/<name>, then the Project's own contexts. A repository's
// directory is its name, which is also the worker project name Jobs use.
func projectContexts(p *kubeopenv1alpha1.Project) []kubeopenv1alpha1.ContextItem {
	items := make([]kubeopenv1alpha1.ContextItem, 0, len(p.Spec.Repos)+len(p.Spec.Contexts))
	for i := range p.Spec.Repos {
		repo := p.Spec.Repos[i]
		git := repo.Git
		items = append(items, kubeopenv1alpha1.ContextItem{
			Name:        repo.Name,
			Description: repo.Description,
			Type:        kubeopenv1alpha1.ContextTypeGit,
			MountPath:   repo.Name,
			Git:         &git,
		})
	}
	return append(items, p.Spec.Contexts...)
}

// applyProjects prepends the configuration of the Agent's Projects to cfg (the Agent's own
// contexts, skills and plugins keep the last word). A missing Project or an invalid one is an
// error: the Agent is not rendered half configured.
func applyProjects(ctx context.Context, c client.Reader, agent *kubeopenv1alpha1.Agent, cfg *agentConfig) error {
	var contexts []kubeopenv1alpha1.ContextItem
	var skills []kubeopenv1alpha1.SkillSource
	var plugins []kubeopenv1alpha1.PluginSpec
	for _, ref := range agent.Spec.Projects {
		var p kubeopenv1alpha1.Project
		if err := c.Get(ctx, types.NamespacedName{Namespace: agent.Namespace, Name: ref.Name}, &p); err != nil {
			if apierrors.IsNotFound(err) {
				return fmt.Errorf("project %q not found", ref.Name)
			}
			return err
		}
		if err := validateProject(&p); err != nil {
			return fmt.Errorf("project %q: %w", ref.Name, err)
		}
		contexts = append(contexts, projectContexts(&p)...)
		skills = append(skills, p.Spec.Skills...)
		plugins = append(plugins, p.Spec.Plugins...)
	}
	cfg.contexts = append(contexts, cfg.contexts...)
	cfg.skills = append(skills, cfg.skills...)
	cfg.plugins = append(plugins, cfg.plugins...)
	return nil
}
