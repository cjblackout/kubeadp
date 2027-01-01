// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func sessionCloneTestSession(name, url, ref string) *kubeadpv1alpha1.AgentSession {
	s := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "a"},
			Repo:     &kubeadpv1alpha1.SessionRepo{URL: url},
		},
	}
	if ref != "" {
		s.Spec.Repo.Ref = ref
	}
	return s
}

func TestBuildSessionCloneInitRendering(t *testing.T) {
	s := sessionCloneTestSession("repo-sess", "https://example.org/team/repo.git", "main")
	c := buildSessionCloneInit(s, "ghcr.io/cjblackout/kubeadp:test", "/workspace")

	if c.Name != sessionCloneInitName("repo-sess") {
		t.Fatalf("name = %q, want %q", c.Name, sessionCloneInitName("repo-sess"))
	}
	if c.Image != "ghcr.io/cjblackout/kubeadp:test" {
		t.Fatalf("image = %q", c.Image)
	}
	if len(c.Command) != 3 || c.Command[0] != "sh" || c.Command[1] != "-c" {
		t.Fatalf("command = %v", c.Command)
	}
	env := map[string]string{}
	for _, e := range c.Env {
		env[e.Name] = e.Value
	}
	if env["SESSION_DIR"] != "/workspace/sessions/repo-sess" {
		t.Fatalf("SESSION_DIR = %q", env["SESSION_DIR"])
	}
	if env["REPO_URL"] != "https://example.org/team/repo.git" || env["REPO_REF"] != "main" {
		t.Fatalf("REPO_URL/REPO_REF = %q/%q", env["REPO_URL"], env["REPO_REF"])
	}
	if env["HOME"] != DefaultHomeDir || env["GIT_TERMINAL_PROMPT"] != "0" {
		t.Fatalf("HOME/GIT_TERMINAL_PROMPT = %q/%q", env["HOME"], env["GIT_TERMINAL_PROMPT"])
	}
	if _, has := env["GIT_CONFIG_KEY_0"]; has {
		t.Fatalf("no credential helper expected without a secretRef")
	}
	// Every value is quoted and the URL is protected from option parsing.
	for _, want := range []string{
		`git -c advice.detachedHead=false clone -q --branch "$REPO_REF" -- "$REPO_URL"`,
		`git -c advice.detachedHead=false clone -q -- "$REPO_URL"`,
		`"$SESSION_DIR"`,
		`kubeadp.appliedRef`,
		`kubeadp.appliedUrl`,
	} {
		if !strings.Contains(c.Command[2], want) {
			t.Fatalf("script misses %q\n%s", want, c.Command[2])
		}
	}
	if len(c.VolumeMounts) != 1 || c.VolumeMounts[0].Name != WorkspaceVolumeName || c.VolumeMounts[0].MountPath != "/workspace" {
		t.Fatalf("volume mounts = %+v", c.VolumeMounts)
	}
}

func TestBuildSessionCloneInitSecretEnv(t *testing.T) {
	s := sessionCloneTestSession("repo-sess", "https://example.org/team/repo.git", "")
	s.Spec.Repo.SecretRef = &kubeadpv1alpha1.GitSecretReference{Name: "git-creds"}
	c := buildSessionCloneInit(s, "img", "/workspace")
	var sawUsername, sawPassword, sawHelper, sawHelperValue bool
	for _, e := range c.Env {
		switch e.Name {
		case "GIT_USERNAME", "GIT_PASSWORD":
			if e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil ||
				e.ValueFrom.SecretKeyRef.Name != "git-creds" {
				t.Fatalf("%s = %+v", e.Name, e)
			}
			if e.Name == "GIT_USERNAME" && e.ValueFrom.SecretKeyRef.Key != "username" {
				t.Fatalf("GIT_USERNAME key = %q", e.ValueFrom.SecretKeyRef.Key)
			}
			if e.Name == "GIT_PASSWORD" && e.ValueFrom.SecretKeyRef.Key != "password" {
				t.Fatalf("GIT_PASSWORD key = %q", e.ValueFrom.SecretKeyRef.Key)
			}
			sawUsername, sawPassword = true, true
		case "GIT_CONFIG_KEY_0":
			sawHelper = e.Value == "credential.helper"
		case "GIT_CONFIG_VALUE_0":
			sawHelperValue = strings.Contains(e.Value, "GIT_USERNAME") && strings.Contains(e.Value, "GIT_PASSWORD")
		}
	}
	if !sawUsername || !sawPassword || !sawHelper || !sawHelperValue {
		t.Fatalf("credential env incomplete: username=%v password=%v helper=%v helperValue=%v",
			sawUsername, sawPassword, sawHelper, sawHelperValue)
	}
	if strings.Contains(c.Command[2], "git-creds") {
		t.Fatalf("the script must not embed the secret name's value")
	}
}

// ---------------------------------------------------------------------------
// The script itself, executed in a temporary folder against real local git
// repositories.
// ---------------------------------------------------------------------------

// gitEnv gives git a private home and an identity.
func gitEnv(t *testing.T) []string {
	t.Helper()
	return []string{
		"HOME=" + t.TempDir(),
		"PATH=" + os.Getenv("PATH"),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.org",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.org",
	}
}

// runGit runs a git command in dir with a git home and identity.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// makeRemoteBare creates a bare repository with a commit on main (cloned
// through a working copy named <name>-work) and returns its path.
func makeRemoteBare(t *testing.T, dir, name, file string) string {
	t.Helper()
	bare := filepath.Join(dir, name)
	work := filepath.Join(dir, name+"-work")
	runGit(t, dir, "init", "-q", "--bare", "--initial-branch=main", bare)
	runGit(t, dir, "clone", "-q", bare, work)
	writeFile(t, filepath.Join(work, file), "content of "+name+"\n")
	runGit(t, work, "add", file)
	runGit(t, work, "commit", "-qm", "c1")
	runGit(t, work, "push", "-q", "origin", "main")
	return bare
}

// pushBranch adds a commit on a new branch of the bare repository and pushes it.
func pushBranch(t *testing.T, work, branch, file string) {
	t.Helper()
	runGit(t, work, "checkout", "-qb", branch)
	writeFile(t, filepath.Join(work, file), "content of "+branch+"\n")
	runGit(t, work, "add", file)
	runGit(t, work, "commit", "-qm", "c-"+branch)
	runGit(t, work, "push", "-q", "origin", branch)
	runGit(t, work, "checkout", "-q", "main")
}

// runCloneScript executes the rendered init script with the given env vars
// (SESSION_DIR, REPO_URL, REPO_REF and optionally the credential helper).
func runCloneScript(t *testing.T, env map[string]string, cwd, script string) error {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = cwd
	cmd.Env = append(gitEnv(t), envToEnv(env)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("script: %v\n%s", err, out)
	}
	return nil
}

func envToEnv(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	return out
}

func cloneEnv(workdir, url, ref string) map[string]string {
	return map[string]string{"SESSION_DIR": workdir, "REPO_URL": url, "REPO_REF": ref}
}

// siblings lists the names of the entries next to the workdir.
func siblings(t *testing.T, workdir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(workdir))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func headOf(t *testing.T, workdir string) string {
	t.Helper()
	return runGit(t, workdir, "rev-parse", "HEAD")
}

// readNote returns the note file next to the workdir ("" when absent).
func readNote(t *testing.T, workdir string) string {
	t.Helper()
	b, err := os.ReadFile(workdir + "." + sessionCloneNoteFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// renderedCloneScript returns the script of a rendered init container.
func renderedCloneScript(t *testing.T) string {
	t.Helper()
	c := buildSessionCloneInit(sessionCloneTestSession("s", "https://example.org/r.git", ""), "img", "/workspace")
	return c.Command[2]
}

// keptDir finds the .kept folder next to the workdir (exactly one expected).
func keptDir(t *testing.T, workdir string) string {
	t.Helper()
	var kept []string
	for _, name := range siblings(t, workdir) {
		if strings.HasPrefix(name, filepath.Base(workdir)+".kept.") {
			kept = append(kept, name)
		}
	}
	if len(kept) != 1 {
		t.Fatalf("found %d kept folders, want 1: %v", len(kept), kept)
	}
	return filepath.Join(filepath.Dir(workdir), kept[0])
}

func TestSessionCloneScriptFirstClone(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")

	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, renderedCloneScript(t)); err != nil {
		t.Fatal(err)
	}
	if note := readNote(t, workdir); note != "" {
		t.Fatalf("note = %q, want none", note)
	}
	if _, err := os.Stat(filepath.Join(workdir, ".git")); err != nil {
		t.Fatalf("no clone: %v", err)
	}
	if got := runGit(t, workdir, "config", "--get", "kubeadp.appliedRef"); got != "" {
		t.Fatalf("appliedRef = %q, want empty", got)
	}
}

func TestSessionCloneScriptNoChangeIsANoOp(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	env := cloneEnv(workdir, remote, "")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, env, dir, script); err != nil {
		t.Fatal(err)
	}
	// An untracked file the session added, then a marker newer than it.
	writeFile(t, filepath.Join(workdir, "scratch.txt"), "work")
	marker := filepath.Join(dir, "marker")
	writeFile(t, marker, "m")
	time.Sleep(20 * time.Millisecond)

	if err := runCloneScript(t, env, dir, script); err != nil {
		t.Fatal(err)
	}
	if note := readNote(t, workdir); note != "" {
		t.Fatalf("note = %q, want none", note)
	}
	out, err := exec.Command("find", workdir, "-newer", marker).CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "" {
		t.Fatalf("a no-op touched files:\n%s", got)
	}
}

func TestSessionCloneScriptChangedUrlKeepsTheOldClone(t *testing.T) {
	dir := t.TempDir()
	remoteA := makeRemoteBare(t, dir, "a.git", "a.txt")
	remoteB := makeRemoteBare(t, dir, "b.git", "b.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remoteA, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	if err := runCloneScript(t, cloneEnv(workdir, remoteB, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	kept := keptDir(t, workdir)
	if _, err := os.Stat(filepath.Join(kept, "a.txt")); err != nil {
		t.Fatalf("the kept clone lost its content: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workdir, "b.txt")); err != nil {
		t.Fatalf("the new clone is missing: %v", err)
	}
	if headOf(t, kept) == headOf(t, workdir) {
		t.Fatalf("kept and new clones share HEAD")
	}
	note := readNote(t, workdir)
	if !strings.HasPrefix(note, "moved-aside ") || !strings.Contains(note, kept) || !strings.Contains(note, remoteA) {
		t.Fatalf("note = %q, want moved-aside naming %s and %s", note, kept, remoteA)
	}
	// A further start of the same repository is a no-op: the note survives.
	if err := runCloneScript(t, cloneEnv(workdir, remoteB, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := readNote(t, workdir); got != note {
		t.Fatalf("note changed on a no-op: %q -> %q", note, got)
	}
}

func TestSessionCloneScriptSafeRefSwitch(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	work := filepath.Join(dir, "remote.git-work")
	pushBranch(t, work, "feat", "f.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remote, "main"), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, workdir, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Fatalf("HEAD = %q", got)
	}
	if err := runCloneScript(t, cloneEnv(workdir, remote, "feat"), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, workdir, "rev-parse", "--abbrev-ref", "HEAD"); got != "feat" {
		t.Fatalf("HEAD = %q, want feat", got)
	}
	if got := runGit(t, workdir, "config", "--get", "kubeadp.appliedRef"); got != "feat" {
		t.Fatalf("appliedRef = %q, want feat", got)
	}
	if note := readNote(t, workdir); note != "ref-applied feat" {
		t.Fatalf("note = %q, want %q", note, "ref-applied feat")
	}
}

func TestSessionCloneScriptBlockedByUncommittedChanges(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	work := filepath.Join(dir, "remote.git-work")
	pushBranch(t, work, "feat", "f.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remote, "main"), dir, script); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(workdir, "a.txt"), "dirty")
	before := headOf(t, workdir)

	if err := runCloneScript(t, cloneEnv(workdir, remote, "feat"), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := headOf(t, workdir); got != before {
		t.Fatalf("the checkout changed: %q -> %q", before, got)
	}
	if got := runGit(t, workdir, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
		t.Fatalf("branch = %q, want main", got)
	}
	note := readNote(t, workdir)
	if !strings.HasPrefix(note, "ref-blocked feat: uncommitted changes or untracked files") ||
		!strings.Contains(note, "way out:") {
		t.Fatalf("note = %q", note)
	}
}

func TestSessionCloneScriptBlockedByUnpushedCommits(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	work := filepath.Join(dir, "remote.git-work")
	pushBranch(t, work, "feat", "f.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remote, "main"), dir, script); err != nil {
		t.Fatal(err)
	}
	runGit(t, workdir, "commit", "-q", "--allow-empty", "-m", "local only")
	before := headOf(t, workdir)

	if err := runCloneScript(t, cloneEnv(workdir, remote, "feat"), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := headOf(t, workdir); got != before {
		t.Fatalf("the checkout changed: %q -> %q", before, got)
	}
	note := readNote(t, workdir)
	if !strings.Contains(note, "ref-blocked feat: ") || !strings.Contains(note, "commits that no remote branch has") {
		t.Fatalf("note = %q", note)
	}
}

// The moved-aside record of a changed url survives the later notes of a ref
// change: the kept folder keeps existing, so the condition keeps naming it.
func TestSessionCloneScriptMovedAsideSurvivesRefNotes(t *testing.T) {
	dir := t.TempDir()
	remoteA := makeRemoteBare(t, dir, "a.git", "a.txt")
	workA := filepath.Join(dir, "a.git-work")
	pushBranch(t, workA, "feat", "f.txt")
	remoteB := makeRemoteBare(t, dir, "b.git", "b.txt")
	workB := filepath.Join(dir, "b.git-work")
	pushBranch(t, workB, "feat", "f.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remoteA, "main"), dir, script); err != nil {
		t.Fatal(err)
	}
	if err := runCloneScript(t, cloneEnv(workdir, remoteB, "main"), dir, script); err != nil {
		t.Fatal(err)
	}
	kept := keptDir(t, workdir)
	movedNote := readNote(t, workdir)
	if !strings.HasPrefix(movedNote, "moved-aside ") {
		t.Fatalf("note = %q, want moved-aside", movedNote)
	}

	// A blocked ref change keeps the moved-aside record.
	writeFile(t, filepath.Join(workdir, "b.txt"), "dirty")
	if err := runCloneScript(t, cloneEnv(workdir, remoteB, "feat"), dir, script); err != nil {
		t.Fatal(err)
	}
	note := readNote(t, workdir)
	if !strings.HasPrefix(note, "moved-aside ") || !strings.Contains(note, kept) ||
		!strings.Contains(note, "ref-blocked feat: ") {
		t.Fatalf("note = %q, want moved-aside and ref-blocked", note)
	}

	// The later applied ref change keeps it too.
	if out := runGit(t, workdir, "checkout", "-q", "--", "b.txt"); out != "" {
		t.Fatal(out)
	}
	if err := runCloneScript(t, cloneEnv(workdir, remoteB, "feat"), dir, script); err != nil {
		t.Fatal(err)
	}
	feat := runGit(t, workB, "rev-parse", "refs/heads/feat")
	if got := headOf(t, workdir); got != feat {
		t.Fatalf("the ref was not switched: %q, want %q", got, feat)
	}
	note = readNote(t, workdir)
	if !strings.HasPrefix(note, "moved-aside ") || !strings.Contains(note, kept) ||
		!strings.Contains(note, "ref-applied feat") {
		t.Fatalf("note = %q, want moved-aside and ref-applied", note)
	}
}

// A workdir with .git that is still comparable to the spec is only compared,
// never repaired: a damaged comparable clone is left alone (a clone cut off
// in the middle cannot reach the workdir, the fresh clone is moved in).
func TestSessionCloneScriptDamagedComparableCloneIsUntouched(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	// Cut the clone off in the middle: the branch ref is lost.
	if err := os.Remove(filepath.Join(workdir, ".git", "refs", "heads", "main")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", workdir, "rev-parse", "-q", "--verify", "HEAD^{commit}").CombinedOutput(); err == nil {
		t.Fatalf("test setup: the clone is still healthy:\n%s", out)
	}
	writeFile(t, filepath.Join(workdir, "scratch.txt"), "work")

	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workdir, "a.txt")); err != nil {
		t.Fatalf("the workdir lost its content: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workdir, "scratch.txt")); err != nil {
		t.Fatalf("the workdir lost its work: %v", err)
	}
	if got := runGit(t, workdir, "config", "--get", "kubeadp.appliedRef"); got != "" {
		t.Fatalf("appliedRef = %q, want unchanged (empty)", got)
	}
	if note := readNote(t, workdir); note != "" {
		t.Fatalf("note = %q, want none", note)
	}
	for _, name := range siblings(t, workdir) {
		if strings.Contains(name, ".broken.") || strings.Contains(name, ".kept.") {
			t.Fatalf("the workdir was moved aside: %s", name)
		}
	}
}

// A checkout whose HEAD has no commit yet (an orphan branch) with valid work
// in it is comparable while the marker matches and is left alone; the marker
// records the requested ref, not the branch name.
func TestSessionCloneScriptOrphanHeadIsUntouched(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	runGit(t, workdir, "checkout", "-q", "--orphan", "wip")
	writeFile(t, filepath.Join(workdir, "wip.txt"), "work")

	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workdir, "wip.txt")); err != nil {
		t.Fatalf("the workdir lost its work: %v", err)
	}
	// symbolic-ref, not rev-parse --abbrev-ref: an unborn HEAD has no
	// commit to resolve, and only symbolic-ref names the branch for it.
	if got := runGit(t, workdir, "symbolic-ref", "--quiet", "--short", "HEAD"); got != "wip" {
		t.Fatalf("HEAD = %q, want the untouched orphan branch wip", got)
	}
	if got := runGit(t, workdir, "config", "--get", "kubeadp.appliedRef"); got != "" {
		t.Fatalf("appliedRef = %q, want unchanged (empty)", got)
	}
	if note := readNote(t, workdir); note != "" {
		t.Fatalf("note = %q, want none", note)
	}
}

func TestSessionCloneScriptLegacyCloneWithoutAppliedRef(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	runGit(t, workdir, "config", "--unset", "kubeadp.appliedUrl")
	runGit(t, workdir, "config", "--unset", "kubeadp.appliedRef") // a clone from before the marker existed
	before := headOf(t, workdir)

	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := headOf(t, workdir); got != before {
		t.Fatalf("the legacy clone was touched: %q -> %q", before, got)
	}
	if note := readNote(t, workdir); note != "" {
		t.Fatalf("note = %q, want none", note)
	}
}

// A clone made by 2026.12.x has no kubeadp.appliedRef. The first start after
// the upgrade records the requested ref and touches nothing: nobody changed
// anything, so there is neither a switch (a clean session on its own pushed
// work branch) nor a blocked note (a session with open changes).
func TestSessionCloneScriptLegacyCloneWithSetRef(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	work := filepath.Join(dir, "remote.git-work")
	pushBranch(t, work, "feat", "f.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remote, "main"), dir, script); err != nil {
		t.Fatal(err)
	}
	// A clone from before the marker existed, with the session on its own
	// pushed work branch.
	runGit(t, workdir, "config", "--unset", "kubeadp.appliedUrl")
	runGit(t, workdir, "config", "--unset", "kubeadp.appliedRef")
	runGit(t, workdir, "checkout", "-q", "feat")
	before := headOf(t, workdir)

	if err := runCloneScript(t, cloneEnv(workdir, remote, "main"), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := headOf(t, workdir); got != before {
		t.Fatalf("the legacy clone was switched: %q -> %q", before, got)
	}
	if got := runGit(t, workdir, "config", "--get", "kubeadp.appliedRef"); got != "main" {
		t.Fatalf("appliedRef = %q, want the recorded spec ref main", got)
	}
	if note := readNote(t, workdir); note != "" {
		t.Fatalf("note = %q, want none", note)
	}

	// A legacy session with open changes is not reported blocked either.
	runGit(t, workdir, "config", "--unset", "kubeadp.appliedUrl")
	runGit(t, workdir, "config", "--unset", "kubeadp.appliedRef")
	writeFile(t, filepath.Join(workdir, "a.txt"), "dirty")
	if err := runCloneScript(t, cloneEnv(workdir, remote, "main"), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := headOf(t, workdir); got != before {
		t.Fatalf("the legacy clone was switched: %q -> %q", before, got)
	}
	if note := readNote(t, workdir); note != "" {
		t.Fatalf("note = %q, want none", note)
	}
}

// A ref switch resets the local branch of the checked-out ref. The check must
// cover that branch, not only HEAD: a local branch with commits no remote
// branch has blocks the switch, for a set ref and for the default branch.
func TestSessionCloneScriptBlockedByUnpushedTargetBranch(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	work := filepath.Join(dir, "remote.git-work")
	pushBranch(t, work, "feat", "f.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remote, "main"), dir, script); err != nil {
		t.Fatal(err)
	}
	// A local branch with the target name that has a commit no remote has.
	runGit(t, workdir, "checkout", "-qb", "work")
	runGit(t, workdir, "commit", "-q", "--allow-empty", "-m", "local only")
	runGit(t, workdir, "branch", "-m", "work", "feat")
	runGit(t, workdir, "checkout", "-q", "main")
	localFeat := runGit(t, workdir, "rev-parse", "refs/heads/feat")
	before := headOf(t, workdir)

	if err := runCloneScript(t, cloneEnv(workdir, remote, "feat"), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := headOf(t, workdir); got != before {
		t.Fatalf("the checkout changed: %q -> %q", before, got)
	}
	if got := runGit(t, workdir, "rev-parse", "refs/heads/feat"); got != localFeat {
		t.Fatalf("the local branch feat was reset: %q, want %q", got, localFeat)
	}
	note := readNote(t, workdir)
	if !strings.Contains(note, "ref-blocked feat: ") ||
		!strings.Contains(note, "the local branch feat has commits that no remote branch has") ||
		!strings.Contains(note, "way out:") {
		t.Fatalf("note = %q", note)
	}

	// The default branch is the reset target when no ref is set: HEAD stays
	// on a clean pushed branch while the local default branch has a commit
	// no remote has. The local feat still carries the part-one commit, so
	// reset it to the pushed tip first: HEAD must be clean for the target
	// branch check to be the one that fires.
	runGit(t, workdir, "checkout", "-q", "feat")
	runGit(t, workdir, "reset", "-q", "--hard", "refs/remotes/origin/feat")
	runGit(t, workdir, "checkout", "-q", "main")
	runGit(t, workdir, "commit", "-q", "--allow-empty", "-m", "local only on main")
	localMain := runGit(t, workdir, "rev-parse", "refs/heads/main")
	runGit(t, workdir, "checkout", "-q", "feat")
	before = headOf(t, workdir)

	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := headOf(t, workdir); got != before {
		t.Fatalf("the checkout changed: %q -> %q", before, got)
	}
	if got := runGit(t, workdir, "rev-parse", "refs/heads/main"); got != localMain {
		t.Fatalf("the local branch main was reset: %q, want %q", got, localMain)
	}
	note = readNote(t, workdir)
	if !strings.Contains(note, "ref-blocked : ") ||
		!strings.Contains(note, "the local branch main has commits that no remote branch has") {
		t.Fatalf("note = %q", note)
	}
}

// A changed address is cloned before the old workdir is moved aside: when
// the clone fails the session keeps its workdir, and the note of an earlier
// moved-aside survives every retry.
func TestSessionCloneScriptFailedCloneKeepsTheWorkdir(t *testing.T) {
	dir := t.TempDir()
	remoteA := makeRemoteBare(t, dir, "a.git", "a.txt")
	remoteB := makeRemoteBare(t, dir, "b.git", "b.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remoteA, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing", "nope.git")

	if err := runCloneScript(t, cloneEnv(workdir, missing, ""), dir, script); err == nil {
		t.Fatal("a clone of a missing repository must fail")
	}
	if _, err := os.Stat(filepath.Join(workdir, "a.txt")); err != nil {
		t.Fatalf("the failed clone left the session without its workdir: %v", err)
	}
	if note := readNote(t, workdir); note != "" {
		t.Fatalf("note = %q, want none", note)
	}
	for _, name := range siblings(t, workdir) {
		if strings.Contains(name, ".broken.") || strings.Contains(name, ".kept.") || strings.HasSuffix(name, ".tmp") {
			t.Fatalf("a failed clone left %s behind", name)
		}
	}

	// The next start with a working address does the move.
	if err := runCloneScript(t, cloneEnv(workdir, remoteB, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	kept := keptDir(t, workdir)
	if _, err := os.Stat(filepath.Join(kept, "a.txt")); err != nil {
		t.Fatalf("the kept clone lost its content: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workdir, "b.txt")); err != nil {
		t.Fatalf("the new clone is missing: %v", err)
	}
	note := readNote(t, workdir)
	if !strings.HasPrefix(note, "moved-aside ") || !strings.Contains(note, kept) || !strings.Contains(note, remoteA) {
		t.Fatalf("note = %q", note)
	}

	// A later failed retry keeps both the workdir and the note.
	if err := runCloneScript(t, cloneEnv(workdir, missing, ""), dir, script); err == nil {
		t.Fatal("a clone of a missing repository must fail")
	}
	if _, err := os.Stat(filepath.Join(workdir, "b.txt")); err != nil {
		t.Fatalf("the retry left the session without its workdir: %v", err)
	}
	if got := readNote(t, workdir); got != note {
		t.Fatalf("the note did not survive the retry: %q -> %q", note, got)
	}
}

// An address can carry credentials as a user part (http(s) addresses of
// private repositories); it must never reach the note that conditions and
// events are built from.
func TestSessionCloneScriptCredentialsStrippedFromNote(t *testing.T) {
	dir := t.TempDir()
	remoteA := makeRemoteBare(t, dir, "a.git", "a.txt")
	remoteB := makeRemoteBare(t, dir, "b.git", "b.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remoteA, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	// The recorded address carries a user part.
	runGit(t, workdir, "config", "kubeadp.appliedUrl", "file://user:token@"+remoteA)

	if err := runCloneScript(t, cloneEnv(workdir, remoteB, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	note := readNote(t, workdir)
	for _, secret := range []string{"user:token@", "user", "token"} {
		if strings.Contains(note, secret) {
			t.Fatalf("note = %q carries the credentials of the old address", note)
		}
	}
	if !strings.Contains(note, keptDir(t, workdir)) {
		t.Fatalf("note = %q does not name the kept folder", note)
	}
}

func TestSessionCloneScriptTwoSessionsAreIndependent(t *testing.T) {
	dir := t.TempDir()
	remoteA := makeRemoteBare(t, dir, "a.git", "a.txt")
	remoteB := makeRemoteBare(t, dir, "b.git", "b.txt")
	s1 := filepath.Join(dir, "ws", "sessions", "s1")
	s2 := filepath.Join(dir, "ws", "sessions", "s2")
	script := renderedCloneScript(t)

	for _, w := range []string{s1, s2} {
		if err := runCloneScript(t, cloneEnv(w, remoteA, ""), dir, script); err != nil {
			t.Fatal(err)
		}
	}
	if err := runCloneScript(t, cloneEnv(s1, remoteB, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s1, "b.txt")); err != nil {
		t.Fatalf("s1 did not change: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s2, "a.txt")); err != nil {
		t.Fatalf("s2 changed with s1: %v", err)
	}
	if note := readNote(t, s2); note != "" {
		t.Fatalf("s2 has a note: %q", note)
	}
	for _, name := range siblings(t, s2) {
		if strings.HasPrefix(name, "s2.kept.") {
			t.Fatalf("s2 was moved aside: %s", name)
		}
	}
}

func TestSessionCloneScriptDashUrl(t *testing.T) {
	dir := t.TempDir()
	// A repository whose name starts with a dash, cloned by a relative URL.
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	dash := filepath.Join(dir, "-dash-repo.git")
	runGit(t, dir, "clone", "-q", "--", remote, dash)
	workdir := filepath.Join(dir, "ws", "sessions", "s1")

	if err := runCloneScript(t, cloneEnv(workdir, "-dash-repo.git", ""), dir, renderedCloneScript(t)); err != nil {
		t.Fatalf("a dash URL must not be read as a git option: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workdir, ".git")); err != nil {
		t.Fatalf("no clone: %v", err)
	}
}

func TestSessionCloneScriptCredentialsNeverLandInConfig(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")

	env := cloneEnv(workdir, remote, "")
	env["GIT_USERNAME"] = "someuser"
	env["GIT_PASSWORD"] = "somepass"
	env["GIT_CONFIG_COUNT"] = "1"
	env["GIT_CONFIG_KEY_0"] = "credential.helper"
	env["GIT_CONFIG_VALUE_0"] = `!f() { test "$1" = get && echo "username=$GIT_USERNAME" && echo "password=$GIT_PASSWORD"; }; f`
	if err := runCloneScript(t, env, dir, renderedCloneScript(t)); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(workdir, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"someuser", "somepass", "credential"} {
		if strings.Contains(string(config), secret) {
			t.Fatalf(".git/config contains %q:\n%s", secret, config)
		}
	}
}

// A session may point origin at a fork: the setting did not change, so the
// workdir stays where it is.
func TestSessionCloneScriptOwnOriginIsNoChange(t *testing.T) {
	dir := t.TempDir()
	remote := makeRemoteBare(t, dir, "remote.git", "a.txt")
	fork := makeRemoteBare(t, dir, "fork.git", "b.txt")
	workdir := filepath.Join(dir, "ws", "sessions", "s1")
	script := renderedCloneScript(t)

	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	runGit(t, workdir, "remote", "set-url", "origin", fork)
	before := siblings(t, workdir)
	if err := runCloneScript(t, cloneEnv(workdir, remote, ""), dir, script); err != nil {
		t.Fatal(err)
	}
	if got := runGit(t, workdir, "config", "--get", "remote.origin.url"); got != fork {
		t.Fatalf("origin = %q, want the fork %q", got, fork)
	}
	if after := siblings(t, workdir); len(after) != len(before) {
		t.Fatalf("the workdir was moved: %v, before %v", after, before)
	}
}

// The init containers of sessions use the agent image, so they follow the pull
// policy of the chart like every other container of the pod.
func TestSessionInitContainersFollowThePullPolicy(t *testing.T) {
	t.Cleanup(func() { SetDefaultKubeadpImage(""); SetDefaultKubeadpImagePullPolicy("") })
	const image = "registry.example.org/kubeadp-agent:v1"
	SetDefaultKubeadpImage(image)
	SetDefaultKubeadpImagePullPolicy(corev1.PullAlways)

	session := sessionCloneTestSession("s", "https://example.org/team/repo.git", "main")
	for _, c := range []corev1.Container{
		buildSessionCloneInit(session, image, "/workspace"),
		buildClearStaleLocksInit(image, "/workspace", nil),
	} {
		if c.ImagePullPolicy != corev1.PullAlways {
			t.Errorf("%s: pull policy = %q, want %q", c.Name, c.ImagePullPolicy, corev1.PullAlways)
		}
	}
}
