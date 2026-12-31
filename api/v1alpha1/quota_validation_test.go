// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	"os"
	"path/filepath"
	"testing"
)

// TestQuotaSchemaAllowsProviderOnlyConfig asserts that the generated CRD
// schema for Agent.spec.quota does NOT require maxJobStarts/windowSeconds (so
// a provider-only quota validates) and carries the CEL rules that enforce the
// pair-or-provider invariant.
func TestQuotaSchemaAllowsProviderOnlyConfig(t *testing.T) {
	for _, dir := range []string{
		filepath.Join("..", "..", "charts", "kubeadp", "crds"),
		filepath.Join("..", "..", "deploy", "crds"),
	} {
		schema := loadCRDSchema(t, filepath.Join(dir, "kubeadp.io_agents.yaml"))
		quota, ok := walkJSONPath(schema, "quota").(map[string]any)
		if !ok {
			t.Fatalf("%s: spec.quota schema not found", dir)
		}
		qprops, ok := quota["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s: spec.quota has no properties", dir)
		}

		// maxJobStarts and windowSeconds must be optional so a provider-only
		// quota validates.
		for _, name := range []string{"maxJobStarts", "windowSeconds"} {
			if _, ok := qprops[name]; !ok {
				t.Fatalf("%s: spec.quota missing property %q", dir, name)
			}
		}
		if req, ok := quota["required"].([]any); ok {
			for _, r := range req {
				if r == "maxJobStarts" || r == "windowSeconds" {
					t.Errorf("%s: spec.quota required must not include maxJobStarts/windowSeconds, got %v", dir, req)
				}
			}
		}

		// The pair-or-provider invariants must be visible as CEL rules.
		cel, ok := quota["x-kubernetes-validations"].([]any)
		if !ok || len(cel) == 0 {
			t.Fatalf("%s: spec.quota has no x-kubernetes-validations", dir)
		}
		joined := ""
		for _, r := range cel {
			m, _ := r.(map[string]any)
			msg, _ := m["message"].(string)
			rule, _ := m["rule"].(string)
			joined += msg + " " + rule + " "
		}
		for _, want := range []string{"must be set together", "pair or a provider"} {
			if !searchString(joined, want) {
				t.Errorf("%s: spec.quota CEL rules missing %q (got %q)", dir, want, joined)
			}
		}
	}
}

// TestPersistenceSizeQuantityCELPresent asserts that every persistence volume
// size field is validated with isQuantity() so an invalid size (e.g.
// "not-a-size") is rejected at admission instead of failing the reconcile loop
// that builds the PVC.
func TestPersistenceSizeQuantityCELPresent(t *testing.T) {
	for _, dir := range []string{
		filepath.Join("..", "..", "charts", "kubeadp", "crds"),
		filepath.Join("..", "..", "deploy", "crds"),
	} {
		schema := loadCRDSchema(t, filepath.Join(dir, "kubeadp.io_agents.yaml"))
		for _, p := range []string{"persistence.workspace.size", "persistence.sessions.size"} {
			node := walkJSONPath(schema, p)
			cel, ok := node.(map[string]any)["x-kubernetes-validations"].([]any)
			if !ok || len(cel) == 0 {
				t.Errorf("%s: %s has no x-kubernetes-validations", dir, p)
				continue
			}
			joined := ""
			for _, r := range cel {
				m, _ := r.(map[string]any)
				rule, _ := m["rule"].(string)
				joined += rule + " "
			}
			if !searchString(joined, "isQuantity") {
				t.Errorf("%s: %s must validate quantity (got %q)", dir, p, joined)
			}
		}
	}
}

func TestTemplateCELRulesPresent(t *testing.T) {
	for _, dir := range []string{
		filepath.Join("..", "..", "charts", "kubeadp", "crds"),
		filepath.Join("..", "..", "deploy", "crds"),
	} {
		data, err := os.ReadFile(filepath.Join(dir, "kubeadp.io_agents.yaml"))
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		wants := []string{
			"spec.sessions and deprecated spec.orchestrator cannot both be set",
			"minLength: 1",
		}
		for _, want := range wants {
			if !searchString(string(data), want) {
				t.Errorf("%s: missing %q", dir, want)
			}
		}
	}
}
