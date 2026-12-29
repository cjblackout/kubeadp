// Copyright Contributors to the kubeadp project

package teams

import "testing"

func TestTeamValidity(t *testing.T) {
	if valid, reason, message := TeamValidity(0); valid || reason != ReasonNoAgents || message == "" {
		t.Errorf("a team without agents: valid=%v reason=%q message=%q", valid, reason, message)
	}
	for _, members := range []int{1, 2, 5} {
		if valid, reason, message := TeamValidity(members); !valid || reason != "" || message != "" {
			t.Errorf("a team of %d: valid=%v reason=%q message=%q", members, valid, reason, message)
		}
	}
}
