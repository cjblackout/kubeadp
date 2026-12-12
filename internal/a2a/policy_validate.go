// Copyright Contributors to the kubeadp project

package a2a

import (
	"fmt"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// ValidateA2APolicy inspects every rule of an A2APolicy object and returns an
// error describing the first problem found, or nil when the whole object is
// valid and enforceable. The A2APolicy controller uses it to set the Ready
// condition: an invalid rule makes the policy not Ready, is ignored for Allow
// (the compiler drops it) and fails closed for Deny (no denial is emitted for
// it). The validation mirrors compileRule: effect must be Allow or Deny, and
// every non-empty When expression must be a parseable CEL-subset expression.
// Selector validity is structural (the CRD XValidation enforces at least one
// field); values that never match anything are still valid but inert.
func ValidateA2APolicy(pol *kubeadpv1alpha1.A2APolicy) error {
	if pol == nil {
		return fmt.Errorf("nil A2APolicy")
	}
	for i, r := range pol.Spec.Rules {
		if r.Name == "" {
			return fmt.Errorf("rule %d: name is required", i)
		}
		switch PolicyEffect(r.Effect) {
		case EffectAllow, EffectDeny:
		default:
			return fmt.Errorf("rule %q: effect must be Allow or Deny, got %q", r.Name, r.Effect)
		}
		if r.When != "" {
			if _, err := parseCEL(r.When); err != nil {
				return fmt.Errorf("rule %q: invalid when expression: %v", r.Name, err)
			}
		}
		if r.Actions != nil {
			for _, a := range r.Actions {
				if !validAction(PolicyAction(a)) {
					return fmt.Errorf("rule %q: invalid action %q", r.Name, a)
				}
			}
		}
	}
	return nil
}

func validAction(a PolicyAction) bool {
	switch a {
	case ActionSend, ActionReply, ActionReadTask, ActionList, ActionInterrupt, ActionJobsStart, ActionJobsControl:
		return true
	}
	return false
}
