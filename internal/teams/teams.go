// Copyright Contributors to the kubeadp project

// Package teams computes team views from the Agents, AgentSessions and Jobs
// of a namespace. A team is the set of Agents that share the same non-empty
// spec.teamRef: they authenticate under one shared Secret (one trust
// domain), so an orchestrator Agent can start jobs on the worker Agents of
// its team.
package teams

import (
	"context"
	"fmt"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// Job origin labels stamped by the operator on jobs it adopts from
// orchestrator sessions.
const (
	OriginLabel        = "kubeadp.io/origin"
	TeamLabel          = "kubeadp.io/team"
	OriginSessionLabel = "kubeadp.io/origin-session"
	OriginSession      = "session"
	OriginExternal     = "external"
)

// JobInfo is one job of a team, listed under the session or worker that owns it.
type JobInfo struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	State       string `json:"state"`
}

// SessionInfo is one session of an orchestrator member.
type SessionInfo struct {
	Name        string    `json:"name"`
	DisplayName string    `json:"displayName,omitempty"`
	Phase       string    `json:"phase"`
	Engine      string    `json:"engine,omitempty"`
	Restart     int       `json:"restarts,omitempty"`
	Jobs        []JobInfo `json:"jobs,omitempty"`
}

// Member is one Agent of the team.
type Member struct {
	Name         string        `json:"name"`
	Role         string        `json:"role"`
	Engine       string        `json:"engine,omitempty"`
	EngineSource string        `json:"engineSource,omitempty"`
	Ready        bool          `json:"ready"`
	Suspended    bool          `json:"suspended"`
	ActiveJobs   int           `json:"activeJobs"`
	Sessions     []SessionInfo `json:"sessions,omitempty"`
}

// JobCounts aggregates the jobs that belong to the team.
type JobCounts struct {
	Running int `json:"running"`
	Queued  int `json:"queued"`
	Adopted int `json:"adopted"`
}

// Condition mirrors a status condition of the computed team view.
type Condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// Team is the computed view of one peer group of a namespace.
type Team struct {
	Group      string      `json:"group"`
	SecretName string      `json:"secretName"`
	Valid      bool        `json:"valid"`
	Status     string      `json:"status"`
	Reason     string      `json:"reason,omitempty"`
	Members    []Member    `json:"members"`
	Jobs       JobCounts   `json:"jobs"`
	Conditions []Condition `json:"conditions"`
}

// ListGroups returns the sorted list of teams that exist in the
// namespace. Agents without a teamRef are not teams and are omitted.
func ListGroups(ctx context.Context, c client.Client, namespace string) ([]string, error) {
	groups, err := loadGroups(ctx, c, namespace)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(groups))
	for g := range groups {
		keys = append(keys, g)
	}
	sort.Strings(keys)
	return keys, nil
}

// LoadAll computes every team of the namespace (group "" is omitted).
func LoadAll(ctx context.Context, c client.Client, namespace string) ([]*Team, error) {
	groups, err := loadGroups(ctx, c, namespace)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(groups))
	for g := range groups {
		keys = append(keys, g)
	}
	sort.Strings(keys)
	teams := make([]*Team, 0, len(keys))
	for _, g := range keys {
		t, err := compute(ctx, c, namespace, g, groups[g])
		if err != nil {
			return nil, err
		}
		teams = append(teams, t)
	}
	return teams, nil
}

// Load computes one team of the namespace; it returns apierrors.NewNotFound
// when no Agent of the namespace has that peer group.
func Load(ctx context.Context, c client.Client, namespace, group string) (*Team, error) {
	groups, err := loadGroups(ctx, c, namespace)
	if err != nil {
		return nil, err
	}
	members, ok := groups[group]
	if !ok || len(members) == 0 {
		return nil, apierrors.NewNotFound(
			kubeadpv1alpha1.GroupVersion.WithResource("agents").GroupResource(),
			fmt.Sprintf("team %q in namespace %q", group, namespace),
		)
	}
	return compute(ctx, c, namespace, group, members)
}

// loadGroups lists the namespace's Agents and buckets them by non-empty
// spec.teamRef.name.
func loadGroups(ctx context.Context, c client.Client, namespace string) (map[string][]kubeadpv1alpha1.Agent, error) {
	var agentList kubeadpv1alpha1.AgentList
	if err := c.List(ctx, &agentList, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list agents in namespace %q: %w", namespace, err)
	}
	groups := make(map[string][]kubeadpv1alpha1.Agent)
	for _, a := range agentList.Items {
		if a.Spec.TeamRef == nil || a.Spec.TeamRef.Name == "" {
			continue
		}
		groups[a.Spec.TeamRef.Name] = append(groups[a.Spec.TeamRef.Name], a)
	}
	return groups, nil
}

// compute assembles the Team view for one group.
func compute(ctx context.Context, c client.Client, namespace, group string, members []kubeadpv1alpha1.Agent) (*Team, error) {
	var sessionList kubeadpv1alpha1.AgentSessionList
	if err := c.List(ctx, &sessionList, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list sessions in namespace %q: %w", namespace, err)
	}
	var jobList kubeadpv1alpha1.JobList
	if err := c.List(ctx, &jobList, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list jobs in namespace %q: %w", namespace, err)
	}

	byAgent := make(map[string]kubeadpv1alpha1.Agent, len(members))
	for _, a := range members {
		byAgent[a.Name] = a
	}
	memberNames := make(map[string]bool, len(members))
	for name := range byAgent {
		memberNames[name] = true
	}

	sessionsByAgent := make(map[string][]kubeadpv1alpha1.AgentSession)
	for _, s := range sessionList.Items {
		if _, ok := byAgent[s.Spec.AgentRef.Name]; ok {
			sessionsByAgent[s.Spec.AgentRef.Name] = append(sessionsByAgent[s.Spec.AgentRef.Name], s)
		}
	}
	sessionNames := make(map[string]bool)
	for _, ss := range sessionsByAgent {
		for _, s := range ss {
			sessionNames[s.Name] = true
		}
	}

	isAdopted := func(j kubeadpv1alpha1.Job) bool {
		if j.Labels[OriginLabel] != OriginSession && j.Labels[OriginLabel] != OriginExternal {
			return false
		}
		if j.Labels[TeamLabel] == group {
			return true
		}
		return j.Labels[OriginSessionLabel] != "" && sessionNames[j.Labels[OriginSessionLabel]]
	}

	jobsByAgent := make(map[string][]kubeadpv1alpha1.Job)
	adopted := 0
	for _, j := range jobList.Items {
		if j.Spec.AgentRef == nil || !memberNames[j.Spec.AgentRef.Name] {
			continue
		}
		jobsByAgent[j.Spec.AgentRef.Name] = append(jobsByAgent[j.Spec.AgentRef.Name], j)
		if isAdopted(j) {
			adopted++
		}
	}

	running := 0
	queued := 0
	teamMembers := make([]Member, 0, len(members))
	teamReady := true
	suspended := 0
	for _, a := range members {
		sort.Sort(byName(sessionsByAgent[a.Name]))
		sort.Sort(jobsByName(jobsByAgent[a.Name]))

		active := 0
		sessions := make([]SessionInfo, 0, len(sessionsByAgent[a.Name]))
		for _, s := range sessionsByAgent[a.Name] {
			// Jobs adopted from this session (label kubeadp.io/origin-session).
			var sJobs []JobInfo
			for _, j := range jobList.Items {
				if isAdopted(j) && j.Labels[OriginSessionLabel] == s.Name {
					sJobs = append(sJobs, JobInfo{Name: j.Name, DisplayName: j.Spec.DisplayName, State: string(j.Status.Phase)})
				}
			}
			phase := string(s.Status.Phase)
			if phase == "" {
				phase = "Pending"
			}
			sessions = append(sessions, SessionInfo{
				Name:        s.Name,
				DisplayName: s.Spec.DisplayName,
				Phase:       phase,
				Engine:      s.Status.Engine,
				Restart:     s.Status.RestartCount,
				Jobs:        sJobs,
			})
		}
		for _, j := range jobsByAgent[a.Name] {
			switch j.Status.Phase {
			case kubeadpv1alpha1.JobPhaseRunning:
				active++
				running++
			case kubeadpv1alpha1.JobPhasePending, kubeadpv1alpha1.JobPhaseQueued:
				active++
				queued++
			}
		}
		// A suspended member is off on purpose: it does not count for readiness.
		if IsSuspended(&a) {
			suspended++
		} else if !a.Status.Ready {
			teamReady = false
		}
		role := a.Spec.Role
		if role == "" {
			role = kubeadpv1alpha1.AgentRoleWorker
		}
		var engine, engineSource string
		if a.Spec.Engine != nil && *a.Spec.Engine != "" {
			engine = string(*a.Spec.Engine)
			engineSource = "spec"
		} else if a.Status.Engine != "" {
			engine = string(a.Status.Engine)
			engineSource = "default"
		} else if a.Spec.Worker != nil && a.Spec.Worker.DefaultEngine != nil && *a.Spec.Worker.DefaultEngine != "" {
			engine = string(*a.Spec.Worker.DefaultEngine)
			engineSource = "default"
		} else {
			engine = string(kubeadpv1alpha1.AgentEngineOpenCode)
			engineSource = "default"
		}
		teamMembers = append(teamMembers, Member{
			Name:         a.Name,
			Role:         string(role),
			Engine:       engine,
			EngineSource: engineSource,
			Ready:        a.Status.Ready,
			Suspended:    IsSuspended(&a),
			ActiveJobs:   active,
			Sessions:     sessions,
		})
	}
	sort.Slice(teamMembers, func(i, j int) bool { return teamMembers[i].Name < teamMembers[j].Name })

	orchestrators, workers := 0, 0
	for _, m := range teamMembers {
		if m.Role == string(kubeadpv1alpha1.AgentRoleOrchestrator) {
			orchestrators++
		} else {
			workers++
		}
	}
	valid, reason, message := TeamValidity(group, len(teamMembers), orchestrators, workers)
	status := "Healthy"
	healthReason := "All team members are ready"
	if !valid {
		status = "Incomplete"
		switch reason {
		case ReasonNoWorker:
			healthReason = "No worker in this team"
		case ReasonSingleMember:
			healthReason = "Single member"
		default:
			healthReason = message
		}
	} else if suspended == len(teamMembers) {
		status = "Unavailable"
		healthReason = "All team members are suspended"
		valid = false
		reason = ReasonAllMembersSuspended
		message = healthReason
	} else if !teamReady {
		status = "Unavailable"
		healthReason = "One or more team members are not ready"
		valid = false
		reason = ReasonSomeMembersNotReady
		message = healthReason
	} else {
		reason = ReasonAllMembersReady
		message = healthReason
	}

	conditions := []Condition{{
		Type:    "TeamValid",
		Status:  conditionStatus(valid),
		Reason:  reason,
		Message: message,
	}}

	return &Team{
		Group:      group,
		SecretName: GroupSecretName(group),
		Valid:      valid,
		Status:     status,
		Reason:     healthReason,
		Members:    teamMembers,
		Jobs: JobCounts{
			Running: running,
			Queued:  queued,
			Adopted: adopted,
		},
		Conditions: conditions,
	}, nil
}

// IsSuspended reports whether an Agent is suspended, by its spec or as last
// reported in its status.
func IsSuspended(a *kubeadpv1alpha1.Agent) bool {
	return a.Spec.Suspend || a.Status.Suspended
}

func conditionStatus(valid bool) string {
	if valid {
		return "True"
	}
	return "False"
}

// AgentKey returns the namespace/name of an Agent.
func AgentKey(namespace, name string) types.NamespacedName {
	return types.NamespacedName{Namespace: namespace, Name: name}
}

type byName []kubeadpv1alpha1.AgentSession

func (s byName) Len() int           { return len(s) }
func (s byName) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }
func (s byName) Less(i, j int) bool { return s[i].Name < s[j].Name }

type jobsByName []kubeadpv1alpha1.Job

func (s jobsByName) Len() int           { return len(s) }
func (s jobsByName) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }
func (s jobsByName) Less(i, j int) bool { return s[i].Name < s[j].Name }
