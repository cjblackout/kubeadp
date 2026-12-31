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

// TestLogLevelFlag verifies the --log-level flag maps debug, info, warn and
// error to the zap thresholds the control-plane components use.
func TestLogLevelFlag(t *testing.T) {
	logLevel = "bogus"
	if err := resolveLogLevel(); err == nil {
		t.Fatal("resolveLogLevel accepted an invalid level")
	}

	for _, tc := range []struct {
		in   string
		want int
	}{
		{"debug", -1}, {"info", 0}, {"warn", 1}, {"error", 2},
	} {
		logLevel = tc.in
		if err := resolveLogLevel(); err != nil {
			t.Fatalf("resolveLogLevel(%q): %v", tc.in, err)
		}
		if int(logLevelZap) != tc.want {
			t.Errorf("logLevelZap for %q = %d, want %d", tc.in, int(logLevelZap), tc.want)
		}
	}
	logLevel = "info"
	_ = resolveLogLevel()
}

// TestLogLevelFiltersDebugLines verifies that at the default info level the
// JSON logger suppresses debug (V(1)) lines and keeps info lines, and that
// choosing debug brings the detail lines back. This is what keeps a quiet
// system quiet while the Logs page keeps working.
func TestLogLevelFiltersDebugLines(t *testing.T) {
	logLevel = "info"
	if err := resolveLogLevel(); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	opts := structuredLogOptions()
	opts.DestWriter = &buf
	logger := zap.New(zap.UseFlagOptions(opts))
	logger.V(1).Info("detail line")
	if buf.Len() != 0 {
		t.Fatalf("info level wrote a debug line: %q", buf.String())
	}
	logger.Info("state line")
	if !strings.Contains(buf.String(), "state line") {
		t.Fatalf("info level did not write an info line: %q", buf.String())
	}

	buf.Reset()
	logLevel = "debug"
	if err := resolveLogLevel(); err != nil {
		t.Fatal(err)
	}
	opts2 := structuredLogOptions()
	opts2.DestWriter = &buf
	logger2 := zap.New(zap.UseFlagOptions(opts2))
	logger2.V(1).Info("detail line")
	if !strings.Contains(buf.String(), "detail line") {
		t.Fatalf("debug level did not write a debug line: %q", buf.String())
	}

	logLevel = "info"
	_ = resolveLogLevel()
}

// TestReconcileLineNamesTheObjectOnce verifies the fields controller-runtime
// adds three times are written once, and the id of the reconcile only where one
// reconcile is followed.
func TestReconcileLineNamesTheObjectOnce(t *testing.T) {
	logLevel = "debug"
	if err := resolveLogLevel(); err != nil {
		t.Fatal(err)
	}
	defer func() { logLevel = "info"; _ = resolveLogLevel() }()

	var buf bytes.Buffer
	opts := structuredLogOptions()
	opts.DestWriter = &buf
	logger := zap.New(zap.UseFlagOptions(opts)).WithValues("controller", "agent", "controllerGroup", "kubeadp.io", "controllerKind", "Agent").
		WithValues("Agent", map[string]string{"namespace": "ns", "name": "a"}, "namespace", "ns", "name", "a", "reconcileID", "r1")

	line := func() map[string]any {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
			t.Fatalf("%v: %q", err, buf.String())
		}
		if n := strings.Count(buf.String(), `"namespace"`); n != 1 {
			t.Fatalf("namespace written %d times: %s", n, buf.String())
		}
		buf.Reset()
		return m
	}

	logger.Info("own object", "objectKind", "Agent", "namespace", "ns", "objectName", "a", "to", "Running")
	m := line()
	for _, k := range []string{"Agent", "controllerGroup", "reconcileID", "objectKind", "objectName"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s must not be written: %v", k, m)
		}
	}
	if m["controllerKind"] != "Agent" || m["name"] != "a" || m["to"] != "Running" {
		t.Errorf("the object or a field is missing: %v", m)
	}

	logger.Info("other object", "objectKind", "Job", "objectName", "j")
	if m = line(); m["objectKind"] != "Job" || m["objectName"] != "j" || m["name"] != "a" {
		t.Errorf("another object must stay named: %v", m)
	}

	logger.V(1).Info("detail")
	if m = line(); m["reconcileID"] != "r1" {
		t.Errorf("a debug line keeps the id of the reconcile: %v", m)
	}
}
