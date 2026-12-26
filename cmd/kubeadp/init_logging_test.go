// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	ctrlzap "sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/cjblackout/kubeadp/internal/logging"
)

// testInitLogger returns a one-shot command logger that writes its JSON lines
// into buf, for tests that assert on the output of runPreDelete, runPreflight
// or the init container commands.
func testInitLogger(buf *bytes.Buffer, component string) logr.Logger {
	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.TimeKey = "ts"
	encoderConfig.EncodeTime = zapcore.RFC3339NanoTimeEncoder
	encoderConfig.EncodeLevel = zapcore.LowercaseLevelEncoder
	return ctrlzap.New(ctrlzap.UseFlagOptions(&ctrlzap.Options{
		Development: false,
		Level:       zapcore.Level(0),
		Encoder:     zapcore.NewJSONEncoder(encoderConfig),
		DestWriter:  buf,
	})).WithName(component)
}

// TestInitLoggerEmitsJSONLines verifies the one-shot commands log the same
// JSON shape as the control plane: one object per line with ts, level,
// logger and msg.
func TestInitLoggerEmitsJSONLines(t *testing.T) {
	var buf bytes.Buffer
	logger := testInitLogger(&buf, "pre-delete")
	logging.Log(logger, logging.LevelInfo, "no operator finalizers found — nothing to do", nil)

	line := strings.TrimSpace(buf.String())
	if line == "" {
		t.Fatal("expected a log line, got none")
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
	if m["logger"] != "pre-delete" {
		t.Fatalf("logger = %v, want %q", m["logger"], "pre-delete")
	}
}
