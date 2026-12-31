// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"encoding/json"
	"strings"
	"testing"
)

// An exhausted (or untouched) window must still report both percentages.
func TestQuotaWindowKeepsZeroPercent(t *testing.T) {
	out, err := json.Marshal(QuotaWindow{Name: "five_hour"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"used_percent":0`, `"remaining_percent":0`} {
		if !strings.Contains(string(out), key) {
			t.Errorf("%s missing in %s", key, out)
		}
	}
}

func TestQuotaDecisionKeepsZeroFields(t *testing.T) {
	out, err := json.Marshal(QuotaDecision{})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		`"allowed":false`,
		`"would_deny":false`,
		`"can_use_percent":0`,
		`"stale":false`,
		`"refreshed":false`,
	} {
		if !strings.Contains(string(out), key) {
			t.Errorf("%s missing in %s", key, out)
		}
	}
}

func TestAuthStartResponseKeepsFalseAuthenticated(t *testing.T) {
	out, err := json.Marshal(AuthStartResponse{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"authenticated":false`) {
		t.Errorf(`"authenticated":false missing in %s`, out)
	}
}

func TestProjectEntryKeepsFalseShallow(t *testing.T) {
	out, err := json.Marshal(ProjectEntry{Name: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"shallow":false`) {
		t.Errorf(`"shallow":false missing in %s`, out)
	}
}
