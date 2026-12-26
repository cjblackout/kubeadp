// Copyright Contributors to the kubeadp project

package controller

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

func TestRenderWorkerConfigEngineTerms(t *testing.T) {
	t.Run("omitted when unset", func(t *testing.T) {
		agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "w1", Namespace: "ns"}}
		out := RenderWorkerConfig(agent, nil, nil)
		if strings.Contains(string(out.ConfigTOML), "engine_terms") {
			t.Fatalf("expected no engine_terms section when unset, got:\n%s", out.ConfigTOML)
		}
	})

	t.Run("emitted from agent", func(t *testing.T) {
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "w1", Namespace: "ns"},
			Spec: kubeadpv1alpha1.AgentSpec{
				EngineTerms: &kubeadpv1alpha1.EngineTermsConfig{DataSharing: false},
			},
		}
		out := RenderWorkerConfig(agent, nil, nil)
		got := string(out.ConfigTOML)
		if !strings.Contains(got, "[engine_terms]\ndata_sharing = false\n") {
			t.Fatalf("unexpected engine_terms section in:\n%s", got)
		}
	})

	t.Run("inherited from template and overridden by agent", func(t *testing.T) {
		tmpl := &kubeadpv1alpha1.AgentTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "ns"},
			Spec: kubeadpv1alpha1.AgentTemplateSpec{
				EngineTerms: &kubeadpv1alpha1.EngineTermsConfig{DataSharing: false},
			},
		}
		agentNoTerms := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "w1", Namespace: "ns"}}
		outTmpl := string(RenderWorkerConfig(agentNoTerms, tmpl, nil).ConfigTOML)
		if !strings.Contains(outTmpl, "[engine_terms]\ndata_sharing = false\n") {
			t.Fatalf("expected template engine_terms, got:\n%s", outTmpl)
		}

		agentOverride := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "w2", Namespace: "ns"},
			Spec: kubeadpv1alpha1.AgentSpec{
				EngineTerms: &kubeadpv1alpha1.EngineTermsConfig{DataSharing: true},
			},
		}
		outAgent := string(RenderWorkerConfig(agentOverride, tmpl, nil).ConfigTOML)
		if !strings.Contains(outAgent, "[engine_terms]\ndata_sharing = true\n") {
			t.Fatalf("expected agent engine_terms override, got:\n%s", outAgent)
		}
	})
}

func TestRenderOrchestratorConfigEngineTerms(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "ns"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}},
	}

	rawEmpty := RenderOrchestratorConfig(agent, nil, "/workspace")
	if strings.Contains(string(rawEmpty), "engine_terms") {
		t.Fatalf("expected no engine_terms when unset, got:\n%s", rawEmpty)
	}

	rawSet := RenderOrchestratorConfigWithTerms(agent, nil, "/workspace", &kubeadpv1alpha1.EngineTermsConfig{
		DataSharing: false,
	})
	var parsed map[string]any
	if err := json.Unmarshal(rawSet, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	et, ok := parsed["engine_terms"].(map[string]any)
	if !ok {
		t.Fatalf("expected engine_terms object, got %T in %s", parsed["engine_terms"], rawSet)
	}
	if et["data_sharing"] != false {
		t.Fatalf("unexpected engine_terms: %+v", et)
	}
}

// A session accepts the terms unless it says no; only the refusal is rendered,
// so the config hash of every other session does not change.
func TestRenderSupervisorSessionAcceptTerms(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "ns"}}
	yes, no := true, false
	for _, tc := range []struct {
		value *bool
		want  bool
	}{{nil, false}, {&yes, false}, {&no, true}} {
		s := &kubeadpv1alpha1.AgentSession{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "ns"}}
		s.Spec.AcceptTerms = tc.value
		raw, err := json.Marshal(renderSupervisorSession(agent, s, "/workspace"))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(raw), `"accept_terms":false`); got != tc.want || strings.Contains(string(raw), `"accept_terms":true`) {
			t.Fatalf("acceptTerms %v rendered as %s", tc.value, raw)
		}
	}
}

func TestMergeAgentWithTemplateEngineTerms(t *testing.T) {
	tmpl := &kubeadpv1alpha1.AgentTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "ns"},
		Spec: kubeadpv1alpha1.AgentTemplateSpec{
			EngineTerms: &kubeadpv1alpha1.EngineTermsConfig{DataSharing: true},
		},
	}
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns"}}
	cfg := MergeAgentWithTemplate(agent, tmpl)
	if cfg.engineTerms == nil || !cfg.engineTerms.DataSharing {
		t.Fatalf("expected template engineTerms, got %+v", cfg.engineTerms)
	}

	agent.Spec.EngineTerms = &kubeadpv1alpha1.EngineTermsConfig{DataSharing: false}
	cfgOverride := MergeAgentWithTemplate(agent, tmpl)
	if cfgOverride.engineTerms == nil || cfgOverride.engineTerms.DataSharing {
		t.Fatalf("expected agent engineTerms override, got %+v", cfgOverride.engineTerms)
	}
}

func TestSyncEngineSetupCondition(t *testing.T) {
	recorder := events.NewFakeRecorder(8)
	r := &AgentReconciler{Recorder: recorder}
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns"}}

	// Absent field leaves no condition.
	syncEngineSetupCondition(r, agent, nil)
	if c := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeEngineSetupRequired); c != nil {
		t.Fatalf("expected no condition for nil engine_setup, got %+v", c)
	}

	// Required sets True + SetupRequired + Warning event.
	syncEngineSetupCondition(r, agent, &kubeadp.EngineSetupInfo{
		State:  "required",
		Reason: "Set spec.acceptTerms to true on the AgentSession.",
	})
	c := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeEngineSetupRequired)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != kubeadpv1alpha1.ReasonEngineSetupRequired {
		t.Fatalf("expected True/SetupRequired, got %+v", c)
	}

	// Blocked sets True + SetupBlocked.
	syncEngineSetupCondition(r, agent, &kubeadp.EngineSetupInfo{
		State:  "blocked",
		Reason: "Unknown prompt shown at startup.",
	})
	c = meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeEngineSetupRequired)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != kubeadpv1alpha1.ReasonEngineSetupBlocked {
		t.Fatalf("expected True/SetupBlocked, got %+v", c)
	}

	// Ready sets False + Ready.
	syncEngineSetupCondition(r, agent, &kubeadp.EngineSetupInfo{State: "ready"})
	c = meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeEngineSetupRequired)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != kubeadpv1alpha1.ReasonEngineSetupReady {
		t.Fatalf("expected False/Ready, got %+v", c)
	}

	// Removing field from older daemon removes the condition.
	syncEngineSetupCondition(r, agent, nil)
	if c := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeEngineSetupRequired); c != nil {
		t.Fatalf("expected condition removed when field omitted, got %+v", c)
	}
}
