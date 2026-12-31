// Copyright Contributors to the kubeadp project

package controller

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The script is executed for real: a string comparison does not show what the
// workspace looks like afterwards.
func TestWorkspaceInitScriptRuns(t *testing.T) {
	run := func(t *testing.T, ws string, projects []string, emptyProjects ...string) {
		t.Helper()
		out, err := exec.Command("sh", "-c", workspaceInitScript(ws, "touch "+filepath.Join(ws, "started"), projects, emptyProjects, filepath.Join(ws, "home"))).CombinedOutput()
		if err != nil || strings.Contains(string(out), "fatal:") {
			t.Fatalf("init script failed: %v: %s", err, out)
		}
		for _, p := range []string{"started", "home"} {
			if _, err := os.Stat(filepath.Join(ws, p)); err != nil {
				t.Fatal(err)
			}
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
	commit := func(t *testing.T, dir string) string {
		t.Helper()
		for _, args := range [][]string{
			{"init", "-q", "-b", "main", dir},
			{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@localhost", "commit", "-q", "--allow-empty", "-m", "old"},
		} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", args, err, out)
			}
		}
		return head(t, dir)
	}

	t.Run("every project has its folders", func(t *testing.T) {
		ws := t.TempDir()
		run(t, ws, []string{"shop", "notes"}, "notes")
		for _, project := range []string{"shop", "notes"} {
			for _, dir := range []string{"contexts", "sessions", "jobs"} {
				if fi, err := os.Stat(filepath.Join(ws, project, dir)); err != nil || !fi.IsDir() {
					t.Fatalf("%s/%s: %v", project, dir, err)
				}
			}
		}
		if entries, _ := os.ReadDir(filepath.Join(ws, "shop", "contexts")); len(entries) != 0 {
			t.Fatalf("a project with repositories gets no empty one: %v", entries)
		}
		first := head(t, filepath.Join(ws, "notes", "contexts", "notes"))
		run(t, ws, []string{"shop", "notes"}, "notes")
		if got := head(t, filepath.Join(ws, "notes", "contexts", "notes")); got != first {
			t.Fatalf("a second start changed the repository: %s, want %s", got, first)
		}
	})

	t.Run("workspace of an earlier release", func(t *testing.T) {
		ws := t.TempDir()
		old := commit(t, filepath.Join(ws, "projects", "notes"))
		checkout := commit(t, filepath.Join(ws, ".roots", "shop"))
		for link, target := range map[string]string{
			"projects/shop": filepath.Join(ws, ".roots", "shop"),
			"shop":          filepath.Join(ws, "projects", "shop"),
		} {
			if err := os.Symlink(target, filepath.Join(ws, link)); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			run(t, ws, []string{"shop", "notes"}, "notes")
			if fi, err := os.Lstat(filepath.Join(ws, "shop")); err != nil || !fi.IsDir() {
				t.Fatalf("the link must have become the folder of the project: %v", err)
			}
			if got := head(t, filepath.Join(ws, ".roots", "shop")); got != checkout {
				t.Fatalf("the checkout behind the link changed: %s", got)
			}
			for _, p := range []string{"notes/contexts/notes", "projects/notes"} {
				if got := head(t, filepath.Join(ws, p)); got != old {
					t.Fatalf("%s: history lost: %s, want %s", p, got, old)
				}
			}
		}
	})
}

func TestLegacyRepositoryLinks(t *testing.T) {
	ws := t.TempDir()
	mount := func(p string) gitMount { return gitMount{contextName: p, mountPath: filepath.Join(ws, p)} }
	gms := []gitMount{
		mount("shop/contexts/web"), mount("shop/contexts/lib"), mount("data/contexts/lib"),
		mount("data/contexts/own"), mount("elsewhere"),
	}
	if err := os.MkdirAll(filepath.Join(ws, "projects", "own"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := strings.Join(legacyRepositoryLinks(ws, gms), "; ")
	for range 2 {
		if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if got, err := os.Readlink(filepath.Join(ws, "projects", "web")); err != nil || got != filepath.Join(ws, "shop/contexts/web") {
		t.Fatalf("projects/web -> %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(ws, "projects", "lib")); !os.IsNotExist(err) {
		t.Fatalf("an ambiguous name must have no link: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(ws, "projects", "own")); err != nil || len(entries) != 0 {
		t.Fatalf("an existing folder must stay as it is: %v, %v", entries, err)
	}
}
