// Copyright Contributors to the kubeadp project

package controller

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestInstructionsStatusAndConditionWithEngineLimit(t *testing.T) {
	r := &AgentReconciler{}

	t.Run("older agent without limit_bytes leaves condition unchanged", func(t *testing.T) {
		info := map[string]any{
			"state":      "loaded",
			"path":       "/etc/kubeadp-agent/instructions/global.md",
			"size_bytes": float64(41095),
		}
		st := instructionsStatusFromInfo(info)
		if st == nil || st.SizeBytes != 41095 || st.LimitBytes != 0 {
			t.Fatalf("unexpected status: %+v", st)
		}
		agent := &kubeadpv1alpha1.Agent{}
		syncInstructionsCondition(r, agent, info)
		cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeInstructionsLoaded)
		if cond == nil {
			t.Fatal("expected InstructionsLoaded condition")
		}
		if cond.Status != metav1.ConditionTrue || cond.Reason != kubeadpv1alpha1.ReasonInstructionsLoaded {
			t.Fatalf("unexpected condition: %+v", cond)
		}
	})

	t.Run("loaded within engine limit reports Loaded", func(t *testing.T) {
		info := map[string]any{
			"state":       "loaded",
			"path":        "/etc/kubeadp-agent/instructions/global.md",
			"size_bytes":  float64(18000),
			"limit_bytes": float64(24000),
		}
		st := instructionsStatusFromInfo(info)
		if st == nil || st.SizeBytes != 18000 || st.LimitBytes != 24000 {
			t.Fatalf("unexpected status: %+v", st)
		}
		agent := &kubeadpv1alpha1.Agent{}
		syncInstructionsCondition(r, agent, info)
		cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeInstructionsLoaded)
		if cond == nil {
			t.Fatal("expected InstructionsLoaded condition")
		}
		if cond.Status != metav1.ConditionTrue || cond.Reason != kubeadpv1alpha1.ReasonInstructionsLoaded {
			t.Fatalf("unexpected condition: %+v", cond)
		}
	})

	t.Run("loaded over engine limit stays True with ExceedLimit and names size and limit", func(t *testing.T) {
		info := map[string]any{
			"state":       "loaded",
			"path":        "/etc/kubeadp-agent/instructions/global.md",
			"size_bytes":  float64(41095),
			"limit_bytes": float64(24000),
		}
		st := instructionsStatusFromInfo(info)
		if st == nil || st.SizeBytes != 41095 || st.LimitBytes != 24000 {
			t.Fatalf("unexpected status: %+v", st)
		}
		agent := &kubeadpv1alpha1.Agent{}
		syncInstructionsCondition(r, agent, info)
		cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeInstructionsLoaded)
		if cond == nil {
			t.Fatal("expected InstructionsLoaded condition")
		}
		if cond.Status != metav1.ConditionTrue || cond.Reason != kubeadpv1alpha1.ReasonInstructionsExceedLimit {
			t.Fatalf("unexpected condition: %+v", cond)
		}
		for _, want := range []string{"/etc/kubeadp-agent/instructions/global.md", "41095", "24000"} {
			if !strings.Contains(cond.Message, want) {
				t.Fatalf("expected %q in message %q", want, cond.Message)
			}
		}
	})

	t.Run("missing configured global instructions names ConfigMap and key", func(t *testing.T) {
		info := map[string]any{
			"state": "missing",
			"path":  "/etc/kubeadp-agent/instructions/global.md",
		}
		agent := &kubeadpv1alpha1.Agent{
			Spec: kubeadpv1alpha1.AgentSpec{
				Instructions: &kubeadpv1alpha1.OrchestratorInstructions{
					Global: &corev1.ConfigMapKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: "team-rules"},
						Key:                  "GLOBAL.md",
					},
				},
			},
		}
		syncInstructionsCondition(r, agent, info)
		cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeInstructionsLoaded)
		if cond == nil {
			t.Fatal("expected InstructionsLoaded condition")
		}
		if cond.Status != metav1.ConditionFalse || cond.Reason != kubeadpv1alpha1.ReasonInstructionsMissing {
			t.Fatalf("unexpected condition: %+v", cond)
		}
		for _, want := range []string{"team-rules", "GLOBAL.md", "/etc/kubeadp-agent/instructions/global.md"} {
			if !strings.Contains(cond.Message, want) {
				t.Fatalf("expected %q in message %q", want, cond.Message)
			}
		}
	})
}
