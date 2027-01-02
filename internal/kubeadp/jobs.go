// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
)

const (
	// DefaultLogLimit is the default per-request byte cap for log portion reads.
	DefaultLogLimit = 256 * 1024
	// MaxLogLimit is the upper bound for log portion reads (matches the 4 MiB response limit).
	MaxLogLimit = 4 * 1024 * 1024
)

// TolerantDecodeFallbacks counts per-field JSON decode fallbacks across Job and ServerInfo.
var TolerantDecodeFallbacks atomic.Uint64

// TolerantDecodeFallbackCount returns the cumulative number of tolerant decode fallbacks.
func TolerantDecodeFallbackCount() uint64 { return TolerantDecodeFallbacks.Load() }

// decodeTolerantFields decodes each present non-null key independently so one
// schema-mismatched field does not break decoding of the rest of the object.
func decodeTolerantFields(src map[string]json.RawMessage, fields map[string]any) {
	for k, dst := range fields {
		raw, ok := src[k]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			continue
		}
		if json.Unmarshal(raw, dst) != nil {
			TolerantDecodeFallbacks.Add(1)
		}
	}
}

func decodeTolerantPtr[T any](src map[string]json.RawMessage, key string, dst **T) {
	raw, ok := src[key]
	if !ok || len(raw) == 0 || string(raw) == "null" {
		return
	}
	var v T
	if json.Unmarshal(raw, &v) == nil {
		*dst = &v
	} else {
		TolerantDecodeFallbacks.Add(1)
	}
}

// JobLiveness reports live process-health signals for a running job.
type JobLiveness struct {
	// PIDAlive reports whether the recorded engine PID is currently alive.
	PIDAlive *bool `json:"pid_alive,omitempty"`
	// PIDStartTimeMatch reports whether the PID start time still matches the job's recorded process.
	PIDStartTimeMatch *bool `json:"pid_start_time_match,omitempty"`
	// LastActivityAt is the RFC3339 timestamp of the last observed output or status event.
	LastActivityAt string `json:"last_activity_at,omitempty"`
	// HasBusyChild reports whether the engine currently has an active tool/child subprocess.
	HasBusyChild *bool `json:"busy_child,omitempty"`
	// ChildCount is the number of live child processes under the job's process group.
	ChildCount *int32 `json:"child_count,omitempty"`
	// Compacting reports whether the engine is currently running context compaction.
	Compacting bool `json:"compacting,omitempty"`
}

// QueuedMessage describes an A2A or user message waiting for delivery to a job.
type QueuedMessage struct {
	MessageID string `json:"message_id"`
	QueuedAt  int64  `json:"queued_at"`
}

// DeliveredMessage records when a message was delivered to a job and on which channel.
type DeliveredMessage struct {
	Channel string `json:"channel"`
	At      int64  `json:"at"`
}

// JobContexts carries inline files, git repositories, and URLs to materialize in a job worktree.
type JobContexts struct {
	Files        []ContextFile       `json:"files,omitempty"`
	Repositories []ContextRepository `json:"repositories,omitempty"`
	URLs         []ContextURL        `json:"urls,omitempty"`
}

// ContextFile is an inline file materialized into a job worktree.
type ContextFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    *int32 `json:"mode,omitempty"`
}

// ContextRepository is a git repository cloned into a job worktree.
type ContextRepository struct {
	Path         string `json:"path"`
	URL          string `json:"url"`
	GitRef       string `json:"git_ref,omitempty"`
	Subpath      string `json:"subpath,omitempty"`
	Submodules   bool   `json:"submodules,omitempty"`
	Authenticate bool   `json:"authenticate,omitempty"`
}

// ContextURL is a remote resource fetched into a job worktree.
type ContextURL struct {
	Path           string            `json:"path"`
	URL            string            `json:"url"`
	Headers        map[string]string `json:"headers,omitempty"`
	Insecure       bool              `json:"insecure,omitempty"`
	TimeoutSeconds *int32            `json:"timeout_seconds,omitempty"`
	Mode           *int32            `json:"mode,omitempty"`
}

// Paths returns all target relative paths across Files, Repositories, and URLs.
func (c *JobContexts) Paths() []string {
	var paths []string
	for _, f := range c.Files {
		paths = append(paths, f.Path)
	}
	for _, r := range c.Repositories {
		paths = append(paths, r.Path)
	}
	for _, u := range c.URLs {
		paths = append(paths, u.Path)
	}
	return paths
}

// StartRequest is the request body for POST /api/v1/jobs.
type StartRequest struct {
	// Project is the registered project name on the worker.
	Project string `json:"project"`
	// Prompt is the initial user instruction for the job.
	Prompt string `json:"prompt"`
	// IdempotencyKey deduplicates retries of the same job submission.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// GitRef is the branch, tag, or commit to check out for the job worktree.
	GitRef string `json:"git_ref,omitempty"`
	// Model overrides the worker's default model for this job.
	Model string `json:"model,omitempty"`
	// Effort overrides the reasoning effort level for this job.
	Effort string `json:"effort,omitempty"`
	// Sandbox requests sandboxed execution for the job.
	Sandbox bool `json:"sandbox,omitempty"`
	// AddDirs lists additional directories exposed to the engine.
	AddDirs []string `json:"add_dirs,omitempty"`
	// Plan runs the engine in plan-only mode when supported.
	Plan bool `json:"plan,omitempty"`
	// PrintTimeout bounds non-interactive print execution.
	PrintTimeout string `json:"print_timeout,omitempty"`
	// Hindsight selects the hindsight memory mode for the job.
	Hindsight string `json:"hindsight,omitempty"`
	// HindsightBank overrides the hindsight memory bank name.
	HindsightBank string `json:"hindsight_bank,omitempty"`
	// HindsightQuery supplies an initial recall query for hindsight memory.
	HindsightQuery string `json:"hindsight_query,omitempty"`
	// Proxy overrides the outbound HTTP proxy URL for the job.
	Proxy string `json:"proxy,omitempty"`
	// FromWorktree seeds the job worktree from an existing job's worktree.
	FromWorktree string `json:"from_worktree,omitempty"`
	// ReviewOf marks this job as a review of the referenced job ID.
	ReviewOf string `json:"review_of,omitempty"`
	// FromPatchContent applies a unified diff patch before starting the job.
	FromPatchContent string `json:"from_patch_content,omitempty"`
	// MaxRuntime bounds the total wall-clock duration of the job.
	MaxRuntime string `json:"max_runtime,omitempty"`
	// Engine overrides the engine name when the worker hosts multiple engines.
	Engine string `json:"engine,omitempty"`
	// CompactBeforeRetry requests context compaction before retrying after a failure.
	CompactBeforeRetry *bool `json:"compact_before_retry,omitempty"`
	// HindsightTurnSync enables per-turn hindsight memory retention.
	HindsightTurnSync *bool `json:"hindsight_turn_sync,omitempty"`
	// Contexts lists files, repositories, and URLs to materialize in the worktree.
	Contexts *JobContexts `json:"contexts,omitempty"`
	// Access supplies the initial short-lived Kubernetes access token.
	Access *AccessTokenSpec `json:"access,omitempty"`
	// Credentials supplies per-run secrets, grants, skills, MCP servers, and instructions.
	Credentials *RunCredsPayload `json:"credentials,omitempty"`
}

// Job represents a worker job returned by /api/v1/jobs endpoints.
type Job struct {
	// JobID is the unique worker-assigned identifier of the job.
	JobID string `json:"job_id"`
	// Status is the current lifecycle state (running, done, failed, killed, etc.).
	Status string `json:"status"`
	// Project is the project name associated with the job.
	Project string `json:"project,omitempty"`
	// Prompt is the initial prompt submitted for the job.
	Prompt string `json:"prompt,omitempty"`
	// Engine is the engine executing the job.
	Engine string `json:"engine,omitempty"`
	// Model is the resolved model name used by the job.
	Model string `json:"model,omitempty"`
	// Branch is the git branch created for the job worktree.
	Branch string `json:"branch,omitempty"`
	// Worktree is the filesystem path of the job worktree on the worker.
	Worktree string `json:"worktree_path,omitempty"`
	// ConversationID is the engine session/conversation identifier used for retries.
	ConversationID string `json:"conversation_id,omitempty"`
	// CreatedAt is the RFC3339 creation timestamp.
	CreatedAt string `json:"created_at,omitempty"`
	// StartedAt is the RFC3339 start timestamp.
	StartedAt string `json:"started_at,omitempty"`
	// CompletedAt is the RFC3339 completion timestamp.
	CompletedAt string `json:"completed_at,omitempty"`
	// FinishedAt is the RFC3339 finish timestamp (alias emitted by some worker versions).
	FinishedAt string `json:"finished_at,omitempty"`
	// ElapsedSeconds is the total runtime in seconds.
	ElapsedSeconds int64 `json:"elapsed_seconds,omitempty"`
	// Commit is the HEAD commit SHA produced by the job.
	Commit string `json:"commit,omitempty"`
	// Commits lists all commit SHAs created during the job.
	Commits []string `json:"commits,omitempty"`
	// ExitCode is the engine process exit code once finished.
	ExitCode *int `json:"exit_code,omitempty"`
	// Error carries the terminal error message when Status is failed.
	Error string `json:"error,omitempty"`
	// Origin identifies who submitted the job.
	Origin string `json:"origin,omitempty"`
	// IdempotencyKey echoes the submission idempotency key.
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// Reason carries a machine-readable terminal reason when available.
	Reason string `json:"reason,omitempty"`
	// Live carries live process-health signals while the job is running.
	Live *JobLiveness `json:"live,omitempty"`
	// HindsightMemory holds the worker's hindsight memory status payload.
	HindsightMemory map[string]any `json:"hindsight_memory,omitempty"`
	// QueuedMessages lists messages currently queued for delivery to the job.
	QueuedMessages []QueuedMessage `json:"queued_messages,omitempty"`
	// DeliveredMessages lists messages already delivered to the job.
	DeliveredMessages []DeliveredMessage `json:"delivered_messages,omitempty"`
	// Raw preserves the unmodified JSON payload for callers that forward it verbatim.
	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes Job (either flat or wrapped under {"job": ...}),
// preserves Raw, and falls back to per-field tolerant decoding on type mismatch.
func (j *Job) UnmarshalJSON(b []byte) error {
	j.Raw = append(j.Raw[:0], b...)
	type jobAlias Job
	var wrapper struct {
		Job *jobAlias `json:"job"`
		jobAlias
	}
	if err := json.Unmarshal(b, &wrapper); err != nil {
		return j.unmarshalTolerant(b)
	}
	if wrapper.Job != nil {
		*j = Job(*wrapper.Job)
	} else {
		*j = Job(wrapper.jobAlias)
	}
	j.Raw = append([]byte(nil), b...)
	return nil
}

func (j *Job) unmarshalTolerant(b []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return err
	}
	if rawJob, ok := top["job"]; ok && len(rawJob) > 0 && string(rawJob) != "null" {
		var nested map[string]json.RawMessage
		if json.Unmarshal(rawJob, &nested) == nil {
			top = nested
		}
	}
	decodeTolerantFields(top, map[string]any{
		"job_id":             &j.JobID,
		"status":             &j.Status,
		"project":            &j.Project,
		"prompt":             &j.Prompt,
		"engine":             &j.Engine,
		"model":              &j.Model,
		"branch":             &j.Branch,
		"worktree_path":      &j.Worktree,
		"conversation_id":    &j.ConversationID,
		"created_at":         &j.CreatedAt,
		"started_at":         &j.StartedAt,
		"completed_at":       &j.CompletedAt,
		"finished_at":        &j.FinishedAt,
		"elapsed_seconds":    &j.ElapsedSeconds,
		"commit":             &j.Commit,
		"commits":            &j.Commits,
		"error":              &j.Error,
		"origin":             &j.Origin,
		"idempotency_key":    &j.IdempotencyKey,
		"reason":             &j.Reason,
		"hindsight_memory":   &j.HindsightMemory,
		"queued_messages":    &j.QueuedMessages,
		"delivered_messages": &j.DeliveredMessages,
	})
	decodeTolerantPtr(top, "exit_code", &j.ExitCode)
	if rawLive, ok := top["live"]; ok && len(rawLive) > 0 && string(rawLive) != "null" {
		var liveObj map[string]json.RawMessage
		if json.Unmarshal(rawLive, &liveObj) != nil {
			TolerantDecodeFallbacks.Add(1)
		} else {
			l := &JobLiveness{}
			decodeTolerantPtr(liveObj, "pid_alive", &l.PIDAlive)
			decodeTolerantPtr(liveObj, "pid_start_time_match", &l.PIDStartTimeMatch)
			decodeTolerantPtr(liveObj, "busy_child", &l.HasBusyChild)
			decodeTolerantPtr(liveObj, "child_count", &l.ChildCount)
			decodeTolerantFields(liveObj, map[string]any{
				"last_activity_at": &l.LastActivityAt,
				"compacting":       &l.Compacting,
			})
			j.Live = l
		}
	}
	return nil
}

// ListFilter filters jobs returned by Client.List.
type ListFilter struct {
	Project string
	Status  []string
	Engine  string
}

// JobUsage reports token and cost accounting for a job.
type JobUsage struct {
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	ReasoningTokens int64   `json:"reasoning_tokens"`
	CacheTokens     int64   `json:"cache_tokens"`
	Cost            float64 `json:"cost"`
}

// JobResult is returned by GET /api/v1/jobs/{job_id}/result.
type JobResult struct {
	JobID    string    `json:"job_id"`
	Status   string    `json:"status"`
	Response string    `json:"response"`
	Error    string    `json:"error"`
	Reason   string    `json:"reason,omitempty"`
	Usage    *JobUsage `json:"usage,omitempty"`
}

// Event is one server-sent event streamed by GET /api/v1/jobs/{job_id}/events.
type Event struct {
	Kind           string `json:"kind"`
	Status         string `json:"status,omitempty"`
	ElapsedSeconds int64  `json:"elapsed_seconds,omitempty"`
	Offset         uint64 `json:"offset,omitempty"`
	Text           string `json:"text,omitempty"`
}

// WaitRequest is the request body for POST /api/v1/jobs/wait.
type WaitRequest struct {
	JobIDs  []string `json:"job_ids"`
	Any     bool     `json:"any,omitempty"`
	All     bool     `json:"all,omitempty"`
	Timeout string   `json:"timeout,omitempty"`
}

// WaitResult is returned by POST /api/v1/jobs/wait.
type WaitResult struct {
	JobIDs   []string          `json:"job_ids"`
	Statuses map[string]string `json:"statuses,omitempty"`
}

// RetryOptions carries optional overrides for POST /api/v1/jobs/{job_id}/retry.
type RetryOptions struct {
	Model             string
	Hindsight         string
	HindsightQuery    string
	HindsightTurnSync *bool
	Compact           *bool
	Credentials       *RunCredsPayload
}

// DiffTooLargeError is returned by DiffLimited when the diff exceeds Limit bytes.
type DiffTooLargeError struct {
	Limit int64
}

func (e *DiffTooLargeError) Error() string {
	return fmt.Sprintf("the diff is larger than the %d byte limit", e.Limit)
}

// FileEntry is one entry of a worktree listing as the worker reports it.
type FileEntry struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Size  int64  `json:"size"`
	Mtime string `json:"mtime,omitempty"`
}

// MessageResult is returned by POST /api/v1/jobs/{job_id}/message.
type MessageResult struct {
	Delivered bool   `json:"delivered,omitempty"`
	Queued    bool   `json:"queued,omitempty"`
	Delivery  string `json:"delivery,omitempty"`
}

// TodoItem is one task item returned by GET /api/v1/jobs/{job_id}/todo.
type TodoItem struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority,omitempty"`
}

func jobPath(jobID, suffix string) string {
	return "/api/v1/jobs/" + url.PathEscape(jobID) + suffix
}

func runOrJobPath(idOrName, action string) string {
	escaped := url.PathEscape(idOrName)
	if strings.HasPrefix(idOrName, "run-") {
		return "/api/v1/runs/" + escaped + "/" + action
	}
	return "/api/v1/jobs/" + escaped + "/" + action
}

// Start submits a new job to POST /api/v1/jobs.
func (c *Client) Start(ctx context.Context, req StartRequest) (*Job, error) {
	job, err := doJSON[Job](c, ctx, http.MethodPost, "/api/v1/jobs", nil, req)
	if err != nil {
		return nil, err
	}
	if job.JobID == "" {
		var resp struct {
			Job  *Job `json:"job"`
			Data *Job `json:"data"`
		}
		_ = json.Unmarshal(job.Raw, &resp)
		if resp.Job != nil && resp.Job.JobID != "" {
			return resp.Job, nil
		}
		if resp.Data != nil && resp.Data.JobID != "" {
			return resp.Data, nil
		}
	}
	return job, nil
}

// List returns jobs matching filter from GET /api/v1/jobs.
func (c *Client) List(ctx context.Context, filter ListFilter) ([]Job, error) {
	q := url.Values{}
	if filter.Project != "" {
		q.Set("project", filter.Project)
	}
	if filter.Engine != "" {
		q.Set("engine", filter.Engine)
	}
	for _, s := range filter.Status {
		q.Add("status", s)
	}
	var wrapper struct {
		Jobs []Job `json:"jobs"`
	}
	if _, err := c.do(ctx, http.MethodGet, "/api/v1/jobs", q, nil, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Jobs, nil
}

// Get fetches a single job by ID.
func (c *Client) Get(ctx context.Context, jobID string) (*Job, error) {
	return doJSON[Job](c, ctx, http.MethodGet, jobPath(jobID, ""), nil, nil)
}

// Result fetches the final result and usage of a job.
func (c *Client) Result(ctx context.Context, jobID string) (*JobResult, error) {
	return doJSON[JobResult](c, ctx, http.MethodGet, jobPath(jobID, "/result"), nil, nil)
}

// Log reads job log output starting at offset and returns the next byte offset.
func (c *Client) Log(ctx context.Context, jobID string, offset uint64) (string, uint64, error) {
	text, next, _, err := c.LogPlanePortion(ctx, jobID, offset, "", 0)
	return text, next, err
}

// LogPortion reads up to limit bytes of job log output starting at offset.
func (c *Client) LogPortion(ctx context.Context, jobID string, offset, limit uint64) (string, uint64, bool, error) {
	return c.LogPlanePortion(ctx, jobID, offset, "", limit)
}

// LogPlane reads job log output for a specific plane starting at offset.
func (c *Client) LogPlane(ctx context.Context, jobID string, offset uint64, plane string) (string, uint64, error) {
	text, next, _, err := c.LogPlanePortion(ctx, jobID, offset, plane, 0)
	return text, next, err
}

// LogPlanePortion reads up to limit bytes of a job's log plane starting at offset,
// returning the text, next offset, and whether more bytes remain.
func (c *Client) LogPlanePortion(ctx context.Context, jobID string, offset uint64, plane string, limit uint64) (string, uint64, bool, error) {
	q := url.Values{}
	if offset > 0 {
		q.Set("offset", strconv.FormatUint(offset, 10))
	}
	if plane != "" {
		q.Set("plane", plane)
	}
	if limit > 0 {
		q.Set("limit", strconv.FormatUint(limit, 10))
	}
	resp, body, err := c.doRaw(ctx, http.MethodGet, jobPath(jobID, "/log"), q, nil, nil)
	if err != nil {
		return "", 0, false, err
	}
	nextOffset := offset
	if offStr := resp.Header.Get("Agent-Run-Log-Offset"); offStr != "" {
		if parsed, err := strconv.ParseUint(offStr, 10, 64); err == nil {
			nextOffset = parsed
		}
	} else {
		nextOffset = offset + uint64(len(body))
	}
	return string(body), nextOffset, resp.Header.Get("Agent-Run-Log-Has-More") == "true", nil
}

// Transcript returns typed entries from the "data" log plane starting at offset.
func (c *Client) Transcript(ctx context.Context, jobID string, offset uint64) (json.RawMessage, uint64, error) {
	entries, next, _, err := c.TranscriptPortion(ctx, jobID, offset, 0)
	return entries, next, err
}

// TranscriptPortion reads up to limit bytes of the "data" log plane as JSON entries.
func (c *Client) TranscriptPortion(ctx context.Context, jobID string, offset, limit uint64) (json.RawMessage, uint64, bool, error) {
	q := url.Values{"plane": {"data"}, "format": {"json"}, "offset": {strconv.FormatUint(offset, 10)}}
	if limit > 0 {
		q.Set("limit", strconv.FormatUint(limit, 10))
	}
	var res struct {
		Entries json.RawMessage `json:"entries"`
		Offset  uint64          `json:"offset"`
		HasMore bool            `json:"has_more"`
	}
	if _, err := c.do(ctx, http.MethodGet, jobPath(jobID, "/log"), q, nil, &res); err != nil {
		return nil, 0, false, err
	}
	return res.Entries, res.Offset, res.HasMore, nil
}

// Events opens a server-sent event stream for a job without a client timeout;
// cancellation is controlled by ctx.
func (c *Client) Events(ctx context.Context, jobID string) (<-chan Event, error) {
	resp, err := c.streamGET(ctx, jobPath(jobID, "/events"), nil, map[string]string{"Accept": "text/event-stream"})
	if err != nil {
		return nil, err
	}
	ch := make(chan Event, 16)
	go func() {
		defer func() {
			_ = resp.Body.Close()
			close(ch)
		}()
		reader := bufio.NewReader(resp.Body)
		var kind string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if strings.HasPrefix(line, ":") {
				continue
			}
			if line == "" {
				kind = ""
				continue
			}
			if after, ok := strings.CutPrefix(line, "event:"); ok {
				kind = strings.TrimSpace(after)
				continue
			}
			if after, ok := strings.CutPrefix(line, "data:"); ok {
				ev := Event{Kind: kind}
				if kind == "status" || kind == "log" || kind == "end" {
					_ = json.Unmarshal([]byte(strings.TrimSpace(after)), &ev)
					ev.Kind = kind
				}
				select {
				case <-ctx.Done():
					return
				case ch <- ev:
				}
				if kind == "end" {
					return
				}
			}
		}
	}()
	return ch, nil
}

// Kill terminates a running job.
func (c *Client) Kill(ctx context.Context, jobID string) error {
	return c.doVoid(ctx, http.MethodPost, jobPath(jobID, "/kill"), nil, struct{}{})
}

// Retry retries a job with an optional follow-up prompt.
func (c *Client) Retry(ctx context.Context, jobID, prompt string) error {
	return c.RetryWithOptions(ctx, jobID, prompt, RetryOptions{})
}

// RetryWithOptions retries a job with an optional prompt and per-retry overrides.
func (c *Client) RetryWithOptions(ctx context.Context, jobID, prompt string, opts RetryOptions) error {
	body := map[string]any{}
	if prompt != "" {
		body["prompt"] = prompt
	}
	if opts.Model != "" {
		body["model"] = opts.Model
	}
	if opts.Hindsight != "" {
		body["hindsight"] = opts.Hindsight
	}
	if opts.HindsightQuery != "" {
		body["hindsight_query"] = opts.HindsightQuery
	}
	if opts.HindsightTurnSync != nil {
		body["hindsight_turn_sync"] = *opts.HindsightTurnSync
	}
	if opts.Compact != nil {
		body["compact"] = *opts.Compact
	}
	if opts.Credentials != nil {
		body["credentials"] = opts.Credentials
	}
	return c.doVoid(ctx, http.MethodPost, jobPath(jobID, "/retry"), nil, body)
}

// Commit commits changes in a job's worktree.
func (c *Client) Commit(ctx context.Context, jobID, message string, only, exclude []string) error {
	body := map[string]any{}
	if message != "" {
		body["message"] = message
	}
	if len(only) > 0 {
		body["only"] = only
	}
	if len(exclude) > 0 {
		body["exclude"] = exclude
	}
	return c.doVoid(ctx, http.MethodPost, jobPath(jobID, "/commit"), nil, body)
}

// Discard reverts uncommitted changes for the given paths in a job's worktree.
func (c *Client) Discard(ctx context.Context, jobID string, files []string) error {
	return c.doVoid(ctx, http.MethodPost, jobPath(jobID, "/discard"), nil, map[string]any{"paths": files})
}

// Clean removes a job's worktree and optionally its log.
func (c *Client) Clean(ctx context.Context, jobID string, force, purgeLog bool) error {
	q := url.Values{}
	if force {
		q.Set("force", "true")
	}
	if purgeLog {
		q.Set("purge_log", "true")
	}
	return c.doVoid(ctx, http.MethodDelete, jobPath(jobID, "/clean"), q, nil)
}

// Repair repairs a single job's worktree state.
func (c *Client) Repair(ctx context.Context, jobID string) error {
	return c.doVoid(ctx, http.MethodPost, jobPath(jobID, "/repair"), nil, struct{}{})
}

// RepairAll repairs all jobs on the worker.
func (c *Client) RepairAll(ctx context.Context) error {
	return c.doVoid(ctx, http.MethodPost, "/api/v1/jobs/repair", nil, struct{}{})
}

// Review triggers an automated review of a job.
func (c *Client) Review(ctx context.Context, jobID, reviewerModel string) error {
	body := map[string]any{}
	if reviewerModel != "" {
		body["reviewer_model"] = reviewerModel
	}
	return c.doVoid(ctx, http.MethodPost, jobPath(jobID, "/review"), nil, body)
}

// Export streams a patch or bundle export of a job's changes; caller must close the returned reader.
func (c *Client) Export(ctx context.Context, jobID, format, message string) (io.ReadCloser, error) {
	q := url.Values{}
	if format != "" {
		q.Set("format", format)
	}
	if message != "" {
		q.Set("message", message)
	}
	resp, err := c.streamGET(ctx, jobPath(jobID, "/export"), q, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Diff returns the git diff (or diffstat when stat is true) of a job's worktree.
func (c *Client) Diff(ctx context.Context, jobID string, stat bool) (string, error) {
	q := url.Values{}
	if stat {
		q.Set("stat", "true")
	}
	var raw string
	if _, err := c.do(ctx, http.MethodGet, jobPath(jobID, "/diff"), q, nil, &raw); err != nil {
		return "", err
	}
	return unwrapDiffText(raw), nil
}

func unwrapDiffText(raw string) string {
	var w struct {
		Data struct {
			Diff string `json:"diff"`
		} `json:"data"`
		Diff string `json:"diff"`
	}
	if json.Unmarshal([]byte(raw), &w) == nil {
		if w.Data.Diff != "" {
			return w.Data.Diff
		}
		if w.Diff != "" {
			return w.Diff
		}
	}
	return raw
}

// DiffLimited returns the git diff bounded to limit bytes, returning DiffTooLargeError if exceeded.
func (c *Client) DiffLimited(ctx context.Context, jobID string, stat bool, limit int64) (string, error) {
	q := url.Values{}
	if stat {
		q.Set("stat", "true")
	}
	req, err := c.buildRequest(ctx, http.MethodGet, jobPath(jobID, "/diff"), q, nil, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("executing diff request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", fmt.Errorf("reading response body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", parseAPIError(resp.StatusCode, body)
	}
	if int64(len(body)) > limit {
		return "", &DiffTooLargeError{Limit: limit}
	}
	return unwrapDiffText(string(body)), nil
}

// Files lists files in a job's worktree.
func (c *Client) Files(ctx context.Context, jobID, pathFilter string, depth *uint32) ([]FileEntry, error) {
	return c.listFiles(ctx, jobPath(jobID, "/files"), pathFilter, depth)
}

func (c *Client) listFiles(ctx context.Context, path, pathFilter string, depth *uint32) ([]FileEntry, error) {
	q := url.Values{}
	if pathFilter != "" {
		q.Set("path", pathFilter)
	}
	if depth != nil {
		q.Set("depth", strconv.FormatUint(uint64(*depth), 10))
	}
	var wrapper struct {
		Entries []FileEntry `json:"entries"`
	}
	if _, err := c.do(ctx, http.MethodGet, path, q, nil, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Entries, nil
}

// Cat reads a file from a job's worktree.
func (c *Client) Cat(ctx context.Context, jobID, filePath, lines string, maxBytes *uint64) (string, error) {
	return c.readFile(ctx, jobPath(jobID, "/cat"), filePath, lines, maxBytes)
}

func (c *Client) readFile(ctx context.Context, path, filePath, lines string, maxBytes *uint64) (string, error) {
	q := url.Values{"path": {filePath}}
	if lines != "" {
		q.Set("lines", lines)
	}
	if maxBytes != nil {
		q.Set("max_bytes", strconv.FormatUint(*maxBytes, 10))
	}
	var raw string
	if _, err := c.do(ctx, http.MethodGet, path, q, nil, &raw); err != nil {
		return "", err
	}
	var env struct {
		Data *struct {
			Content string `json:"content"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(raw), &env) == nil && env.Data != nil {
		return env.Data.Content, nil
	}
	return raw, nil
}

// Fetch streams a tar archive of the requested paths from a job's worktree and
// returns the archive reader together with any secret-masked paths.
func (c *Client) Fetch(ctx context.Context, jobID string, paths []string) (io.ReadCloser, []string, error) {
	q := url.Values{}
	for _, p := range paths {
		q.Add("path", p)
	}
	resp, err := c.streamGET(ctx, jobPath(jobID, "/archive"), q, nil)
	if err != nil {
		return nil, nil, err
	}
	masked := []string{}
	if h := resp.Header.Get("x-archive-masked"); h != "" {
		masked = strings.Split(h, ",")
	}
	return resp.Body, masked, nil
}

// Wait blocks until the specified jobs finish or deadline expires.
func (c *Client) Wait(ctx context.Context, ids []string, deadline string) (*WaitResult, error) {
	return doJSON[WaitResult](c, ctx, http.MethodPost, "/api/v1/jobs/wait", nil, WaitRequest{JobIDs: ids, Timeout: deadline})
}

// Message sends a user message to a job.
func (c *Client) Message(ctx context.Context, jobID, text string) (*MessageResult, error) {
	return doJSON[MessageResult](c, ctx, http.MethodPost, jobPath(jobID, "/message"), nil, map[string]string{"message": text})
}

// Interrupt interrupts an active run or job.
func (c *Client) Interrupt(ctx context.Context, idOrName string) error {
	return c.doVoid(ctx, http.MethodPost, runOrJobPath(idOrName, "interrupt"), nil, struct{}{})
}

// Pause pauses or unpauses a run or job.
func (c *Client) Pause(ctx context.Context, idOrName string, paused bool) error {
	return c.doVoid(ctx, http.MethodPost, runOrJobPath(idOrName, "pause"), nil, map[string]bool{"paused": paused})
}

// Resume unpauses a job with an optional follow-up prompt.
func (c *Client) Resume(ctx context.Context, jobID, prompt string) error {
	body := map[string]any{"paused": false}
	if prompt != "" {
		body["prompt"] = prompt
	}
	return c.doVoid(ctx, http.MethodPost, runOrJobPath(jobID, "pause"), nil, body)
}

// Compact triggers context compaction on a run or job.
func (c *Client) Compact(ctx context.Context, idOrName string) error {
	return c.doVoid(ctx, http.MethodPost, runOrJobPath(idOrName, "compact"), nil, struct{}{})
}

// Fork forks a run or job and returns the new run ID.
func (c *Client) Fork(ctx context.Context, idOrName string) (string, error) {
	var resp struct {
		RunID string `json:"run_id"`
	}
	if _, err := c.do(ctx, http.MethodPost, runOrJobPath(idOrName, "fork"), nil, struct{}{}, &resp); err != nil {
		return "", err
	}
	return resp.RunID, nil
}

// Revert reverts a run or job worktree to commit.
func (c *Client) Revert(ctx context.Context, idOrName, commit string) error {
	return c.doVoid(ctx, http.MethodPost, runOrJobPath(idOrName, "revert"), nil, map[string]string{"commit": commit})
}

// Todo returns the task list of a run or job.
func (c *Client) Todo(ctx context.Context, idOrName string) ([]TodoItem, error) {
	var resp struct {
		Todos []TodoItem `json:"todos"`
	}
	if _, err := c.do(ctx, http.MethodGet, runOrJobPath(idOrName, "todo"), nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Todos, nil
}

// Permissions returns the effective permissions of a run or job.
func (c *Client) Permissions(ctx context.Context, idOrName string) ([]string, error) {
	var resp struct {
		Permissions []string `json:"permissions"`
	}
	if _, err := c.do(ctx, http.MethodGet, runOrJobPath(idOrName, "permissions"), nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Permissions, nil
}

// Implemented maps every worker HTTP route covered by this client to its method name.
var Implemented = map[string]string{
	"DELETE /api/v1/auth/credentials/{provider}":  "AuthDeleteCredentials",
	"DELETE /api/v1/jobs/{job_id}/clean":          "Clean",
	"DELETE /api/v1/jobs/{job_id}/access-token":   "DeleteJobAccessToken",
	"DELETE /api/v1/jobs/{job_id}/credentials":    "DeleteJobRunCreds",
	"DELETE /api/v1/sessions/{name}/access-token": "DeleteSessionAccessToken",
	"DELETE /api/v1/sessions/{name}/credentials":  "DeleteSessionRunCreds",
	"PUT /api/v1/jobs/{job_id}/access-token":      "PutJobAccessToken",
	"PUT /api/v1/jobs/{job_id}/credentials":       "PutJobRunCreds",
	"PUT /api/v1/sessions/{name}/access-token":    "PutSessionAccessToken",
	"PUT /api/v1/sessions/{name}/credentials":     "PutSessionRunCreds",
	"DELETE /api/v1/sessions/{name}":              "DeleteSession",
	"GET /api/v1/auth/methods":                    "AuthMethods",
	"GET /api/v1/auth/status":                     "AuthStatus",
	"PUT /api/v1/auth/credentials":                "AuthSetCredentials",
	"GET /api/v1/capabilities":                    "Capabilities",
	"GET /api/v1/info":                            "Info",
	"GET /api/v1/jobs":                            "List",
	"GET /api/v1/jobs/{job_id}":                   "Get",
	"GET /api/v1/jobs/{job_id}/cat":               "Cat",
	"GET /api/v1/jobs/{job_id}/diff":              "Diff",
	"GET /api/v1/jobs/{job_id}/events":            "Events",
	"GET /api/v1/jobs/{job_id}/export":            "Export",
	"GET /api/v1/jobs/{job_id}/files":             "Files",
	"GET /api/v1/jobs/{job_id}/archive":           "Fetch",
	"GET /api/v1/jobs/{job_id}/log":               "Log",
	"GET /api/v1/jobs/{job_id}/permissions":       "Permissions",
	"GET /api/v1/jobs/{job_id}/result":            "Result",
	"GET /api/v1/jobs/{job_id}/todo":              "Todo",
	"GET /api/v1/models":                          "Models",
	"GET /api/v1/projects":                        "Projects",
	"GET /api/v1/projects/{name}/branches":        "ProjectBranches",
	"GET /api/v1/quota":                           "Quota",
	"GET /api/v1/quota/decisions":                 "QuotaDecisions",
	"POST /api/v1/quota/refresh":                  "RefreshQuota",
	"GET /api/v1/runs/{run_id}/permissions":       "Permissions",
	"GET /api/v1/runs/{run_id}/todo":              "Todo",
	"GET /api/v1/sessions":                        "SessionsList",
	"GET /api/v1/sessions/{name}":                 "SessionGet",
	"GET /api/v1/sessions/{name}/log":             "SessionLog",
	"GET /api/v1/sessions/{name}/files":           "SessionFiles",
	"GET /api/v1/sessions/{name}/cat":             "SessionCat",
	"PUT /api/v1/sessions/{name}":                 "ApplySession",
	"POST /api/v1/auth":                           "AuthStart",
	"POST /api/v1/auth/cancel":                    "AuthCancel",
	"POST /api/v1/auth/code":                      "AuthCode",
	"POST /api/v1/a2a/deliver":                    "DeliverA2AMessage",
	"POST /api/v1/gc":                             "GC",
	"POST /api/v1/init":                           "Init",
	"POST /api/v1/jobs":                           "Start",
	"POST /api/v1/jobs/repair":                    "RepairAll",
	"POST /api/v1/jobs/wait":                      "Wait",
	"POST /api/v1/jobs/{job_id}/commit":           "Commit",
	"POST /api/v1/jobs/{job_id}/compact":          "Compact",
	"POST /api/v1/jobs/{job_id}/discard":          "Discard",
	"POST /api/v1/jobs/{job_id}/fork":             "Fork",
	"POST /api/v1/jobs/{job_id}/interrupt":        "Interrupt",
	"POST /api/v1/jobs/{job_id}/kill":             "Kill",
	"POST /api/v1/jobs/{job_id}/message":          "Message",
	"POST /api/v1/jobs/{job_id}/pause":            "Pause",
	"POST /api/v1/jobs/{job_id}/repair":           "Repair",
	"POST /api/v1/jobs/{job_id}/retry":            "Retry",
	"POST /api/v1/jobs/{job_id}/revert":           "Revert",
	"POST /api/v1/jobs/{job_id}/review":           "Review",
	"POST /api/v1/runs/{run_id}/compact":          "Compact",
	"POST /api/v1/runs/{run_id}/fork":             "Fork",
	"POST /api/v1/runs/{run_id}/interrupt":        "Interrupt",
	"POST /api/v1/runs/{run_id}/pause":            "Pause",
	"POST /api/v1/runs/{run_id}/revert":           "Revert",
	"POST /api/v1/sessions/{name}/message":        "SessionMessage",
	"POST /api/v1/sessions/{name}/restart":        "SessionRestart",
	"POST /api/v1/sessions/{name}/start":          "SessionStart",
	"POST /api/v1/sessions/{name}/stop":           "SessionStop",
}

// NotExposed documents worker routes intentionally omitted from the Go client.
var NotExposed = map[string]string{
	"GET /metrics":                         "Prometheus metrics endpoint scraped by cluster monitoring; not client API",
	"GET /api/v1/sessions/{name}/attach":   "WebSocket terminal proxied by the server's terminal route",
	"GET /healthz":                         "Liveness probe outside /api/v1 (covered by client.Healthz)",
	"GET /readyz":                          "Readiness probe outside /api/v1 (covered by client.Readyz)",
	"GET /a2a/agents":                      "A2A peer discovery protocol handled by A2A client/MCP server",
	"POST /a2a-inbox/peek":                 "Internal A2A message queue delivery mechanism",
	"POST /a2a-inbox/claim":                "Internal A2A message queue delivery mechanism",
	"POST /a2a-inbox/mark-injected":        "Internal A2A message queue delivery mechanism",
	"POST /api/v1/jobsets/{jobset_id}/end": "Removed with jobsets",
}
