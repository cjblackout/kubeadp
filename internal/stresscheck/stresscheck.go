// Copyright Contributors to the kubeadp project

// Package stresscheck statically validates the production stress suite. It
// reads the bash cases under tests/stress and cross-checks them against the
// harness helpers, the CRD schemas, the REST route table and the source of
// expected values, so that a case cannot silently reference something that
// does not exist. It is exercised from check_test.go as a regular Go test.
package stresscheck

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Finding is a single validation failure.
type Finding struct {
	File string
	Kind string
	Msg  string
}

// Report accumulates findings.
type Report struct {
	Items []Finding
}

// Add records a finding.
func (r *Report) Add(file, kind, msg string) {
	r.Items = append(r.Items, Finding{File: file, Kind: kind, Msg: msg})
}

// Print writes every finding to stdout, one per line, prefixed by file.
func (r *Report) Print() {
	for _, f := range r.Items {
		fmt.Printf("%s [%s] %s\n", f.File, f.Kind, f.Msg)
	}
}

// ByKind returns the findings of a given kind.
func (r *Report) ByKind(kind string) []Finding {
	var out []Finding
	for _, f := range r.Items {
		if f.Kind == kind {
			out = append(out, f)
		}
	}
	return out
}

// RootCache lets tests override the discovered repository root.
var RootCache string

// RepoRoot returns the repository root: an ancestor of the working directory
// that contains both go.mod and deploy/crds. It honours an explicit
// KUBEADP_STRESSCHECK_ROOT override for out-of-module invocation.
func RepoRoot() string {
	if RootCache != "" {
		return RootCache
	}
	if v := os.Getenv("KUBEADP_STRESSCHECK_ROOT"); v != "" {
		RootCache = v
		return v
	}
	dir, err := os.Getwd()
	if err != nil {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	for {
		if _, err := os.Stat(filepath.Join(abs, "go.mod")); err == nil {
			if st, err := os.Stat(filepath.Join(abs, "deploy", "crds")); err == nil && st.IsDir() {
				RootCache = abs
				return abs
			}
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return ""
		}
		abs = parent
	}
}

// Glob returns the sorted list of files matching pattern under root.
func Glob(root, pattern string) []string {
	matches, err := filepath.Glob(filepath.Join(root, pattern))
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(matches))
	out = append(out, matches...)
	return out
}

// HarnessPaths lists the harness files whose defined functions form the known
// helper pool: the stress lib, run.sh and the shared tests/lib helpers.
func HarnessPaths(root string) []string {
	var out []string
	out = append(out, Glob(root, "tests/stress/lib/*.sh")...)
	if p := filepath.Join(root, "tests/stress/run.sh"); fileExists(p) {
		out = append(out, p)
	}
	out = append(out, Glob(root, "tests/lib/*.sh")...)
	return out
}

// CasePaths lists every stress case file.
func CasePaths(root string) []string {
	return Glob(root, "tests/stress/cases/*.sh")
}

// ReadLines reads a file and splits it into lines (without newline terminators).
func ReadLines(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSuffix(string(b), "\n")
	if text == "" {
		return nil, nil
	}
	return strings.Split(text, "\n"), nil
}

// ReadFile reads a whole file into a byte slice.
func ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}
