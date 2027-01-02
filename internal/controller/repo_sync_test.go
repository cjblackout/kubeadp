// Copyright Contributors to the kubeadp project

package controller

import (
	"strings"
	"testing"
)

func TestProjectsDir(t *testing.T) {
	if got := ProjectsDir("/workspace"); got != "/workspace/projects" {
		t.Fatalf("ProjectsDir = %q", got)
	}
}

func TestIsRelativeProjectsMount(t *testing.T) {
	cases := []struct {
		workspace, mount string
		want             bool
	}{
		{"/workspace", "/workspace/app", true},      // relative single component
		{"/workspace", "/workspace/app/", true},     // relative single component, trailing slash
		{"/workspace", "/workspace/sub/dir", false}, // deeper relative path
		{"/workspace", "/other/app", false},         // absolute outside workspace
		{"/workspace", "/workspace", false},         // the workspace root itself
		{"/workspace", "/workspace/", false},        // workspace root, trailing slash
	}
	for _, c := range cases {
		if got := isRelativeProjectsMount(c.workspace, c.mount); got != c.want {
			t.Errorf("isRelativeProjectsMount(%q, %q) = %v, want %v", c.workspace, c.mount, got, c.want)
		}
	}
}

func TestPlanRepoSyncLinksRelativeMountsIntoProjectsDir(t *testing.T) {
	plan := planRepoSync("/workspace", []gitMount{
		{contextName: "app", repository: "https://github.com/o/app.git", ref: "main", mountPath: "/workspace/app", depth: 1},
		{contextName: "docs", repository: "https://github.com/o/docs.git", ref: "main", mountPath: "/workspace/docs/sub", depth: 1},
		{contextName: "data", repository: "https://github.com/o/data.git", ref: "main", mountPath: "/data/data", depth: 1},
		{contextName: "sub", repository: "https://github.com/o/sub.git", ref: "main", mountPath: "/workspace/sub", repoPath: "inner", depth: 1},
	})
	got := map[string]string{}
	for _, r := range plan.repos {
		got[r.gm.contextName] = r.link
	}
	for name, want := range map[string]string{
		"app":  "/workspace/projects/app", // relative single component -> projects dir
		"docs": "/workspace/docs/sub",     // deeper relative path -> unchanged
		"data": "/data/data",              // absolute -> unchanged
		"sub":  "/workspace/.repos/sub",   // repoPath -> .repos
	} {
		if got[name] != want {
			t.Errorf("link[%s] = %q, want %q", name, got[name], want)
		}
	}
}

func TestRepoSyncPlanSymlinkScriptCompatLink(t *testing.T) {
	plan := planRepoSync("/workspace", []gitMount{
		{contextName: "app", repository: "https://github.com/o/app.git", ref: "main", mountPath: "/workspace/app", depth: 1},
	})
	script := plan.symlinkScript()
	want := "mkdir -p '/workspace' && ln -sfn '/workspace/projects/app' '/workspace/app'"
	if script != want {
		t.Errorf("symlinkScript = %q, want %q", script, want)
	}
}

func TestValidateRepoSyncRejectsProjectsDir(t *testing.T) {
	err := validateRepoSync("/workspace", []gitMount{
		{contextName: "x", repository: "https://github.com/o/x.git", ref: "main", mountPath: "/workspace/projects", depth: 1},
	})
	if err == nil || !strings.Contains(err.Error(), "projects directory") {
		t.Fatalf("err = %v", err)
	}
}

func TestPlanRepoSyncRendersRecurseSubmodules(t *testing.T) {
	plan := planRepoSync("/workspace", []gitMount{
		{contextName: "with-sub", repository: "https://github.com/o/a.git", ref: "main", mountPath: "/workspace/with-sub", depth: 1, recurseSubmodules: true},
		{contextName: "without-sub", repository: "https://github.com/o/b.git", ref: "main", mountPath: "/workspace/without-sub", depth: 1, recurseSubmodules: false},
	})
	cfg := plan.renderConfig()
	if !strings.Contains(cfg, "recurse_submodules = true") {
		t.Fatalf("expected recurse_submodules = true in config:\n%s", cfg)
	}
	if strings.Count(cfg, "recurse_submodules") != 1 {
		t.Fatalf("expected recurse_submodules to be emitted only when true, got:\n%s", cfg)
	}
}
