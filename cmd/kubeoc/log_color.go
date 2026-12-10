// Copyright Contributors to the kubeadp project

package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

type cliLogEntry struct {
	TS     string `json:"ts,omitempty"`
	Plane  string `json:"plane"`
	Kind   string `json:"kind"`
	Level  string `json:"level"`
	Text   string `json:"text"`
	JobID  string `json:"job_id"`
	Tool   string `json:"tool,omitempty"`
	Status string `json:"status,omitempty"`
}

func shouldUseColor(colorMode string, out *os.File) bool {
	switch strings.ToLower(colorMode) {
	case "always":
		return true
	case "never":
		return false
	default: // "auto"
		if os.Getenv("NO_COLOR") != "" {
			return false
		}
		if out == nil {
			return false
		}
		fi, err := out.Stat()
		if err != nil {
			return false
		}
		return (fi.Mode() & os.ModeCharDevice) != 0
	}
}

func ansiForKind(kind, level string) string {
	switch kind {
	case "prompt":
		return "\033[34m" // blue
	case "assistant":
		return "\033[0m" // default foreground
	case "reasoning":
		return "\033[2;3m" // dim italic
	case "tool_call":
		return "\033[36m" // cyan
	case "tool_result":
		if level == "error" {
			return "\033[31m"
		}
		return "\033[32m" // green
	case "final":
		return "\033[1;32m" // bold green
	case "banner":
		return "\033[90m" // gray
	case "sandbox":
		return "\033[33m" // yellow/amber
	case "provider_error", "quota":
		return "\033[1;31m" // bold red
	case "status", "exit":
		return "\033[35m" // magenta
	default:
		return "\033[90m"
	}
}

func formatLogEntry(w io.Writer, e cliLogEntry, color, verbose bool) {
	text := e.Text
	if !verbose && (e.Kind == "tool_call" || e.Kind == "tool_result") && len(text) > 120 {
		text = text[:117] + "..."
	}
	prefix := fmt.Sprintf("%-5s %-14s", strings.ToUpper(e.Level), e.Kind)
	if e.Tool != "" {
		prefix = fmt.Sprintf("%s [%s]", prefix, e.Tool)
	}
	if e.JobID != "" {
		prefix = fmt.Sprintf("%s (%s)", prefix, e.JobID)
	}
	if color {
		code := ansiForKind(e.Kind, e.Level)
		_, _ = fmt.Fprintf(w, "%s%s\033[0m %s\n", code, prefix, text)
	} else {
		_, _ = fmt.Fprintf(w, "%s %s\n", prefix, text)
	}
}
