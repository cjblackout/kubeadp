// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"encoding/json"
	"testing"
)

func TestTolerantDecode_JobAndServerInfo(t *testing.T) {
	before := TolerantDecodeFallbackCount()

	// Unknown fields are ignored and valid fields decode normally.
	rawValid := []byte(`{"job":{"job_id":"j1","status":"running","unknown_future_field":123,"live":{"pid_alive":true,"extra":"ok"}}}`)
	var j1 Job
	if err := json.Unmarshal(rawValid, &j1); err != nil {
		t.Fatalf("unexpected error on valid JSON with unknown fields: %v", err)
	}
	if j1.JobID != "j1" || j1.Live == nil || j1.Live.PIDAlive == nil || !*j1.Live.PIDAlive {
		t.Fatalf("unexpected decoded job: %+v", j1)
	}

	// Wrong-typed optional fields become unknown (nil/zero) and increment fallback counter.
	rawBadOpt := []byte(`{"job":{"job_id":"j2","status":"running","exit_code":"not-an-int","live":{"pid_alive":"yes","pid_start_time_match":true}}}`)
	var j2 Job
	if err := json.Unmarshal(rawBadOpt, &j2); err != nil {
		t.Fatalf("tolerant decode failed on wrong-typed optional field: %v", err)
	}
	if j2.JobID != "j2" || j2.Status != "running" {
		t.Fatalf("core fields lost during tolerant decode: %+v", j2)
	}
	if j2.ExitCode != nil {
		t.Fatalf("expected nil ExitCode for wrong-typed field, got %v", *j2.ExitCode)
	}
	if j2.Live == nil || j2.Live.PIDAlive != nil {
		t.Fatalf("expected nil PIDAlive for wrong-typed field, got %+v", j2.Live)
	}
	if j2.Live.PIDStartTimeMatch == nil || !*j2.Live.PIDStartTimeMatch {
		t.Fatalf("expected valid sibling field PIDStartTimeMatch=true, got %+v", j2.Live)
	}

	if got := TolerantDecodeFallbackCount(); got <= before {
		t.Fatalf("expected TolerantDecodeFallbackCount to increase (before=%d, after=%d)", before, got)
	}

	// ServerInfo tolerant decode.
	rawInfo := []byte(`{"boot_id":12345,"server":{"version":"1.0"},"future_field":{"x":1}}`)
	var info ServerInfo
	if err := json.Unmarshal(rawInfo, &info); err != nil {
		t.Fatalf("tolerant ServerInfo decode failed: %v", err)
	}
	if info.BootID != "" {
		t.Fatalf("expected empty BootID for wrong-typed field, got %q", info.BootID)
	}
	if info.Server["version"] != "1.0" {
		t.Fatalf("expected server.version=1.0, got %+v", info.Server)
	}
}
