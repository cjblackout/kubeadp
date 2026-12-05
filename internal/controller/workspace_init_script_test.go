// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The script is executed for real: a string comparison does not show that the
// default project actually exists afterwards.
func TestWorkspaceInitScriptRuns(t *testing.T) {
	run := func(t *testing.T, ws string) {
		t.Helper()
		out, err := exec.Command("sh", "-c", workspaceInitScript(ws, "true")).CombinedOutput()
		if err != nil || strings.Contains(string(out), "fatal:") {
			t.Fatalf("init script failed: %v: %s", err, out)
		}
	}
	head := func(t *testing.T, dir string) string {
		t.Helper()
		out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").CombinedOutput()
		if err != nil {
			t.Fatalf("no commit in %s: %v: %s", dir, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	t.Run("fresh workspace", func(t *testing.T) {
		ws := t.TempDir()
		run(t, ws)
		first := head(t, filepath.Join(ws, "projects", DefaultJobProject))
		if got := head(t, filepath.Join(ws, DefaultJobProject)); got != first {
			t.Fatalf("legacy path resolves to %s, want %s", got, first)
		}
		run(t, ws)
		if got := head(t, filepath.Join(ws, DefaultJobProject)); got != first {
			t.Fatalf("a second start changed the repository: %s, want %s", got, first)
		}
	})

	t.Run("dangling link of an earlier start", func(t *testing.T) {
		ws := t.TempDir()
		target := filepath.Join(ws, "projects", DefaultJobProject)
		if err := os.Symlink(target, filepath.Join(ws, DefaultJobProject)); err != nil {
			t.Fatal(err)
		}
		run(t, ws)
		head(t, filepath.Join(ws, DefaultJobProject))
	})

	t.Run("flat workspace is moved", func(t *testing.T) {
		ws := t.TempDir()
		legacy := filepath.Join(ws, DefaultJobProject)
		for _, args := range [][]string{
			{"init", "-q", "-b", "main", legacy},
			{"-C", legacy, "-c", "user.name=t", "-c", "user.email=t@localhost", "commit", "-q", "--allow-empty", "-m", "old"},
		} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", args, err, out)
			}
		}
		old := head(t, legacy)
		run(t, ws)
		if got := head(t, filepath.Join(ws, "projects", DefaultJobProject)); got != old {
			t.Fatalf("existing history lost: %s, want %s", got, old)
		}
		if got := head(t, legacy); got != old {
			t.Fatalf("legacy path resolves to %s, want %s", got, old)
		}
	})
}
