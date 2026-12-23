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
// empty project repositories actually exist afterwards.
func TestWorkspaceInitScriptRuns(t *testing.T) {
	run := func(t *testing.T, ws string, emptyProjects ...string) {
		t.Helper()
		out, err := exec.Command("sh", "-c", workspaceInitScript(ws, "true", emptyProjects)).CombinedOutput()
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

	// A workspace with no empty projects and no legacy checkout: only the
	// projects directory is made, nothing is committed.
	t.Run("empty workspace keeps no default repository", func(t *testing.T) {
		ws := t.TempDir()
		run(t, ws)
		if _, err := os.Stat(filepath.Join(ws, "projects")); err != nil {
			t.Fatalf("projects directory not created: %v", err)
		}
		if _, err := os.Stat(filepath.Join(ws, "projects", "workspace")); !os.IsNotExist(err) {
			t.Fatalf("no default repository should be created, got: %v", err)
		}
	})

	// Projects without repositories each become an empty repository.
	t.Run("projects without repositories become empty repositories", func(t *testing.T) {
		ws := t.TempDir()
		run(t, ws, "app", "data")
		firstApp := head(t, filepath.Join(ws, "projects", "app"))
		firstData := head(t, filepath.Join(ws, "projects", "data"))
		if firstApp == firstData {
			t.Fatal("each empty project must have its own initial commit")
		}
		// A second start must not touch existing repositories.
		run(t, ws, "app", "data")
		if got := head(t, filepath.Join(ws, "projects", "app")); got != firstApp {
			t.Fatalf("a second start changed the repository: %s, want %s", got, firstApp)
		}
	})

	t.Run("dangling link of an earlier start", func(t *testing.T) {
		ws := t.TempDir()
		target := filepath.Join(ws, "projects", "workspace")
		if err := os.Symlink(target, filepath.Join(ws, "workspace")); err != nil {
			t.Fatal(err)
		}
		// An empty project named "workspace" re-creates the missing target.
		run(t, ws, "workspace")
		head(t, filepath.Join(ws, "workspace"))
	})

	// A brand new pod must not end up with a dangling compatibility symlink
	// <workspace>/workspace -> projects/workspace when the target does not
	// exist: the symlink is only created once projects/workspace exists.
	t.Run("new pod has no dangling workspace symlink", func(t *testing.T) {
		ws := t.TempDir()
		run(t, ws)
		link := filepath.Join(ws, "workspace")
		if fi, err := os.Lstat(link); err == nil {
			t.Fatalf("expected no compatibility symlink, got %v", fi)
		} else if !os.IsNotExist(err) {
			t.Fatalf("lstat workspace: %v", err)
		}
	})

	t.Run("flat workspace is moved", func(t *testing.T) {
		ws := t.TempDir()
		legacy := filepath.Join(ws, "workspace")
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
		if got := head(t, filepath.Join(ws, "projects", "workspace")); got != old {
			t.Fatalf("existing history lost: %s, want %s", got, old)
		}
		if got := head(t, legacy); got != old {
			t.Fatalf("legacy path resolves to %s, want %s", got, old)
		}
	})
}
