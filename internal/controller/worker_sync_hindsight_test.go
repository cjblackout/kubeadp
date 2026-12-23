// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestHindsightMemoryStatus(t *testing.T) {
	if got := hindsightMemoryStatus(nil); got != nil {
		t.Fatalf("empty info should yield nil, got %v", got)
	}
	st := hindsightMemoryStatus(map[string]any{
		"bank":            "bank-a",
		"waiting":         3,
		"last_success_at": "2026-12-23T12:00:00Z",
		"last_error":      "retain failed: HTTP 500",
	})
	if st == nil {
		t.Fatal("expected a status")
	}
	if st.Bank != "bank-a" || st.WaitingItems != 3 || st.LastError != "retain failed: HTTP 500" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if st.LastSuccessfulSave != "2026-12-23T12:00:00Z" {
		t.Fatalf("unexpected last save: %q", st.LastSuccessfulSave)
	}
}

func TestRecentMemorySave(t *testing.T) {
	now := time.Now()
	if !recentMemorySave(now.Add(-time.Minute).UTC().Format(time.RFC3339), 10*time.Minute) {
		t.Fatal("a save a minute ago should be recent")
	}
	if recentMemorySave(now.Add(-20*time.Minute).UTC().Format(time.RFC3339), 10*time.Minute) {
		t.Fatal("a save 20 minutes ago should not be recent")
	}
	if recentMemorySave("", 10*time.Minute) {
		t.Fatal("an empty save time should not be recent")
	}
	if recentMemorySave("not-a-time", 10*time.Minute) {
		t.Fatal("a malformed save time should not be recent")
	}
}

func TestSyncMemoryConditionSavesFailing(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{}
	// A stale last save with a persistent error flips MemoryReady to False.
	syncMemoryCondition(nil, agent, map[string]any{
		"last_error":      "retain failed: HTTP 400",
		"last_success_at": time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339),
	})
	cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeMemoryReady)
	if cond == nil {
		t.Fatal("expected a MemoryReady condition")
	}
	if cond.Status != metav1.ConditionFalse || cond.Reason != kubeadpv1alpha1.ReasonMemorySavesFailing {
		t.Fatalf("expected False/SavesFailing, got %s/%s", cond.Status, cond.Reason)
	}
}

func TestSyncMemoryConditionReady(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{}
	syncMemoryCondition(nil, agent, map[string]any{
		"last_success_at": time.Now().UTC().Format(time.RFC3339),
	})
	cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeMemoryReady)
	if cond == nil {
		t.Fatal("expected a MemoryReady condition")
	}
	if cond.Status != metav1.ConditionTrue || cond.Reason != kubeadpv1alpha1.ReasonMemoryReady {
		t.Fatalf("expected True/Ready, got %s/%s", cond.Status, cond.Reason)
	}
}
