// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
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

// TeamHandler handles team-related HTTP requests. Teams are computed on the
// fly from the Agents, AgentSessions and Jobs of a namespace; no dedicated
// CRD exists.
type TeamHandler struct {
	defaultClient client.Client
}

// NewTeamHandler creates a new TeamHandler
func NewTeamHandler(c client.Client) *TeamHandler {
	return &TeamHandler{defaultClient: c}
}

func (h *TeamHandler) getClient(r *http.Request) client.Client {
	return clientFromContext(r.Context(), h.defaultClient)
}

// List returns all teams in a namespace
func (h *TeamHandler) List(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	teamList, err := teams.LoadAll(ctx, k8sClient, namespace)
	if err != nil {
		writeK8sError(w, "Failed to list teams", err)
		return
	}

	crByName := make(map[string]*kubeadpv1alpha1.Team)
	var teamCRs kubeadpv1alpha1.TeamList
	if err := k8sClient.List(ctx, &teamCRs, client.InNamespace(namespace)); err != nil {
		writeK8sError(w, "Failed to list teams", err)
		return
	}
	for i := range teamCRs.Items {
		crByName[teamCRs.Items[i].Name] = &teamCRs.Items[i]
	}

	seen := make(map[string]bool, len(teamList))
	response := types.TeamListResponse{
		Teams: make([]types.TeamResponse, 0, len(teamList)+len(crByName)),
	}
	for _, t := range teamList {
		tr := toTeamResponse(t)
		tr.Namespace = namespace
		if cr, ok := crByName[t.Group]; ok {
			applyTeamCR(&tr, cr)
		}
		seen[t.Group] = true
		response.Teams = append(response.Teams, tr)
	}
	for i := range teamCRs.Items {
		cr := &teamCRs.Items[i]
		if seen[cr.Name] {
			continue
		}
		response.Teams = append(response.Teams, teamCRToResponse(cr))
	}
	response.Total = len(response.Teams)
	writeJSON(w, http.StatusOK, response)
}

// Get returns one team of a namespace
func (h *TeamHandler) Get(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	group := chi.URLParam(r, "group")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	var cr kubeadpv1alpha1.Team
	crFound := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: group}, &cr) == nil

	team, err := teams.Load(ctx, k8sClient, namespace, group)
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

func applyTeamCR(tr *types.TeamResponse, cr *kubeadpv1alpha1.Team) {
	tr.Namespace = cr.Namespace
	tr.DisplayName = cr.Spec.DisplayName
	tr.Description = cr.Spec.Description
	tr.Suspend = cr.Spec.Suspend
	tr.Spec = cr.Spec.DeepCopy()
	if !cr.CreationTimestamp.IsZero() {
		t := cr.CreationTimestamp.Time
		tr.CreatedAt = &t
	}
}

func teamCRToResponse(cr *kubeadpv1alpha1.Team) types.TeamResponse {
	conditions := make([]types.Condition, 0, len(cr.Status.Conditions))
	for _, c := range cr.Status.Conditions {
		conditions = append(conditions, types.Condition{
			Type:    c.Type,
			Status:  string(c.Status),
			Reason:  c.Reason,
			Message: c.Message,
		})
	}
	if len(conditions) == 0 {
		conditions = []types.Condition{{Type: "TeamValid", Status: "True", Reason: "EmptyTeam"}}
	}
	tr := types.TeamResponse{
		Group:      cr.Name,
		SecretName: "kubeadp-group-" + cr.Name,
		Valid:      true,
		Members:    []types.TeamMemberResponse{},
		Conditions: conditions,
	}
	applyTeamCR(&tr, cr)
	return tr
}

func toTeamResponse(t *teams.Team) types.TeamResponse {
	members := make([]types.TeamMemberResponse, 0, len(t.Members))
	for _, m := range t.Members {
		mr := types.TeamMemberResponse{
			Name:         m.Name,
			Role:         m.Role,
			Engine:       m.Engine,
			EngineSource: m.EngineSource,
			Ready:        m.Ready,
			Suspended:    m.Suspended,
			ActiveJobs:   m.ActiveJobs,
		}
		if len(m.Sessions) > 0 {
			sessions := make([]types.TeamSessionResponse, 0, len(m.Sessions))
			for _, s := range m.Sessions {
				sr := types.TeamSessionResponse{
					Name:     s.Name,
					Phase:    s.Phase,
					Engine:   s.Engine,
					Restarts: s.Restart,
				}
				if len(s.Jobs) > 0 {
					jobs := make([]types.TeamJobResponse, 0, len(s.Jobs))
					for _, j := range s.Jobs {
						jobs = append(jobs, types.TeamJobResponse{Name: j.Name, State: j.State})
					}
					sr.Jobs = jobs
				}
				sessions = append(sessions, sr)
			}
			mr.Sessions = sessions
		}
		members = append(members, mr)
	}
	conditions := make([]types.Condition, 0, len(t.Conditions))
	for _, c := range t.Conditions {
		conditions = append(conditions, types.Condition{
			Type:    c.Type,
			Status:  c.Status,
			Reason:  c.Reason,
			Message: c.Message,
		})
	}
	return types.TeamResponse{
		Group:      t.Group,
		SecretName: t.SecretName,
		Valid:      t.Valid,
		Members:    members,
		Jobs: types.TeamJobCountsResponse{
			Running: t.Jobs.Running,
			Queued:  t.Jobs.Queued,
			Adopted: t.Jobs.Adopted,
		},
		Conditions: conditions,
	}
}

// Create creates a new Team CR in the namespace.
func (h *TeamHandler) Create(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	var req struct {
		Name        string                            `json:"name"`
		DisplayName string                            `json:"displayName,omitempty"`
		Description string                            `json:"description,omitempty"`
		A2A         *kubeadpv1alpha1.TeamA2ASpec      `json:"a2a,omitempty"`
		Defaults    *kubeadpv1alpha1.TeamDefaultsSpec `json:"defaults,omitempty"`
		Suspend     bool                              `json:"suspend,omitempty"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "name is required")
		return
	}
	team := &kubeadpv1alpha1.Team{
		ObjectMeta: metav1.ObjectMeta{
			Name:      req.Name,
			Namespace: namespace,
		},
		Spec: kubeadpv1alpha1.TeamSpec{
			DisplayName: req.DisplayName,
			Description: req.Description,
			A2A:         req.A2A,
			Defaults:    req.Defaults,
			Suspend:     req.Suspend,
		},
	}
	k8sClient := h.getClient(r)
	if err := k8sClient.Create(r.Context(), team); err != nil {
		writeK8sError(w, "Failed to create team", err)
		return
	}
	writeJSON(w, http.StatusCreated, team)
}

// Update updates an existing Team CR in the namespace.
func (h *TeamHandler) Update(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "group")
	var req kubeadpv1alpha1.TeamSpec
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	k8sClient := h.getClient(r)
	var team kubeadpv1alpha1.Team
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &team); err != nil {
		writeK8sError(w, "Team not found", err)
		return
	}
	team.Spec = req
	if err := k8sClient.Update(r.Context(), &team); err != nil {
		writeK8sError(w, "Failed to update team", err)
		return
	}
	writeJSON(w, http.StatusOK, &team)
}

// Delete deletes a Team CR if it has no member Agents.
func (h *TeamHandler) Delete(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "group")
	k8sClient := h.getClient(r)
	ctx := r.Context()

	var agents kubeadpv1alpha1.AgentList
	if err := k8sClient.List(ctx, &agents, client.InNamespace(namespace)); err != nil {
		writeK8sError(w, "Failed to check team members", err)
		return
	}
	var memberNames []string
	for i := range agents.Items {
		ag := &agents.Items[i]
		if ag.Spec.TeamRef != nil && ag.Spec.TeamRef.Name == name {
			memberNames = append(memberNames, ag.Name)
		}
	}
	if len(memberNames) > 0 {
		writeError(w, http.StatusConflict, "team_has_members", fmt.Sprintf("Cannot delete team %q: %d member agent(s) still belong to it (%v)", name, len(memberNames), memberNames))
		return
	}

	var team kubeadpv1alpha1.Team
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &team); err != nil {
		writeK8sError(w, "Team not found", err)
		return
	}
	if err := k8sClient.Delete(ctx, &team); err != nil {
		writeK8sError(w, "Failed to delete team", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// MoveMember moves an Agent from this Team to another Team.
func (h *TeamHandler) MoveMember(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	agentName := chi.URLParam(r, "agent")
	var req struct {
		TargetTeam string `json:"targetTeam"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.TargetTeam == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "targetTeam is required")
		return
	}
	k8sClient := h.getClient(r)
	ctx := r.Context()

	var target kubeadpv1alpha1.Team
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: req.TargetTeam}, &target); err != nil {
		writeK8sError(w, "Target team not found", err)
		return
	}

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: agentName}, &agent); err != nil {
		writeK8sError(w, "Failed to get Agent", err)
		return
	}
	agent.Spec.TeamRef = &kubeadpv1alpha1.TeamReference{Name: req.TargetTeam}
	if err := k8sClient.Update(ctx, &agent); err != nil {
		writeK8sError(w, "Failed to move agent to target team", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"agent": agentName, "team": req.TargetTeam})
}
