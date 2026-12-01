// Copyright Contributors to the kubeadp project

package kubeadp_test

import (
	"context"
	"testing"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestCapabilitiesFeatures(t *testing.T) {
	w := fake.New("")
	defer w.Close()

	c, err := kubeadp.New(w.URL(), "")
	if err != nil {
		t.Fatalf("kubeadp.New() failed: %v", err)
	}
	ctx := context.Background()

	// Old daemon: no features field.
	features, err := c.Features(ctx)
	if err != nil {
		t.Fatalf("Features() failed: %v", err)
	}
	if len(features) != 0 {
		t.Fatalf("expected empty features on old daemon, got %v", features)
	}
	caps, err := c.Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities() failed: %v", err)
	}
	if caps.Has(kubeadp.FeatureSessionsApply) {
		t.Fatalf("expected Has(%q) == false on old daemon", kubeadp.FeatureSessionsApply)
	}

	// New daemon: features advertised.
	w.SetFeatures([]string{kubeadp.FeatureSessionsApply, "session.attach"})
	features, err = c.Features(ctx)
	if err != nil {
		t.Fatalf("Features() failed: %v", err)
	}
	if len(features) != 2 {
		t.Fatalf("expected 2 features, got %v", features)
	}
	caps, err = c.Capabilities(ctx)
	if err != nil {
		t.Fatalf("Capabilities() failed: %v", err)
	}
	if !caps.Has(kubeadp.FeatureSessionsApply) {
		t.Fatalf("expected Has(%q) == true", kubeadp.FeatureSessionsApply)
	}
}

func TestApplyAndDeleteSession(t *testing.T) {
	w := fake.New("")
	defer w.Close()

	c, err := kubeadp.New(w.URL(), "")
	if err != nil {
		t.Fatalf("kubeadp.New() failed: %v", err)
	}
	ctx := context.Background()

	payload := map[string]any{"name": "alpha", "work_dir": "/workspace/alpha"}

	// Create
	res, err := c.ApplySession(ctx, "alpha", payload)
	if err != nil {
		t.Fatalf("ApplySession create failed: %v", err)
	}
	if res.Applied != kubeadp.SessionAppliedCreated || res.Source != "api" || len(res.ConfigHash) != 64 {
		t.Fatalf("unexpected create result: %+v", res)
	}

	// Unchanged
	res2, err := c.ApplySession(ctx, "alpha", payload)
	if err != nil {
		t.Fatalf("ApplySession unchanged failed: %v", err)
	}
	if res2.Applied != kubeadp.SessionAppliedUnchanged || res2.ConfigHash != res.ConfigHash {
		t.Fatalf("unexpected unchanged result: %+v", res2)
	}

	// Replaced
	payload["work_dir"] = "/workspace/alpha-v2"
	res3, err := c.ApplySession(ctx, "alpha", payload)
	if err != nil {
		t.Fatalf("ApplySession replace failed: %v", err)
	}
	if res3.Applied != kubeadp.SessionAppliedReplaced || res3.ConfigHash == res.ConfigHash {
		t.Fatalf("unexpected replace result: %+v", res3)
	}

	// Delete
	if err := c.DeleteSession(ctx, "alpha"); err != nil {
		t.Fatalf("DeleteSession failed: %v", err)
	}
	if err := c.DeleteSession(ctx, "alpha"); !kubeadp.IsNotFound(err) {
		t.Fatalf("expected IsNotFound on second delete, got %v", err)
	}

	// File-defined session conflict
	w.SetFileSession("legacy", "abc")
	if _, err := c.ApplySession(ctx, "legacy", payload); !kubeadp.IsSessionDefinedInFile(err) {
		t.Fatalf("expected IsSessionDefinedInFile on apply, got %v", err)
	}
	if err := c.DeleteSession(ctx, "legacy"); !kubeadp.IsSessionDefinedInFile(err) {
		t.Fatalf("expected IsSessionDefinedInFile on delete, got %v", err)
	}
}
