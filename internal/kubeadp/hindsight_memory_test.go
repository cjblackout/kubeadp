// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"encoding/json"
	"testing"
)

func TestJobUnmarshalHindsightMemory(t *testing.T) {
	// Wrapped form (GET /api/v1/jobs/{id}).
	wrapped := `{
		"job": {
			"job_id": "j-1",
			"status": "done",
			"hindsight_memory": {
				"bank": "proj-a",
				"waiting": 1,
				"last_success_at": "2026-12-23T12:00:00Z",
				"last_error": "HTTP 500"
			}
		}
	}`
	var j Job
	if err := json.Unmarshal([]byte(wrapped), &j); err != nil {
		t.Fatalf("unmarshal wrapped: %v", err)
	}
	if j.HindsightMemory == nil {
		t.Fatal("expected hindsight_memory to be decoded from wrapped job")
	}
	if j.HindsightMemory["bank"] != "proj-a" {
		t.Fatalf("unexpected bank: %v", j.HindsightMemory["bank"])
	}
	if j.HindsightMemory["waiting"] != float64(1) {
		t.Fatalf("unexpected waiting: %v", j.HindsightMemory["waiting"])
	}

	// Flat form.
	flat := `{
		"job_id": "j-2",
		"status": "running",
		"hindsight_memory": {
			"bank": "proj-b",
			"waiting": 0,
			"last_success_at": "2026-12-23T13:00:00Z"
		}
	}`
	var j2 Job
	if err := json.Unmarshal([]byte(flat), &j2); err != nil {
		t.Fatalf("unmarshal flat: %v", err)
	}
	if j2.HindsightMemory == nil || j2.HindsightMemory["bank"] != "proj-b" {
		t.Fatalf("unexpected flat hindsight_memory: %v", j2.HindsightMemory)
	}

	// Tolerant fallback (wrong-typed optional field).
	tolerant := `{
		"job_id": "j-3",
		"status": "done",
		"elapsed_seconds": "not-a-number",
		"hindsight_memory": {
			"bank": "proj-c",
			"waiting": 2
		}
	}`
	var j3 Job
	if err := json.Unmarshal([]byte(tolerant), &j3); err != nil {
		t.Fatalf("unmarshal tolerant: %v", err)
	}
	if j3.HindsightMemory == nil || j3.HindsightMemory["bank"] != "proj-c" {
		t.Fatalf("unexpected tolerant hindsight_memory: %v", j3.HindsightMemory)
	}
}

func TestSessionUnmarshalHindsightMemory(t *testing.T) {
	raw := `{
		"name": "sess-1",
		"status": "running",
		"hindsight_memory": {
			"bank": "proj-s",
			"waiting": 3,
			"last_success_at": "2026-12-23T14:00:00Z",
			"last_error": "HTTP 503"
		}
	}`
	var s Session
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("unmarshal session: %v", err)
	}
	if s.HindsightMemory == nil || s.HindsightMemory["bank"] != "proj-s" {
		t.Fatalf("unexpected session hindsight_memory: %v", s.HindsightMemory)
	}
	if s.HindsightMemory["waiting"] != float64(3) {
		t.Fatalf("unexpected waiting: %v", s.HindsightMemory["waiting"])
	}
}
