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
	// ReasonAllMembersSuspended is set when every member of the team is suspended.
	ReasonAllMembersSuspended = "AllMembersSuspended"
	// ReasonNoAgents is set when zero Agents reference the team.
	ReasonNoAgents = "NoAgents"
)

// TeamValidity tells whether a team (the Agents of a namespace sharing one
// spec.teamRef) is formed correctly. The controller sets the Agent TeamValid
// condition from it and the teams package the REST team view, so the two never
// disagree. One member is enough, whatever it hosts. Member readiness is not
// considered here: each caller adds its own reason to a valid team.
func TeamValidity(memberCount int) (valid bool, reason, message string) {
	if memberCount == 0 {
		return false, ReasonNoAgents, "No agents reference this team"
	}
	return true, "", ""
}
