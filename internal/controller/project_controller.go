// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"slices"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// ConditionTypeProjectValid reports whether a Project's configuration can be given to Agents.
const ConditionTypeProjectValid = "Valid"

// ProjectReconciler maintains the status of Projects (the attached Agents and the validity of the
// configuration). The configuration itself is injected by the Agent controller.
type ProjectReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=kubeadp.io,resources=projects,verbs=get;list;watch
// +kubebuilder:rbac:groups=kubeadp.io,resources=projects/status,verbs=get;update;patch

// Reconcile updates the status of a Project.
func (r *ProjectReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var project kubeadpv1alpha1.Project
	if err := r.Get(ctx, req.NamespacedName, &project); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var agents kubeadpv1alpha1.AgentList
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
	var secrets []kubeadpv1alpha1.ProjectSecretStatus
	var reason string
	var problem error
	if err := validateProject(&project); err != nil {
		// A configuration that cannot be given to Agents (validateProject) is not reconciled:
		// the ExternalSecrets are left as they were.
		reason, problem = "InvalidConfiguration", err
		secrets = project.Status.Secrets
	} else {
		// A Project that only carries a Git context that a run cannot deliver (GitSecretUnresolved,
		// GitSyncIgnored) still works for the rest of its configuration, so its ExternalSecrets
		// are created, updated and polled as usual.
		var err error
		secrets, err = r.reconcileProjectSecrets(ctx, &project)
		if err != nil {
			return ctrl.Result{}, err
		}
		reason, problem = projectContextsProblem(&project)
	}
	if problem != nil {
		cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, reason, problem.Error()
	}
	before := project.Status.DeepCopy()
	project.Status.ObservedGeneration = project.Generation
	project.Status.Agents = attached
	project.Status.Secrets = secrets
	bank := kubeadp.NormalizeBankName(project.Name)
	if project.Spec.Hindsight != nil && project.Spec.Hindsight.Bank != "" {
		bank = project.Spec.Hindsight.Bank
	}
	project.Status.HindsightBank = bank
	meta.SetStatusCondition(&project.Status.Conditions, cond)
	requeue := ctrl.Result{}
	for _, st := range secrets {
		if !st.Ready {
			requeue.RequeueAfter = 30 * time.Second // ESO status changes are not watched (no build dependency)
		}
	}
	if equalProjectStatus(before, &project.Status) {
		return requeue, nil
	}
	if err := r.Status().Update(ctx, &project); err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	return requeue, nil
}

func equalProjectStatus(a, b *kubeadpv1alpha1.ProjectStatus) bool {
	if a.ObservedGeneration != b.ObservedGeneration || a.HindsightBank != b.HindsightBank || !slices.Equal(a.Agents, b.Agents) || !slices.Equal(a.Secrets, b.Secrets) || len(a.Conditions) != len(b.Conditions) {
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
		For(&kubeadpv1alpha1.Project{}).
		Watches(&kubeadpv1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
			a, ok := obj.(*kubeadpv1alpha1.Agent)
			if !ok {
				return nil
			}
			// Enqueue all Projects in the Agent's namespace so removing a Project from
			// Agent.spec.projects also updates that Project's status.agents list.
			var projects kubeadpv1alpha1.ProjectList
			if err := r.List(ctx, &projects, client.InNamespace(a.Namespace)); err != nil {
				var reqs []reconcile.Request
				for _, p := range agentProjects(a) {
					reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: a.Namespace, Name: p.Name}})
				}
				return reqs
			}
			reqs := make([]reconcile.Request, 0, len(projects.Items))
			for i := range projects.Items {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: a.Namespace, Name: projects.Items[i].Name}})
			}
			return reqs
		}), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Complete(r)
}

// agentProjects returns the Projects of an Agent. Every Agent names at least one
// (spec.projects is required); an object stored before the field existed has none.
func agentProjects(a *kubeadpv1alpha1.Agent) []kubeadpv1alpha1.ProjectReference {
	return a.Spec.Projects
}

func agentHasProject(a *kubeadpv1alpha1.Agent, project string) bool {
	return slices.ContainsFunc(a.Spec.Projects, func(p kubeadpv1alpha1.ProjectReference) bool { return p.Name == project })
}

// validateProject reports a configuration that cannot be given to Agents: a repository name used
// twice (the name is the checkout directory and the worker project name).
func validateProject(p *kubeadpv1alpha1.Project) error {
	if slices.Contains(reservedProjectNames, p.Name) {
		return fmt.Errorf("the name %q is reserved: the workspace has a folder of that name; choose another name", p.Name)
	}
	if p.Spec.Hindsight != nil && p.Spec.Hindsight.Bank != "" {
		if err := kubeadp.ValidateBankName(p.Spec.Hindsight.Bank); err != nil {
			return err
		}
	}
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
	for i, ctxItem := range p.Spec.Contexts {
		if ctxItem.Type == kubeadpv1alpha1.ContextTypeSkill {
			if ctxItem.Skill == nil || ctxItem.Skill.Repository == "" {
				return fmt.Errorf("context #%d (Skill) has no skill.repository", i+1)
			}
		}
	}
	entries := map[string]bool{}
	for _, e := range p.Spec.ExternalSecrets {
		if entries[e.Name] {
			return fmt.Errorf("externalSecret %q is listed twice", e.Name)
		}
		entries[e.Name] = true
		if len(e.Data) == 0 && len(e.DataFrom) == 0 {
			return fmt.Errorf("externalSecret %q needs data or dataFrom", e.Name)
		}
	}
	return nil
}

// projectGitContextProblem reports why a Git context of a Project cannot be delivered to a run
// of an attached Agent. The worker holds the Secret of a Git context only when a repository
// under spec.repos of the Project reads the same host with the same Secret; a sync of a Git
// context is honoured only for repositories under spec.repos, a run fetches the repository of a
// context once when it starts.
func projectGitContextProblem(p *kubeadpv1alpha1.Project, name string, item *kubeadpv1alpha1.ContextItem) (string, error) {
	if item.Type != kubeadpv1alpha1.ContextTypeGit || item.Git == nil {
		return "", nil
	}
	git := item.Git
	if git.SecretRef != nil {
		host := gitHost(git.Repository)
		if host != "" {
			for i := range p.Spec.Repos {
				repo := p.Spec.Repos[i]
				if repo.Git.SecretRef != nil && repo.Git.SecretRef.Name == git.SecretRef.Name && gitHost(repo.Git.Repository) == host {
					return "", nil
				}
			}
			return "GitSecretUnresolved", fmt.Errorf("context %q: no repository under spec.repos reads host %q with Secret %q; add the repository to spec.repos of the Project, or remove the secretRef", name, host, git.SecretRef.Name)
		}
	}
	if git.Sync != nil && git.Sync.Enabled {
		return "GitSyncIgnored", fmt.Errorf("context %q: a sync is honoured only for repositories under spec.repos, a run fetches the repository of a context once when it starts; add the repository to spec.repos of the Project, or remove the sync", name)
	}
	return "", nil
}

// projectContextsProblem reports the first Git context of the Project that cannot be delivered
// to a run.
func projectContextsProblem(p *kubeadpv1alpha1.Project) (string, error) {
	for i := range p.Spec.Contexts {
		name := defaultString(p.Spec.Contexts[i].Name, fmt.Sprintf("context-%d", i+1))
		if reason, err := projectGitContextProblem(p, name, &p.Spec.Contexts[i]); err != nil {
			return reason, err
		}
	}
	return "", nil
}

// projectReposAsContexts returns only a Project's Git repositories as ContextItems
// for repo-sync in the Agent pod. Project contexts, skills, mcpServers,
// instructions, and grants are delivered exclusively to individual runs.
func projectReposAsContexts(p *kubeadpv1alpha1.Project) []kubeadpv1alpha1.ContextItem {
	items := make([]kubeadpv1alpha1.ContextItem, 0, len(p.Spec.Repos))
	for i := range p.Spec.Repos {
		repo := p.Spec.Repos[i]
		git := repo.Git
		items = append(items, kubeadpv1alpha1.ContextItem{
			// Two Projects of an Agent may use the same name.
			Name:        p.Name + "." + repo.Name,
			Description: repo.Description,
			Type:        kubeadpv1alpha1.ContextTypeGit,
			MountPath:   contextMountPath(p.Name, repo.Name),
			Git:         &git,
		})
	}
	return items
}

// projectContexts turns a Project into what an Agent receives: every repository as a Git context
// checked out at ${WORKSPACE_DIR}/<project>/contexts/<name>, then the Project's own contexts.
func projectContexts(p *kubeadpv1alpha1.Project) []kubeadpv1alpha1.ContextItem {
	items := make([]kubeadpv1alpha1.ContextItem, 0, len(p.Spec.Repos)+len(p.Spec.Contexts))
	for i := range p.Spec.Repos {
		repo := p.Spec.Repos[i]
		git := repo.Git
		items = append(items, kubeadpv1alpha1.ContextItem{
			Name:        repo.Name,
			Description: repo.Description,
			Type:        kubeadpv1alpha1.ContextTypeGit,
			MountPath:   contextMountPath(p.Name, repo.Name),
			Git:         &git,
		})
	}
	for _, item := range p.Spec.Contexts {
		if item.Type == kubeadpv1alpha1.ContextTypeSkill {
			continue
		}
		items = append(items, item)
	}
	return items
}

// projectSkills collects both Skill-typed ContextItems and legacy spec.skills from a Project.
func projectSkills(p *kubeadpv1alpha1.Project) []kubeadpv1alpha1.SkillSource {
	skills := make([]kubeadpv1alpha1.SkillSource, 0, len(p.Spec.Skills))
	for i, item := range p.Spec.Contexts {
		if item.Type != kubeadpv1alpha1.ContextTypeSkill || item.Skill == nil {
			continue
		}
		name := item.Name
		if name == "" {
			name = fmt.Sprintf("skill-%d", i+1)
		}
		skills = append(skills, kubeadpv1alpha1.SkillSource{
			Name: name,
			Git:  item.Skill.DeepCopy(),
		})
	}
	return append(skills, p.Spec.Skills...)
}

// applyProjects prepends the configuration of the Agent's Projects to cfg (the Agent's own
// contexts, skills and plugins keep the last word). A missing Project or an invalid one is an
// error: the Agent is not rendered half configured. It also records the Projects without
// repositories (cfg.emptyProjects), which the server Pod renders as empty repositories.
func applyProjects(ctx context.Context, c client.Reader, agent *kubeadpv1alpha1.Agent, cfg *agentConfig) error {
	var contexts []kubeadpv1alpha1.ContextItem
	var plugins []kubeadpv1alpha1.PluginSpec
	loaded := make(map[string]*kubeadpv1alpha1.Project, len(agentProjects(agent)))
	for _, ref := range agentProjects(agent) {
		var p kubeadpv1alpha1.Project
		if err := c.Get(ctx, types.NamespacedName{Namespace: agent.Namespace, Name: ref.Name}, &p); err != nil {
			if apierrors.IsNotFound(err) {
				return fmt.Errorf("project %q not found", ref.Name)
			}
			return err
		}
		if err := validateProject(&p); err != nil {
			return fmt.Errorf("project %q: %w", ref.Name, err)
		}
		loaded[ref.Name] = &p
		// Only repositories (for repo-sync) and plugins belong in the shared
		// Agent pod. Contexts, skills, mcpServers, instructions, and grants go
		// exclusively to each run.
		contexts = append(contexts, projectReposAsContexts(&p)...)
		plugins = append(plugins, p.Spec.Plugins...)
		if p.Spec.Hindsight != nil {
			if cfg.worker == nil {
				cfg.worker = &kubeadpv1alpha1.WorkerConfig{}
			}
			cfg.worker.Hindsight = ApplyProjectHindsightDefaults(cfg.worker.Hindsight, p.Spec.Hindsight)
		}
	}

	// Projects without repositories run as their own repository; the server Pod
	// creates one empty repository per such Project.
	var projects, emptyProjects []string
	for _, ref := range agentProjects(agent) {
		projects = append(projects, ref.Name)
		if len(loaded[ref.Name].Spec.Repos) == 0 {
			emptyProjects = append(emptyProjects, ref.Name)
		}
	}
	cfg.projects = projects
	cfg.emptyProjects = emptyProjects
	cfg.projectBanks = projectBankMap(agentProjects(agent), loaded)

	cfg.contexts = append(contexts, cfg.contexts...)
	cfg.plugins = append(plugins, cfg.plugins...)
	return nil
}
