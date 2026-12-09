// Copyright Contributors to the kubeadp project

package kubeadp_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// TestLiveWorkerContract runs the client against a REAL kubeadp-agent worker and asserts that what it
// decodes is not silently empty. The fake worker is written to match the client, so it cannot catch a
// client that decodes a shape the real worker never sends (the client decodes leniently).
//
// Opt-in: KUBEADP_LIVE_WORKER_URL (for example a port-forward of an Agent's Service), KUBEADP_LIVE_TOKEN
// (the Agent's api-token) and KUBEADP_LIVE_JOB, the id of a finished job whose worktree holds at least
// one file.
func TestLiveWorkerContract(t *testing.T) {
	url, token, job := os.Getenv("KUBEADP_LIVE_WORKER_URL"), os.Getenv("KUBEADP_LIVE_TOKEN"), os.Getenv("KUBEADP_LIVE_JOB")
	if url == "" || job == "" {
		t.Skip("set KUBEADP_LIVE_WORKER_URL, KUBEADP_LIVE_TOKEN and KUBEADP_LIVE_JOB to run against a real worker")
	}
	c, err := kubeadp.New(url, token)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	got, err := c.Get(ctx, job)
	if err != nil || got.JobID != job || got.Status == "" || got.Engine == "" || got.Project == "" {
		t.Errorf("Get: %+v, %v", got, err)
	}
	list, err := c.List(ctx, kubeadp.ListFilter{})
	if err != nil || len(list) == 0 || list[0].JobID == "" || list[0].Status == "" {
		t.Errorf("List: %d entries, %v", len(list), err)
	}
	res, err := c.Result(ctx, job)
	if err != nil || res.Status == "" || res.Response == "" {
		t.Errorf("Result: %+v, %v", res, err)
	}
	files, err := c.Files(ctx, job, "", nil)
	if err != nil || len(files) == 0 || files[0].Name == "" || files[0].Type == "" {
		t.Errorf("Files: %+v, %v", files, err)
	}
	for _, f := range files {
		if f.Type == "f" {
			out, err := c.Cat(ctx, job, f.Name, "", nil)
			if err != nil || out == "" || strings.HasPrefix(out, `{"stdout_lines"`) {
				t.Errorf("Cat %s: %q, %v", f.Name, out, err)
			}
			break
		}
	}
	if _, err := c.Diff(ctx, job, true); err != nil {
		t.Errorf("Diff: %v", err)
	}
	if _, err := c.Todo(ctx, job); err != nil {
		t.Errorf("Todo: %v", err)
	}
	if log, _, err := c.Log(ctx, job, 0); err != nil || strings.TrimSpace(log) == "" {
		t.Errorf("Log: %q, %v", log, err)
	}
	info, err := c.Info(ctx)
	if err != nil || len(info.Server) == 0 || len(info.Config) == 0 {
		t.Errorf("Info: %+v, %v", info, err)
	}
	projects, err := c.Projects(ctx)
	if err != nil || len(projects) == 0 || projects[0].Name == "" {
		t.Errorf("Projects: %+v, %v", projects, err)
	}
	caps, err := c.Capabilities(ctx)
	if err != nil || (len(caps.Capabilities) == 0 && len(caps.Engines) == 0) {
		t.Errorf("Capabilities: %+v, %v", caps, err)
	}
	// Models and Quota ask the antigravity engine, which needs a login on the worker: informational only.
	if _, err := c.Models(ctx); err != nil {
		t.Logf("Models (needs an antigravity login on the worker): %v", err)
	}
	if _, err := c.RemoteControlStatus(ctx); err != nil {
		t.Errorf("RemoteControlStatus: %v", err)
	}
	if _, err := c.AuthStatus(ctx); err != nil {
		t.Errorf("AuthStatus: %v", err)
	}
	if err := c.Readyz(ctx); err != nil {
		t.Errorf("Readyz: %v", err)
	}
}
