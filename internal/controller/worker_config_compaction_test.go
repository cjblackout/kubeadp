// Copyright Contributors to the kubeadp project

package controller

import (
	"os"
	"sort"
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
		{name: "opencode supports auto/keep/model", engine: "opencode", c: full, want: []string{"compaction instructions", "threshold tokens"}},
		{name: "claude-code supports auto/threshold/instructions", engine: "claude-code", c: full, want: []string{"compaction model", "keep tokens"}},
		{name: "antigravity supports threshold/instructions", engine: "antigravity", c: full, want: []string{"auto", "compaction model", "keep tokens"}},
		{name: "opencode with only supported fields", engine: "opencode", c: &kubeadpv1alpha1.CompactionConfig{Auto: boolPtr(true), KeepTokens: int64Ptr(2000), Model: "compactor"}, want: nil},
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

// TestCompactionSupportTableMatchesDocs keeps the compaction support matrix in
// compactionUnsupportedFields in lockstep with the "Engine Support" table in
// website/docs/operator-guide/compaction.md (the single source of truth).
func TestCompactionSupportTableMatchesDocs(t *testing.T) {
	data, err := os.ReadFile("../../website/docs/operator-guide/compaction.md")
	if err != nil {
		t.Fatalf("read the compaction docs: %v", err)
	}
	lines := strings.Split(string(data), "\n")

	start := -1
	for i, line := range lines {
		if strings.HasPrefix(line, "## Engine Support") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatal("no '## Engine Support' section in the compaction docs")
	}

	engineNames := map[string]string{
		"OpenCode":    "opencode",
		"Claude Code": "claude-code",
		"Antigravity": "antigravity",
	}
	labels := map[string]string{
		"auto":            "auto",
		"thresholdTokens": "threshold tokens",
		"keepTokens":      "keep tokens",
		"model":           "compaction model",
		"instructions":    "compaction instructions",
	}

	type row struct {
		field string
		yes   []bool
	}
	var rows []row
	var columns []string
	inTable := false
	for _, line := range lines[start+1:] {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			if inTable {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(trimmed, "|"), "|")
		for i := range cells {
			cells[i] = strings.Trim(strings.TrimSpace(cells[i]), "`")
		}
		if len(cells) < 4 {
			t.Fatalf("malformed Engine Support table row: %q", line)
		}
		if !inTable {
			if cells[0] != "Field" {
				t.Fatalf("unexpected Engine Support table header: %q", line)
			}
			columns = cells[1:]
			for _, col := range columns {
				if _, ok := engineNames[col]; !ok {
					t.Fatalf("unknown engine column %q in the Engine Support table", col)
				}
			}
			inTable = true
			continue
		}
		separator := true
		for _, cell := range cells {
			if cell == "" || (cell[0] != '-' && cell[0] != ':') {
				separator = false
				break
			}
		}
		if separator {
			continue
		}
		yes := make([]bool, len(columns))
		for i, cell := range cells[1 : len(columns)+1] {
			switch cell {
			case "yes":
				yes[i] = true
			case "no":
				yes[i] = false
			default:
				t.Fatalf("unsupported cell value %q in the Engine Support table: %q", cell, line)
			}
		}
		rows = append(rows, row{field: cells[0], yes: yes})
	}
	if len(rows) == 0 {
		t.Fatal("no rows in the Engine Support table")
	}

	// beforeRetry is an operator-level behaviour: it must be supported on
	// every engine.
	for _, r := range rows {
		if r.field == "beforeRetry" {
			for col, yes := range r.yes {
				if !yes {
					t.Errorf("beforeRetry must be supported on every engine, column %d is %q", col, columns[col])
				}
			}
		}
	}

	// Every other row must map to a known compaction field, and the set of
	// fields marked "no" per engine must equal what the controller reports
	// for a fully configured compaction.
	expected := make([][]string, len(columns))
	for _, r := range rows {
		if r.field == "beforeRetry" {
			continue
		}
		label, ok := labels[r.field]
		if !ok {
			t.Fatalf("unknown field %q in the Engine Support table", r.field)
		}
		for col := range columns {
			if !r.yes[col] {
				expected[col] = append(expected[col], label)
			}
		}
	}
	full := &kubeadpv1alpha1.CompactionConfig{
		Auto:            boolPtr(true),
		ThresholdTokens: int64Ptr(8000),
		KeepTokens:      int64Ptr(2000),
		Model:           "compactor",
		Instructions:    "keep decisions",
	}
	for col, column := range columns {
		sort.Strings(expected[col])
		got := compactionUnsupportedFields(engineNames[column], full)
		if len(got) != len(expected[col]) {
			t.Errorf("%s: got unsupported %v, want %v", column, got, expected[col])
			continue
		}
		for i := range got {
			if got[i] != expected[col][i] {
				t.Errorf("%s: got unsupported %v, want %v", column, got, expected[col])
				break
			}
		}
	}
}
