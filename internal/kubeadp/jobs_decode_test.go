// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"encoding/json"
	"testing"
)

// The operator used to drop the worker's worktree/branch/model/conversation
// fields on every decode path. The table covers the {job:{...}} wrapper the
// status route returns, the flat {job_id:...} shape, and the tolerant
// fallback (a wrong-typed field must not lose the others).
func TestJobDecodeWorkerFields(t *testing.T) {
	before := TolerantDecodeFallbackCount()

	const (
		wantWorktree       = "/work/j1"
		wantBranch         = "feat/x"
		wantModel          = "claude-sonnet-4"
		wantConv           = "conv-123"
		wantFinished       = "2026-01-02T03:04:05Z"
		wantCommit         = "abc123def456"
		wantCommits0       = "abc123def456"
		wantCommits1       = "789fed654321"
		wantElapsed  int64 = 90
	)

	common := `","finished_at":"` + wantFinished + `","elapsed_seconds":90,"commit":"` + wantCommit + `","commits":["abc123def456","789fed654321"]`

	cases := []struct {
		name     string
		raw      string
		want     Job
		tolerant bool
	}{
		{
			name: "wrapper shape",
			raw:  `{"job":{"job_id":"j1","status":"running","worktree_path":"` + wantWorktree + `","branch":"` + wantBranch + `","model":"` + wantModel + `","conversation_id":"` + wantConv + common + `}}`,
			want: Job{
				JobID: "j1", Status: "running",
				Worktree: wantWorktree, Branch: wantBranch,
				Model: wantModel, ConversationID: wantConv,
				FinishedAt: wantFinished, ElapsedSeconds: wantElapsed,
				Commit: wantCommit, Commits: []string{wantCommits0, wantCommits1},
			},
		},
		{
			name: "flat shape",
			raw:  `{"job_id":"j1","status":"running","worktree_path":"` + wantWorktree + `","branch":"` + wantBranch + `","model":"` + wantModel + `","conversation_id":"` + wantConv + common + `,"unknown_future_field":1}`,
			want: Job{
				JobID: "j1", Status: "running",
				Worktree: wantWorktree, Branch: wantBranch,
				Model: wantModel, ConversationID: wantConv,
				FinishedAt: wantFinished, ElapsedSeconds: wantElapsed,
				Commit: wantCommit, Commits: []string{wantCommits0, wantCommits1},
			},
		},
		{
			name: "tolerant wrong-typed worktree and elapsed",
			raw:  `{"job":{"job_id":"j1","status":"running","worktree_path":{"bad":"object"},"branch":"` + wantBranch + `","model":"` + wantModel + `","conversation_id":"` + wantConv + `","finished_at":"` + wantFinished + `","elapsed_seconds":"not-a-number","commit":"` + wantCommit + `","commits":["abc123def456","789fed654321"]}}`,
			want: Job{
				JobID: "j1", Status: "running",
				// worktree_path and elapsed_seconds are wrong-typed: they become
				// ""/0 and trigger fallbacks; the remaining fields survive.
				Worktree: "", Branch: wantBranch,
				Model: wantModel, ConversationID: wantConv,
				FinishedAt: wantFinished, ElapsedSeconds: 0,
				Commit: wantCommit, Commits: []string{wantCommits0, wantCommits1},
			},
			tolerant: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got Job
			if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if got.JobID != tc.want.JobID || got.Status != tc.want.Status {
				t.Fatalf("core fields = %+v, want JobID=%s Status=%s", got, tc.want.JobID, tc.want.Status)
			}
			if got.Worktree != tc.want.Worktree {
				t.Errorf("Worktree = %q, want %q", got.Worktree, tc.want.Worktree)
			}
			if got.Branch != tc.want.Branch {
				t.Errorf("Branch = %q, want %q", got.Branch, tc.want.Branch)
			}
			if got.Model != tc.want.Model {
				t.Errorf("Model = %q, want %q", got.Model, tc.want.Model)
			}
			if got.ConversationID != tc.want.ConversationID {
				t.Errorf("ConversationID = %q, want %q", got.ConversationID, tc.want.ConversationID)
			}
			if got.FinishedAt != tc.want.FinishedAt {
				t.Errorf("FinishedAt = %q, want %q", got.FinishedAt, tc.want.FinishedAt)
			}
			if got.ElapsedSeconds != tc.want.ElapsedSeconds {
				t.Errorf("ElapsedSeconds = %d, want %d", got.ElapsedSeconds, tc.want.ElapsedSeconds)
			}
			if got.Commit != tc.want.Commit {
				t.Errorf("Commit = %q, want %q", got.Commit, tc.want.Commit)
			}
			if len(got.Commits) != len(tc.want.Commits) {
				t.Fatalf("Commits = %v, want %v", got.Commits, tc.want.Commits)
			}
			for i := range got.Commits {
				if got.Commits[i] != tc.want.Commits[i] {
					t.Errorf("Commits[%d] = %q, want %q", i, got.Commits[i], tc.want.Commits[i])
				}
			}
		})
	}

	if got := TolerantDecodeFallbackCount(); got <= before {
		t.Fatalf("expected TolerantDecodeFallbackCount to increase after the tolerant case (before=%d)", before)
	}
}
