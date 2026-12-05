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
