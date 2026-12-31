// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
	"github.com/cjblackout/kubeadp/internal/teams"
)

type TeamHandler struct {
	ObjectHandler[kubeadpv1alpha1.Team, kubeadpv1alpha1.TeamList, *kubeadpv1alpha1.Team]
}

func NewTeamHandler(c client.Client) *TeamHandler {
	return &TeamHandler{newObj(c, KindSpec[kubeadpv1alpha1.Team, kubeadpv1alpha1.TeamList, *kubeadpv1alpha1.Team]{
		Kind: "Team", NameParam: "group", ToResp: func(t *kubeadpv1alpha1.Team, _ bool) any { return t },
		DecodeCreate: func(w http.ResponseWriter, r *http.Request, ns string) (*kubeadpv1alpha1.Team, bool) {
			var req struct {
				Name        string                       `json:"name"`
				DisplayName string                       `json:"displayName,omitempty"`
				Description string                       `json:"description,omitempty"`
				A2A         *kubeadpv1alpha1.TeamA2ASpec `json:"a2a,omitempty"`
			}
			if !decodeJSON(w, r, &req, "invalid_request") || !requireName(w, req.Name, "invalid_request") {
				return nil, false
			}
			return &kubeadpv1alpha1.Team{
				ObjectMeta: metav1.ObjectMeta{Name: req.Name, Namespace: ns},
				Spec:       kubeadpv1alpha1.TeamSpec{DisplayName: req.DisplayName, Description: req.Description, A2A: req.A2A},
			}, true
		},
		DecodeUpdate: func(w http.ResponseWriter, r *http.Request, team *kubeadpv1alpha1.Team) (func(), bool) {
			var req kubeadpv1alpha1.TeamSpec
			if !decodeJSON(w, r, &req, "invalid_request") {
				return nil, false
			}
			return func() { team.Spec = req }, true
		},
		BeforeDelete: func(ctx context.Context, k8s client.Client, w http.ResponseWriter, ns, name string) bool {
			members, ok := referencingAgents(ctx, k8s, w, ns, "Failed to check team members", func(ag *kubeadpv1alpha1.Agent) bool {
				return ag.Spec.TeamRef != nil && ag.Spec.TeamRef.Name == name
			})
			if !ok {
				return false
			}
			if len(members) > 0 {
				writeError(w, http.StatusConflict, "team_has_members", fmt.Sprintf("Cannot delete team %q: %d member agent(s) still belong to it (%v)", name, len(members), members))
				return false
			}
			return true
		},
	})}
}

func (h *TeamHandler) List(w http.ResponseWriter, r *http.Request) {
	ns, ctx, k8s := chi.URLParam(r, "namespace"), r.Context(), h.getClient(r.Context())
	teamList, err := teams.LoadAll(ctx, k8s, ns)
	if err != nil {
		writeK8sError(w, "Failed to list teams", err)
		return
	}
	var crs kubeadpv1alpha1.TeamList
	if err := k8s.List(ctx, &crs, client.InNamespace(ns)); err != nil {
		writeK8sError(w, "Failed to list teams", err)
		return
	}
	byName := make(map[string]*kubeadpv1alpha1.Team, len(crs.Items))
	for i := range crs.Items {
		byName[crs.Items[i].Name] = &crs.Items[i]
	}
	seen, out := make(map[string]bool, len(teamList)), make([]types.TeamResponse, 0, len(teamList)+len(byName))
	for _, t := range teamList {
		tr := toTeamResponse(t)
		tr.Namespace = ns
		if cr, ok := byName[t.Group]; ok {
			applyTeamCR(&tr, cr)
		}
		seen[t.Group] = true
		out = append(out, tr)
	}
	for i := range crs.Items {
		if !seen[crs.Items[i].Name] {
			out = append(out, teamCRToResponse(&crs.Items[i]))
		}
	}
	writeJSON(w, http.StatusOK, types.TeamListResponse{Teams: out, Total: len(out)})
}

func (h *TeamHandler) Get(w http.ResponseWriter, r *http.Request) {
	ns, group, key := h.key(r)
	ctx, k8s := r.Context(), h.getClient(r.Context())
	var cr kubeadpv1alpha1.Team
	crFound := k8s.Get(ctx, key, &cr) == nil
	team, err := teams.Load(ctx, k8s, ns, group)
	if err != nil {
		if apierrors.IsNotFound(err) {
			if crFound {
				writeJSON(w, http.StatusOK, teamCRToResponse(&cr))
				return
			}
			writeError(w, http.StatusNotFound, "Team not found", "")
			return
		}
		writeK8sError(w, "Failed to get team", err)
		return
	}
	tr := toTeamResponse(team)
	if crFound {
		applyTeamCR(&tr, &cr)
	}
	writeJSON(w, http.StatusOK, tr)
}

func (h *TeamHandler) MoveMember(w http.ResponseWriter, r *http.Request) {
	ns, agentName := chi.URLParam(r, "namespace"), chi.URLParam(r, "agent")
	var req struct {
		TargetTeam string `json:"targetTeam"`
	}
	if !decodeJSON(w, r, &req, "invalid_request") || req.TargetTeam == "" {
		if req.TargetTeam == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "targetTeam is required")
		}
		return
	}
	ctx, k8s := r.Context(), h.getClient(r.Context())
	var target kubeadpv1alpha1.Team
	if err := k8s.Get(ctx, client.ObjectKey{Namespace: ns, Name: req.TargetTeam}, &target); err != nil {
		writeK8sError(w, "Target team not found", err)
		return
	}
	var agent kubeadpv1alpha1.Agent
	if err := k8s.Get(ctx, client.ObjectKey{Namespace: ns, Name: agentName}, &agent); err != nil {
		writeK8sError(w, "Failed to get Agent", err)
		return
	}
	if err := updateField(ctx, k8s, &agent, func() { agent.Spec.TeamRef = &kubeadpv1alpha1.TeamReference{Name: req.TargetTeam} }); err != nil {
		writeK8sError(w, "Failed to move agent to target team", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"agent": agentName, "team": req.TargetTeam})
}

func applyTeamCR(tr *types.TeamResponse, cr *kubeadpv1alpha1.Team) {
	tr.Namespace, tr.DisplayName, tr.Description, tr.Spec = cr.Namespace, cr.Spec.DisplayName, cr.Spec.Description, cr.Spec.DeepCopy()
	if !cr.CreationTimestamp.IsZero() {
		t := cr.CreationTimestamp.Time
		tr.CreatedAt = &t
	}
}

func teamCRToResponse(cr *kubeadpv1alpha1.Team) types.TeamResponse {
	conds := make([]types.Condition, 0, len(cr.Status.Conditions))
	for _, c := range cr.Status.Conditions {
		conds = append(conds, types.Condition{Type: c.Type, Status: string(c.Status), Reason: c.Reason, Message: c.Message})
	}
	if len(conds) == 0 {
		conds = []types.Condition{{Type: "TeamValid", Status: "True", Reason: "EmptyTeam"}}
	}
	tr := types.TeamResponse{Group: cr.Name, Valid: true, Members: []types.TeamMemberResponse{}, Conditions: conds}
	applyTeamCR(&tr, cr)
	return tr
}

func toTeamResponse(t *teams.Team) types.TeamResponse {
	members := make([]types.TeamMemberResponse, 0, len(t.Members))
	for _, m := range t.Members {
		mr := types.TeamMemberResponse{Name: m.Name, Hosts: m.Hosts, Engine: m.Engine, EngineSource: m.EngineSource, Ready: m.Ready, Suspended: m.Suspended, ActiveJobs: m.ActiveJobs}
		for _, s := range m.Sessions {
			sr := types.TeamSessionResponse{Name: s.Name, DisplayName: s.DisplayName, Phase: s.Phase, Engine: s.Engine, Restarts: s.Restart}
			for _, j := range s.Jobs {
				sr.Jobs = append(sr.Jobs, types.TeamJobResponse{Name: j.Name, DisplayName: j.DisplayName, State: j.State})
			}
			mr.Sessions = append(mr.Sessions, sr)
		}
		members = append(members, mr)
	}
	conds := make([]types.Condition, 0, len(t.Conditions))
	for _, c := range t.Conditions {
		conds = append(conds, types.Condition{Type: c.Type, Status: c.Status, Reason: c.Reason, Message: c.Message})
	}
	return types.TeamResponse{Group: t.Group, Valid: t.Valid, Members: members, Jobs: types.TeamJobCountsResponse{Running: t.Jobs.Running, Queued: t.Jobs.Queued}, Conditions: conds}
}
