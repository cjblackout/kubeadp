// Copyright Contributors to the kubeadp project

package teams

import "fmt"

// Team condition reason constants shared by the controller (Agent TeamValid
// condition) and the teams package (REST view) so the two can never disagree.
const (
	// ReasonAllMembersReady is the reason set when the team is valid and every
	// member is ready.
	ReasonAllMembersReady = "AllMembersReady"
	// ReasonSomeMembersNotReady is set when the team is shaped correctly but one
	// or more members are not ready.
	ReasonSomeMembersNotReady = "SomeMembersNotReady"
	// ReasonNoOrchestrator is set when the team has no orchestrator member.
	ReasonNoOrchestrator = "NoOrchestrator"
	// ReasonNoWorker is set when the team has no worker member.
	ReasonNoWorker = "NoWorker"
	// ReasonSingleMember is set when the team has a single member.
	ReasonSingleMember = "SingleMember"
	// ReasonSecretMissing is set when the team's shared Secret does not exist
	// yet, so the members cannot authenticate under one trust domain.
	ReasonSecretMissing = "SecretMissing"
)

// GroupSecretName is the name of the shared Secret a peer group authenticates
// under.
func GroupSecretName(group string) string {
	return "kubeadp-group-" + group
}

// TeamValidity is the single source of truth for whether a team (the Agents of
// a namespace sharing one spec.peerGroup) is valid. It is used by both the
// controller, to set the Agent TeamValid condition, and the teams package, to
// compute the REST team view, so the two views can never disagree about a
// team's health.
//
// teamReady reports whether every member is ready; it only matters once the
// team is shaped correctly. Unlike the shape checks it is depth-2: a team that
// is shaped correctly but has a not-ready member is invalid with
// ReasonSomeMembersNotReady.
func TeamValidity(group string, memberCount, orchestrators, workers int, secretExists, allReady bool) (valid bool, reason, message string) {
	switch {
	case memberCount == 0:
		return false, ReasonNoOrchestrator, fmt.Sprintf("peer group %q has no members", group)
	case memberCount == 1:
		return false, ReasonSingleMember, "team has a single member; add an orchestrator and a worker"
	case orchestrators == 0:
		return false, ReasonNoOrchestrator, "team has no orchestrator member"
	case workers == 0:
		return false, ReasonNoWorker, "team has no worker member"
	case !secretExists:
		return false, ReasonSecretMissing, fmt.Sprintf("team secret %q is missing", GroupSecretName(group))
	case !allReady:
		return false, ReasonSomeMembersNotReady, "one or more team members are not ready"
	default:
		return true, ReasonAllMembersReady, "all team members are ready"
	}
}
