// Copyright Contributors to the kubeadp project

package teams

// Team condition reason constants shared by the controller (Agent TeamValid
// condition) and the teams package (REST view) so the two can never disagree.
const (
	// ReasonAllMembersReady is the ready-reason the teams package surfaces for a
	// valid team whose members are all ready.
	ReasonAllMembersReady = "AllMembersReady"
	// ReasonSomeMembersNotReady is set by the teams package when the team is
	// shaped correctly but one or more members are not ready.
	ReasonSomeMembersNotReady = "SomeMembersNotReady"
	// ReasonNoAgents is set when zero Agents reference the team.
	ReasonNoAgents = "NoAgents"
	// ReasonNoOrchestrator is set when the team has no orchestrator member.
	ReasonNoOrchestrator = "NoOrchestrator"
	// ReasonNoWorker is set when the team has no worker member.
	ReasonNoWorker = "NoWorker"
	// ReasonSingleMember is set when the team has a single orchestrator member.
	ReasonSingleMember = "SingleMember"
)

// GroupSecretName is the name of the shared Secret a peer group authenticates
// under.
func GroupSecretName(group string) string {
	return "kubeadp-group-" + group
}

// TeamValidity is the single source of truth for the SHAPE of a team (the
// Agents of a namespace sharing one spec.teamRef). It is used by both the
// controller, to set the Agent TeamValid condition, and the teams package, to
// compute the REST team view, so the two can never disagree about whether a
// team is formed correctly.
//
// It reproduces exactly the verdicts and messages the two callers historically
// produced: as soon as a team has no orchestrator member — a lone worker
// included — it is NoOrchestrator; a lone orchestrator is SingleMember;
// orchestrators-only is NoWorker. It deliberately does not consider member
// readiness: a correctly shaped team is reported valid with an empty
// reason/message and each caller attaches its own "ready" label on top (the
// controller uses Valid, the teams package uses AllMembersReady /
// SomeMembersNotReady).
func TeamValidity(group string, memberCount, orchestrators, workers int) (valid bool, reason, message string) {
	switch {
	case memberCount == 0:
		return false, ReasonNoAgents, "No agents reference this team"
	case orchestrators == 0:
		return false, ReasonNoOrchestrator, "team has no orchestrator member"
	case memberCount == 1:
		return false, ReasonSingleMember, "team has a single member; add an orchestrator and a worker"
	case workers == 0:
		return false, ReasonNoWorker, "team has no worker member"
	default:
		return true, "", ""
	}
}
