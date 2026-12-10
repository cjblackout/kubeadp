// Copyright Contributors to the kubeadp project

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestShouldUseColor(t *testing.T) {
	if !shouldUseColor("always", nil) {
		t.Fatal("expected always to enable color")
	}
	if shouldUseColor("never", nil) {
		t.Fatal("expected never to disable color")
	}
	t.Setenv("NO_COLOR", "1")
	if shouldUseColor("auto", os.Stdout) {
		t.Fatal("expected NO_COLOR to disable auto color")
	}
}

func TestFormatLogEntry(t *testing.T) {
	var buf bytes.Buffer
	e := cliLogEntry{Plane: "control", Kind: "quota", Level: "error", Text: "429", JobID: "j1"}
	formatLogEntry(&buf, e, true, false)
	if !strings.Contains(buf.String(), "\033[1;31m") {
		t.Fatalf("expected ANSI red in %q", buf.String())
	}
	buf.Reset()
	formatLogEntry(&buf, e, false, false)
	if strings.Contains(buf.String(), "\033[") {
		t.Fatalf("expected no ANSI escapes when color=false, got %q", buf.String())
	}
}
