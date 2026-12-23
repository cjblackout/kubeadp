// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/log/zap"
)

// TestStructuredLogOptionsEmitsJSONLines verifies the control-plane logger
// writes one parseable JSON object per line with the stable keys the Logs
// page relies on (ts, level, logger, msg) plus any extra fields the call
// site adds.
func TestStructuredLogOptionsEmitsJSONLines(t *testing.T) {
	var buf bytes.Buffer
	opts := structuredLogOptions()
	opts.DestWriter = &buf

	logger := zap.New(zap.UseFlagOptions(opts)).WithName("server")
	logger.Info("http request", "method", "GET", "status", 200)

	line := strings.TrimSpace(buf.String())
	if line == "" {
		t.Fatal("expected a log line, got none")
	}
	if !strings.HasPrefix(line, "{") {
		t.Fatalf("expected a JSON line, got %q", line)
	}

	var m map[string]interface{}
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("log line is not valid JSON: %v\nline=%q", err, line)
	}

	for _, key := range []string{"ts", "level", "logger", "msg"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("expected key %q in the log line, got %v", key, m)
		}
	}
	if m["msg"] != "http request" {
		t.Fatalf("msg = %v, want %q", m["msg"], "http request")
	}
	if m["logger"] != "server" {
		t.Fatalf("logger = %v, want %q", m["logger"], "server")
	}
	if m["level"] != "info" {
		t.Fatalf("level = %v, want %q", m["level"], "info")
	}
	if m["method"] != "GET" {
		t.Fatalf("method = %v, want %q", m["method"], "GET")
	}
}
