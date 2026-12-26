// Copyright Contributors to the kubeadp project

package kubeadp_test

import (
	"context"
	"testing"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestServerInfoEngineSetup(t *testing.T) {
	fw := fake.New("test-token")
	defer fw.Close()

	client, err := kubeadp.New(fw.URL(), "test-token")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}

	// Default fake worker omits engine_setup.
	info, err := client.Info(context.Background())
	if err != nil {
		t.Fatalf("Info (unset): %v", err)
	}
	if info.EngineSetup != nil {
		t.Fatalf("expected nil EngineSetup, got %+v", info.EngineSetup)
	}

	// When reported, state and reason decode cleanly.
	info.EngineSetup = &kubeadp.EngineSetupInfo{
		State:  "required",
		Reason: "Terms acceptance is required.",
	}
	fw.SetServerInfo(info)

	got, err := client.Info(context.Background())
	if err != nil {
		t.Fatalf("Info (set): %v", err)
	}
	if got.EngineSetup == nil {
		t.Fatalf("expected EngineSetup to be decoded")
	}
	if got.EngineSetup.State != "required" || got.EngineSetup.Reason != "Terms acceptance is required." {
		t.Fatalf("unexpected EngineSetup: %+v", got.EngineSetup)
	}
}
