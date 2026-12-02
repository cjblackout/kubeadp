// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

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

	response := types.TeamListResponse{
		Teams: make([]types.TeamResponse, 0, len(teamList)),
		Total: len(teamList),
	}
	for _, t := range teamList {
		response.Teams = append(response.Teams, toTeamResponse(t))
	}
	writeJSON(w, http.StatusOK, response)
}

// Get returns one team of a namespace
func (h *TeamHandler) Get(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	group := chi.URLParam(r, "group")
	ctx := r.Context()
	k8sClient := h.getClient(r)

	team, err := teams.Load(ctx, k8sClient, namespace, group)
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Team not found", "")
			return
		}
		writeK8sError(w, "Failed to get team", err)
		return
	}
	writeJSON(w, http.StatusOK, toTeamResponse(team))
}

func toTeamResponse(t *teams.Team) types.TeamResponse {
	members := make([]types.TeamMemberResponse, 0, len(t.Members))
	for _, m := range t.Members {
		mr := types.TeamMemberResponse{
			Name:       m.Name,
			Role:       m.Role,
			Ready:      m.Ready,
			Suspended:  m.Suspended,
			ActiveJobs: m.ActiveJobs,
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
