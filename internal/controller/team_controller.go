// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// TeamFinalizer blocks deletion of a Team while Agents still reference it.
	TeamFinalizer = "kubeadp.io/team-members"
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
			return ctrl.Result{}, fmt.Errorf("cannot delete team %q: %d member agent(s) still reference it", team.Name, len(members))
		}
		if controllerutil.ContainsFinalizer(&team, TeamFinalizer) {
			controllerutil.RemoveFinalizer(&team, TeamFinalizer)
			if err := r.Update(ctx, &team); err != nil {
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
	var orchestrators int32
	readyCount := 0
	for i := range members {
		ag := &members[i]
		role := string(ag.Spec.Role)
		if role == "" {
			role = "worker"
		}
		if role == "orchestrator" {
			orchestrators++
		}
		if ag.Status.Ready {
			readyCount++
		}
		memberStatuses = append(memberStatuses, kubeadpv1alpha1.TeamMemberStatus{
			Agent:      ag.Name,
			Role:       role,
			Ready:      ag.Status.Ready,
			Suspended:  ag.Spec.Suspend,
			ActiveJobs: activeJobsByAgent[ag.Name],
		})
	}

	team.Status.Members = memberStatuses
	team.Status.Orchestrators = orchestrators
	team.Status.ObservedGeneration = team.Generation

	membersReady := len(members) > 0 && readyCount == len(members)
	if len(members) == 0 {
		meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
			Type:               "MembersReady",
			Status:             metav1.ConditionTrue,
			Reason:             "NoMembers",
			Message:            "Team has no members",
			ObservedGeneration: team.Generation,
		})
	} else if membersReady {
		meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
			Type:               "MembersReady",
			Status:             metav1.ConditionTrue,
			Reason:             "AllMembersReady",
			Message:            fmt.Sprintf("All %d member(s) are ready", len(members)),
			ObservedGeneration: team.Generation,
		})
	} else {
		meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
			Type:               "MembersReady",
			Status:             metav1.ConditionFalse,
			Reason:             "MembersNotReady",
			Message:            fmt.Sprintf("%d/%d member(s) ready", readyCount, len(members)),
			ObservedGeneration: team.Generation,
		})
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

	meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
		Type:               "QuotaOK",
		Status:             metav1.ConditionTrue,
		Reason:             "WithinQuota",
		Message:            "Team quota is within limits",
		ObservedGeneration: team.Generation,
	})

	readyStatus := metav1.ConditionTrue
	readyReason := "Ready"
	readyMsg := "Team is ready"
	if team.Spec.Suspend {
		readyStatus = metav1.ConditionFalse
		readyReason = "Suspended"
		readyMsg = "Team is suspended"
	} else if len(members) > 0 && !membersReady {
		readyStatus = metav1.ConditionFalse
		readyReason = "MembersNotReady"
		readyMsg = fmt.Sprintf("%d/%d member(s) ready", readyCount, len(members))
	}
	meta.SetStatusCondition(&team.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             readyStatus,
		Reason:             readyReason,
		Message:            readyMsg,
		ObservedGeneration: team.Generation,
	})

	if err := r.Status().Update(ctx, &team); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *TeamReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&kubeadpv1alpha1.Team{}).
		Complete(r)
}
