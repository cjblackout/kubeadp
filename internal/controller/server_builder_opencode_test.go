// Copyright Contributors to the kubeadp project

package controller

import (
	"encoding/json"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestWithDefaultOpenCodeDisabledProviders(t *testing.T) {
	oc := kubeadpv1alpha1.AgentEngineOpenCode
	cc := kubeadpv1alpha1.AgentEngineClaudeCode

	t.Run("empty config gets disabled_providers opencode", func(t *testing.T) {
		out := withDefaultOpenCodeDisabledProviders(nil, &oc)
		if out == nil {
			t.Fatal("expected non-nil config")
		}
		var m map[string]any
		if err := json.Unmarshal(out.Raw, &m); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		dp, ok := m["disabled_providers"].([]any)
		if !ok || len(dp) != 1 || dp[0] != "opencode" {
			t.Fatalf("unexpected disabled_providers: %#v", m["disabled_providers"])
		}
	})

	t.Run("preserves user disabled_providers", func(t *testing.T) {
		in := &runtime.RawExtension{Raw: []byte(`{"disabled_providers":[]}`)}
		out := withDefaultOpenCodeDisabledProviders(in, &oc)
		if string(out.Raw) != string(in.Raw) {
			t.Fatalf("expected user config preserved, got %s", string(out.Raw))
		}
	})

	t.Run("preserves user enabled_providers", func(t *testing.T) {
		in := &runtime.RawExtension{Raw: []byte(`{"enabled_providers":["opencode"]}`)}
		out := withDefaultOpenCodeDisabledProviders(in, &oc)
		if string(out.Raw) != string(in.Raw) {
			t.Fatalf("expected user config preserved, got %s", string(out.Raw))
		}
	})

	t.Run("non-opencode engine unchanged", func(t *testing.T) {
		out := withDefaultOpenCodeDisabledProviders(nil, &cc)
		if out != nil {
			t.Fatalf("expected nil for claude-code, got %s", string(out.Raw))
		}
	})
}
