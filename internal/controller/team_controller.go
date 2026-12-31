// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/teams"
)

const (
	// TeamFinalizer blocks deletion of a Team while Agents still reference it.
	TeamFinalizer = "kubeadp.io/team-members"

	// teamDeletionRequeueAfter is how often a Team being deleted is re-checked
	// while member Agents still reference it.
	teamDeletionRequeueAfter = 30 * time.Second
)

// TeamReconciler reconciles a Team object.
type TeamReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// Reconcile reconciles Team membership, status, conditions, and deletion guard.
func (r *TeamReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var team kubeadpv1alpha1.Team
	if err := r.Get(ctx, req.NamespacedName, &team); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	var agentList kubeadpv1alpha1.AgentList
	if err := r.List(ctx, &agentList, client.InNamespace(team.Namespace)); err != nil {
		return ctrl.Result{}, err
	}

	var members []kubeadpv1alpha1.Agent
	for i := range agentList.Items {
		ag := &agentList.Items[i]
		if ag.Spec.TeamRef != nil && ag.Spec.TeamRef.Name == team.Name {
			members = append(members, *ag)
		}
	}

	// Deletion guard: block deletion while members exist.
	if !team.DeletionTimestamp.IsZero() {
		if len(members) > 0 {
			logger.Info("Team deletion blocked while members exist", "team", team.Name, "members", len(members))
			meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
				Type:               "Ready",
				Status:             metav1.ConditionFalse,
				Reason:             "MembersExist",
				Message:            fmt.Sprintf("Team still has %d member agent(s); move or delete them first", len(members)),
				ObservedGeneration: team.Generation,
			})
			_ = r.Status().Update(ctx, &team)
			return ctrl.Result{RequeueAfter: teamDeletionRequeueAfter}, nil
		}
		if controllerutil.ContainsFinalizer(&team, TeamFinalizer) {
			controllerutil.RemoveFinalizer(&team, TeamFinalizer)
			if err := r.Update(ctx, &team); err != nil {
				if isWriteConflict(err) {
					return ctrl.Result{Requeue: true}, nil
				}
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	if !controllerutil.ContainsFinalizer(&team, TeamFinalizer) {
		controllerutil.AddFinalizer(&team, TeamFinalizer)
		if err := r.Update(ctx, &team); err != nil {
			return ctrl.Result{}, err
		}
	}

	sort.Slice(members, func(i, j int) bool {
		return members[i].Name < members[j].Name
	})

	var jobList kubeadpv1alpha1.JobList
	activeJobsByAgent := make(map[string]int32)
	if err := r.List(ctx, &jobList, client.InNamespace(team.Namespace)); err == nil {
		for i := range jobList.Items {
			j := &jobList.Items[i]
			if j.Spec.AgentRef != nil && (j.Status.Phase == "Running" || j.Status.Phase == "Queued" || j.Status.Phase == "Pending") {
				activeJobsByAgent[j.Spec.AgentRef.Name]++
			}
		}
	}

	memberStatuses := make([]kubeadpv1alpha1.TeamMemberStatus, 0, len(members))
	var jobAgents, sessionAgents int32
	readyCount, suspendedCount := 0, 0
	for i := range members {
		ag := &members[i]
		hosts := ag.EffectiveHosts()
		if kubeadpv1alpha1.HostsContains(hosts, kubeadpv1alpha1.AgentHostJobs) {
			jobAgents++
		}
		if kubeadpv1alpha1.HostsContains(hosts, kubeadpv1alpha1.AgentHostSessions) {
			sessionAgents++
		}
		// A suspended member is off on purpose: it does not count for readiness.
		if teams.IsSuspended(ag) {
			suspendedCount++
		} else if ag.Status.Ready {
			readyCount++
		}
		memberStatuses = append(memberStatuses, kubeadpv1alpha1.TeamMemberStatus{
			Agent:      ag.Name,
			Hosts:      hosts,
			Ready:      ag.Status.Ready,
			Suspended:  teams.IsSuspended(ag),
			ActiveJobs: activeJobsByAgent[ag.Name],
		})
	}

	team.Status.Members = memberStatuses
	team.Status.JobAgents = jobAgents
	team.Status.SessionAgents = sessionAgents
	team.Status.ObservedGeneration = team.Generation

	activeCount := len(members) - suspendedCount
	membersReady := activeCount > 0 && readyCount == activeCount
	notReadyReason := "MembersNotReady"
	notReadyMsg := fmt.Sprintf("%d/%d active member(s) ready, %d suspended", readyCount, activeCount, suspendedCount)
	if len(members) > 0 && activeCount == 0 {
		notReadyReason = teams.ReasonAllMembersSuspended
		notReadyMsg = "All team members are suspended"
	}
	if len(members) == 0 {
		meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
			Type:               "Valid",
			Status:             metav1.ConditionFalse,
			Reason:             TeamReasonNoAgents,
			Message:            "No agents reference this team",
			ObservedGeneration: team.Generation,
		})
		meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
			Type:               "MembersReady",
			Status:             metav1.ConditionFalse,
			Reason:             TeamReasonNoAgents,
			Message:            "No agents reference this team",
			ObservedGeneration: team.Generation,
		})
	} else {
		meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
			Type:               "Valid",
			Status:             metav1.ConditionTrue,
			Reason:             TeamReasonValid,
			Message:            fmt.Sprintf("Team %q has %d session host(s) and %d job host(s)", team.Name, sessionAgents, jobAgents),
			ObservedGeneration: team.Generation,
		})
		if membersReady {
			meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
				Type:               "MembersReady",
				Status:             metav1.ConditionTrue,
				Reason:             "AllMembersReady",
				Message:            fmt.Sprintf("%d/%d active member(s) ready, %d suspended", readyCount, activeCount, suspendedCount),
				ObservedGeneration: team.Generation,
			})
		} else {
			meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
				Type:               "MembersReady",
				Status:             metav1.ConditionFalse,
				Reason:             notReadyReason,
				Message:            notReadyMsg,
				ObservedGeneration: team.Generation,
			})
		}
	}

	a2aEnabled := team.Spec.A2A == nil || team.Spec.A2A.Enabled == nil || *team.Spec.A2A.Enabled
	if a2aEnabled {
		meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
			Type:               "A2AReady",
			Status:             metav1.ConditionTrue,
			Reason:             "Enabled",
			Message:            "A2A mesh is enabled for Team",
			ObservedGeneration: team.Generation,
		})
	} else {
		meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
			Type:               "A2AReady",
			Status:             metav1.ConditionFalse,
			Reason:             "Disabled",
			Message:            "A2A mesh is disabled for Team",
			ObservedGeneration: team.Generation,
		})
	}

	readyStatus := metav1.ConditionTrue
	readyReason := "Ready"
	readyMsg := "Team is ready"
	if len(members) == 0 {
		readyStatus = metav1.ConditionFalse
		readyReason = TeamReasonNoAgents
		readyMsg = "No agents reference this team"
	} else if !membersReady {
		readyStatus = metav1.ConditionFalse
		readyReason = notReadyReason
		readyMsg = notReadyMsg
	}
	meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             readyStatus,
		Reason:             readyReason,
		Message:            readyMsg,
		ObservedGeneration: team.Generation,
	})

	if err := r.reconcileTeamA2APolicy(ctx, &team); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.Status().Update(ctx, &team); err != nil {
		if isWriteConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

// reconcileTeamA2APolicy ensures the operator-managed A2APolicy for this Team
// exists, matches the Team's spec, and is owned by the Team.
func (r *TeamReconciler) reconcileTeamA2APolicy(ctx context.Context, team *kubeadpv1alpha1.Team) error {
	rules := []kubeadpv1alpha1.A2APolicyRule{
		{
			Name:   "team-sessions-jobs-start",
			Effect: kubeadpv1alpha1.A2APolicyEffectAllow,
			From: &kubeadpv1alpha1.A2APrincipalSelector{
				Team:          team.Name,
				PrincipalKind: "session",
			},
			To: &kubeadpv1alpha1.A2APrincipalSelector{
				Team: team.Name,
				Role: string(kubeadpv1alpha1.AgentHostJobs),
			},
			Actions: []kubeadpv1alpha1.A2APolicyAction{
				"jobs:start",
			},
		},
	}
	a2aEnabled := team.Spec.A2A == nil || team.Spec.A2A.Enabled == nil || *team.Spec.A2A.Enabled
	if a2aEnabled {
		rules = append(rules, kubeadpv1alpha1.A2APolicyRule{
			Name:   "team-mesh",
			Effect: kubeadpv1alpha1.A2APolicyEffectAllow,
			From:   &kubeadpv1alpha1.A2APrincipalSelector{Team: team.Name},
			To:     &kubeadpv1alpha1.A2APrincipalSelector{Team: team.Name},
			Actions: []kubeadpv1alpha1.A2APolicyAction{
				"send",
				"reply",
				"read-task",
				"list",
			},
		})
	}

	desired := &kubeadpv1alpha1.A2APolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "team-" + team.Name,
			Namespace: team.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, desired, func() error {
		if desired.Labels == nil {
			desired.Labels = make(map[string]string)
		}
		desired.Labels["kubeadp.io/managed"] = "true"
		desired.Labels["kubeadp.io/team"] = team.Name
		desired.Spec.Rules = rules
		return controllerutil.SetControllerReference(team, desired, r.Scheme)
	})
	return err
}

// agentToTeamRequests maps an Agent event to a reconcile request for its referenced Team.
func agentToTeamRequests(_ context.Context, obj client.Object) []reconcile.Request {
	ag, ok := obj.(*kubeadpv1alpha1.Agent)
	if !ok || ag.Spec.TeamRef == nil || ag.Spec.TeamRef.Name == "" {
		return nil
	}
	return []reconcile.Request{{
		NamespacedName: types.NamespacedName{
			Namespace: ag.Namespace,
			Name:      ag.Spec.TeamRef.Name,
		},
	}}
}

// teamAgentChangedPredicate passes the Agent events the Team reconciler
// actually reads, and nothing else. The Team derives the members from Spec
// fields (the team reference and the hosts in use, both covered by a
// generation change) but it also reads Status.Ready to know whether a member
// is up, so a Ready flip must re-enqueue the Team even though it does not
// touch the generation. Create and delete always pass.
func teamAgentChangedPredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(event.CreateEvent) bool { return true },
		DeleteFunc:  func(event.DeleteEvent) bool { return true },
		GenericFunc: func(event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectOld == nil || e.ObjectNew == nil {
				return false
			}
			oldAgent, oldOK := e.ObjectOld.(*kubeadpv1alpha1.Agent)
			newAgent, newOK := e.ObjectNew.(*kubeadpv1alpha1.Agent)
			if !oldOK || !newOK {
				return false
			}
			if oldAgent.GetGeneration() != newAgent.GetGeneration() {
				return true
			}
			// The hosts in use can come from the template, without a change of
			// the Agent's own spec.
			return oldAgent.Status.Ready != newAgent.Status.Ready ||
				!slices.Equal(oldAgent.EffectiveHosts(), newAgent.EffectiveHosts())
		},
	}
}

// findTeamForJob maps a Job to the Team of its Agent: the Team status counts
// the active jobs of every member.
func (r *TeamReconciler) findTeamForJob(ctx context.Context, obj client.Object) []reconcile.Request {
	job, ok := obj.(*kubeadpv1alpha1.Job)
	if !ok || job.Spec.AgentRef == nil {
		return nil
	}
	var agent kubeadpv1alpha1.Agent
	if err := r.Get(ctx, types.NamespacedName{Namespace: job.Namespace, Name: job.Spec.AgentRef.Name}, &agent); err != nil {
		return nil
	}
	return agentToTeamRequests(ctx, &agent)
}

// SetupWithManager sets up the controller with the Manager.
func (r *TeamReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&kubeadpv1alpha1.Team{}).
		Owns(&kubeadpv1alpha1.A2APolicy{}).
		Watches(&kubeadpv1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(agentToTeamRequests), builder.WithPredicates(teamAgentChangedPredicate())).
		Watches(&kubeadpv1alpha1.Job{}, handler.EnqueueRequestsFromMapFunc(r.findTeamForJob), builder.WithPredicates(agentJobChangedPredicate())).
		Complete(r)
}
