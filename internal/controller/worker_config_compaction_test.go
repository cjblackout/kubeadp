// Copyright Contributors to the kubeadp project

package controller

import (
	"strings"
	"testing"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestMergeCompactionPrecedence(t *testing.T) {
	defaults := &kubeadpv1alpha1.CompactionConfig{
		Auto:            boolPtr(true),
		ThresholdTokens: int64Ptr(8000),
		KeepTokens:      int64Ptr(2000),
		Model:           "default-model",
		BeforeRetry:     boolPtr(true),
	}
	tmpl := &kubeadpv1alpha1.CompactionConfig{
		ThresholdTokens: int64Ptr(6000),
		KeepTokens:      int64Ptr(1000),
		Instructions:    "template instructions",
	}
	agent := &kubeadpv1alpha1.CompactionConfig{
		KeepTokens: int64Ptr(1500),
	}

	merged := mergeCompaction(agent, tmpl, defaults)
	if merged == nil {
		t.Fatal("expected a merged compaction config")
	}
	if merged.Auto == nil || !*merged.Auto {
		t.Errorf("auto should be inherited from defaults (true), got %v", merged.Auto)
	}
	if merged.ThresholdTokens == nil || *merged.ThresholdTokens != 6000 {
		t.Errorf("thresholdTokens should come from the template (6000), got %v", merged.ThresholdTokens)
	}
	if merged.KeepTokens == nil || *merged.KeepTokens != 1500 {
		t.Errorf("keepTokens should come from the agent (1500), got %v", merged.KeepTokens)
	}
	if merged.Model != "default-model" {
		t.Errorf("model should come from defaults, got %q", merged.Model)
	}
	if merged.Instructions != "template instructions" {
		t.Errorf("instructions should come from the template, got %q", merged.Instructions)
	}
	if merged.BeforeRetry == nil || !*merged.BeforeRetry {
		t.Errorf("beforeRetry should be inherited from defaults (true), got %v", merged.BeforeRetry)
	}
}

func TestMergeCompactionAllNil(t *testing.T) {
	if merged := mergeCompaction(nil, nil, nil); merged != nil {
		t.Errorf("mergeCompaction with all nils should return nil, got %v", merged)
	}
}

func TestRenderWorkerConfigEmitsCompaction(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Compaction: &kubeadpv1alpha1.CompactionConfig{
				Auto:            boolPtr(false),
				ThresholdTokens: int64Ptr(10000),
				KeepTokens:      int64Ptr(3000),
				Model:           "compactor-model",
				Instructions:    "keep it short",
				BeforeRetry:     boolPtr(true),
			},
		},
	}

	rendered := RenderWorkerConfig(agent, nil, nil)
	if len(rendered.Errors) > 0 {
		t.Fatalf("unexpected render errors: %v", rendered.Errors)
	}
	compactionTOML := string(rendered.CompactionTOML)

	wantSections := []string{
		"[compaction]",
		"auto = false",
		"before_retry = true",
		"instructions = \"keep it short\"",
		"keep_tokens = 3000",
		"model = \"compactor-model\"",
		"threshold_tokens = 10000",
	}
	for _, want := range wantSections {
		if !strings.Contains(compactionTOML, want) {
			t.Errorf("rendered compaction TOML missing %q:\n%s", want, compactionTOML)
		}
	}
	// Compaction must live in its own output, never in config.toml, so a change
	// reaches a running Pod via the hot-reloaded ConfigMap.
	if strings.Contains(string(rendered.ConfigTOML), "[compaction]") {
		t.Errorf("config.toml must not carry a [compaction] section:\n%s", rendered.ConfigTOML)
	}
}

func TestWorkerConfigHashExcludesCompaction(t *testing.T) {
	base := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Compaction: &kubeadpv1alpha1.CompactionConfig{
				Auto:            boolPtr(true),
				ThresholdTokens: int64Ptr(8000),
			},
		},
	}

	a := RenderWorkerConfig(base, nil, nil)
	if len(a.Errors) > 0 {
		t.Fatalf("unexpected render errors: %v", a.Errors)
	}

	// A compaction-only change must not change the pod hash, nor config.toml
	// (compaction is rendered separately); only the compaction output changes.
	changed := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Compaction: &kubeadpv1alpha1.CompactionConfig{
				Auto:            boolPtr(false),
				ThresholdTokens: int64Ptr(16000),
			},
		},
	}
	b := RenderWorkerConfig(changed, nil, nil)
	if len(b.Errors) > 0 {
		t.Fatalf("unexpected render errors: %v", b.Errors)
	}

	if workerConfigHashForPod(a.ConfigTOML) != workerConfigHashForPod(b.ConfigTOML) {
		t.Errorf("pod hash changed when only compaction values changed:\na=%s\nb=%s",
			a.ConfigTOML, b.ConfigTOML)
	}
	if string(a.ConfigTOML) != string(b.ConfigTOML) {
		t.Errorf("config.toml unexpectedly changed despite compaction change:\na=%s\nb=%s",
			a.ConfigTOML, b.ConfigTOML)
	}
	if string(a.CompactionTOML) == string(b.CompactionTOML) {
		t.Errorf("compaction output unexpectedly unchanged despite compaction change")
	}

	// Changing a hashed worker value must change the pod hash.
	base2 := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Compaction: base.Spec.Compaction,
			Worker: &kubeadpv1alpha1.WorkerConfig{
				GCMaxAgeDays: int32Ptr(14),
			},
		},
	}
	changed2 := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Compaction: base.Spec.Compaction,
			Worker: &kubeadpv1alpha1.WorkerConfig{
				GCMaxAgeDays: int32Ptr(30),
			},
		},
	}
	a2 := RenderWorkerConfig(base2, nil, nil)
	b2 := RenderWorkerConfig(changed2, nil, nil)
	if workerConfigHashForPod(a2.ConfigTOML) == workerConfigHashForPod(b2.ConfigTOML) {
		t.Errorf("pod hash unchanged although a hashed worker value changed")
	}
}

func TestCompactionUnsupportedFields(t *testing.T) {
	full := &kubeadpv1alpha1.CompactionConfig{
		Auto:            boolPtr(true),
		ThresholdTokens: int64Ptr(8000),
		KeepTokens:      int64Ptr(2000),
		Model:           "compactor",
		Instructions:    "keep decisions",
	}
	cases := []struct {
		name   string
		engine string
		c      *kubeadpv1alpha1.CompactionConfig
		want   []string
	}{
		{name: "opencode supports auto/threshold/instructions", engine: "opencode", c: full, want: []string{"compaction model", "keep tokens"}},
		{name: "claude-code supports instructions only", engine: "claude-code", c: full, want: []string{"auto", "compaction model", "keep tokens", "threshold tokens"}},
		{name: "antigravity supports instructions only", engine: "antigravity", c: full, want: []string{"auto", "compaction model", "keep tokens", "threshold tokens"}},
		{name: "opencode with only supported fields", engine: "opencode", c: &kubeadpv1alpha1.CompactionConfig{Auto: boolPtr(true), ThresholdTokens: int64Ptr(8000), Instructions: "keep"}, want: nil},
		{name: "nil config never flags", engine: "opencode", c: nil, want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := compactionUnsupportedFields(tc.engine, tc.c)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("got %v want %v", got, tc.want)
				}
			}
		})
	}
}
