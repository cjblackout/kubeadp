// Copyright Contributors to the kubeadp project

package controller

import (
	"context"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// The small syncX helpers below are only called by tests to exercise the
// reconcile contract of the decideX functions; production syncs them inline.

func (r *AgentReconciler) syncStorageCondition(ctx context.Context, agent *kubeadpv1alpha1.Agent, storage map[string]any) {
	actual, readErr := map[string]int64{}, map[string]bool{}
	for _, vol := range []string{"sessions", "workspace"} {
		if storageVolumeFromInfo(storage, vol) != nil {
			if n, ok := r.pvcActualBytes(ctx, agent, vol); ok {
				actual[vol] = n
			} else {
				readErr[vol] = true
			}
		}
	}
	emitIf(r, agent, decideStorageCondition(agent, storage, actual, readErr))
}

func syncInstructionsCondition(r *AgentReconciler, a *kubeadpv1alpha1.Agent, i map[string]any) {
	emitIf(r, a, decideInstructionsCondition(a, i))
}

func syncSandboxCondition(r *AgentReconciler, a *kubeadpv1alpha1.Agent, s map[string]any) {
	emitIf(r, a, decideSandboxCondition(a, s))
}

func syncEngineSetupCondition(r *AgentReconciler, a *kubeadpv1alpha1.Agent, s *kubeadp.EngineSetupInfo) {
	emitIf(r, a, decideEngineSetupCondition(a, s))
}
