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

	"github.com/cjblackout/kubeadp/internal/logging"
)

// TolerantDecodeFallbacks counts how many times worker JSON decoding fell back
// to field-by-field tolerant decoding due to a wrong-typed optional field.
var TolerantDecodeFallbacks atomic.Uint64

// TolerantDecodeFallbackCount returns the total number of tolerant decode fallbacks.
func TolerantDecodeFallbackCount() uint64 {
	return TolerantDecodeFallbacks.Load()
}

// JobLiveness carries optional liveness evidence reported by the worker.
// Nil pointer fields represent "unknown", never "false".
type JobLiveness struct {
	PIDAlive          *bool  `json:"pid_alive,omitempty"`
	PIDStartTimeMatch *bool  `json:"pid_start_time_match,omitempty"`
	LastActivityAt    string `json:"last_activity_at,omitempty"`
	// HasBusyChild is true when the worker observed at least one live
	// (non-zombie) descendant process at the sample time. A job with a busy
	// child is never considered stalled even when idle. Nil means the worker
	// could not assess children (e.g. /proc unavailable) -- stall detection
	// then falls back to the idle-time rule and treats the job conservatively.
	HasBusyChild *bool `json:"busy_child,omitempty"`
	// ChildCount is the number of live descendant processes observed, when known.
	ChildCount *int32 `json:"child_count,omitempty"`
	// Compacting is true while the worker compacts the conversation before a
	// retry starts. The job has no process of its own then.
	Compacting bool `json:"compacting,omitempty"`
}

// QueuedMessage is a message queued for a job, awaiting its next turn.
type QueuedMessage struct {
	// MessageID is the queue entry id minted by the worker.
	MessageID string `json:"message_id"`
	// QueuedAt is the Unix seconds the message was queued.
	QueuedAt int64 `json:"queued_at"`
}

// DeliveredMessage is a queue message that was injected into a turn.
type DeliveredMessage struct {
	// Channel is how the message reached the engine (store, resume, drain, turn).
	Channel string `json:"channel"`
	// At is the Unix seconds the message was injected.
	At int64 `json:"at"`
}

// JobContexts are files and repositories the worker writes into the worktree of a job before its
// engine starts. Paths are relative to the worktree.
type JobContexts struct {
	Files        []ContextFile       `json:"files,omitempty"`
	Repositories []ContextRepository `json:"repositories,omitempty"`
	URLs         []ContextURL        `json:"urls,omitempty"`
}

// ContextFile is a file with the given content.
type ContextFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Mode    *int32 `json:"mode,omitempty"`
}

// ContextRepository is the content of a Git repository, or of one path of it.
type ContextRepository struct {
	Path         string `json:"path"`
	URL          string `json:"url"`
	GitRef       string `json:"git_ref,omitempty"`
	Subpath      string `json:"subpath,omitempty"`
	Submodules   bool   `json:"submodules,omitempty"`
	Authenticate bool   `json:"authenticate,omitempty"`
}

// ContextURL is a file downloaded over HTTP.
type ContextURL struct {
	Path           string            `json:"path"`
	URL            string            `json:"url"`
	Headers        map[string]string `json:"headers,omitempty"`
	Insecure       bool              `json:"insecure,omitempty"`
	TimeoutSeconds *int32            `json:"timeout_seconds,omitempty"`
	Mode           *int32            `json:"mode,omitempty"`
}

// Paths lists the paths of all contexts.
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
	Project        string   `json:"project"`
	Prompt         string   `json:"prompt"`
	IdempotencyKey string   `json:"idempotency_key,omitempty"`
	GitRef         string   `json:"git_ref,omitempty"`
	Model          string   `json:"model,omitempty"`
	Effort         string   `json:"effort,omitempty"`
	Sandbox        bool     `json:"sandbox,omitempty"`
	AddDirs        []string `json:"add_dirs,omitempty"`
	Plan           bool     `json:"plan,omitempty"`
	PrintTimeout   string   `json:"print_timeout,omitempty"`
	Hindsight      string   `json:"hindsight,omitempty"`
	HindsightBank  string   `json:"hindsight_bank,omitempty"`
	HindsightQuery string   `json:"hindsight_query,omitempty"`
	Proxy          string   `json:"proxy,omitempty"`
	FromWorktree   string   `json:"from_worktree,omitempty"`
	// ReviewOf names a worker job id whose diff this job reviews read-only.
	ReviewOf         string `json:"review_of,omitempty"`
	FromPatchContent string `json:"from_patch_content,omitempty"`
	MaxRuntime       string `json:"max_runtime,omitempty"`
	Engine           string `json:"engine,omitempty"`

	// CompactBeforeRetry, when set, overrides the compaction rule of the Agent
	// for this Job: it compacts the conversation before the Job is continued
	// with a retry. Nil means the Job does not override (follow the Agent).
	CompactBeforeRetry *bool `json:"compact_before_retry,omitempty"`

	HindsightTurnSync *bool        `json:"hindsight_turn_sync,omitempty"`
	Contexts          *JobContexts `json:"contexts,omitempty"`
	// Access carries the run's own Kubernetes API token when the Job CR has
	// spec.access and access was granted. Nil for runs without access.
	Access *AccessTokenSpec `json:"access,omitempty"`
	// Credentials carries the run's resolved per-run credentials (project + job).
	// Nil when the run has no per-run credentials.
	Credentials *RunCredsPayload `json:"credentials,omitempty"`
}

// Job represents the job record returned by Start, Get, and List.
type Job struct {
	JobID          string   `json:"job_id"`
	Status         string   `json:"status"`
	Project        string   `json:"project,omitempty"`
	Prompt         string   `json:"prompt,omitempty"`
	Engine         string   `json:"engine,omitempty"`
	Model          string   `json:"model,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	Worktree       string   `json:"worktree_path,omitempty"`
	ConversationID string   `json:"conversation_id,omitempty"`
	CreatedAt      string   `json:"created_at,omitempty"`
	StartedAt      string   `json:"started_at,omitempty"`
	CompletedAt    string   `json:"completed_at,omitempty"`
	FinishedAt     string   `json:"finished_at,omitempty"`
	ElapsedSeconds int64    `json:"elapsed_seconds,omitempty"`
	Commit         string   `json:"commit,omitempty"`
	Commits        []string `json:"commits,omitempty"`
	ExitCode       *int     `json:"exit_code,omitempty"`
	Error          string   `json:"error,omitempty"`
	Origin         string   `json:"origin,omitempty"`
	// IdempotencyKey is the idempotency key the worker persisted when the job
	// was started. The controller sets it to the UID of the Job CR that
	// submitted the job, so a worker job can be matched back to its Job CR
	// even before status.jobId has been written.
	IdempotencyKey    string             `json:"idempotency_key,omitempty"`
	Reason            string             `json:"reason,omitempty"`
	Live              *JobLiveness       `json:"live,omitempty"`
	HindsightMemory   map[string]any     `json:"hindsight_memory,omitempty"`
	QueuedMessages    []QueuedMessage    `json:"queued_messages,omitempty"`
	DeliveredMessages []DeliveredMessage `json:"delivered_messages,omitempty"`
	Raw               json.RawMessage    `json:"-"`
}

// UnmarshalJSON implements custom unmarshaling to handle { "job": { ... } } or flat { "job_id": ... }
func (j *Job) UnmarshalJSON(b []byte) error {
	j.Raw = append(j.Raw[:0], b...)
	var wrapper struct {
		Job *struct {
			JobID             string             `json:"job_id"`
			Status            string             `json:"status"`
			Project           string             `json:"project"`
			Prompt            string             `json:"prompt"`
			Engine            string             `json:"engine"`
			Model             string             `json:"model"`
			Branch            string             `json:"branch"`
			Worktree          string             `json:"worktree_path"`
			ConversationID    string             `json:"conversation_id"`
			CreatedAt         string             `json:"created_at"`
			StartedAt         string             `json:"started_at"`
			CompletedAt       string             `json:"completed_at"`
			FinishedAt        string             `json:"finished_at"`
			ElapsedSeconds    int64              `json:"elapsed_seconds"`
			Commit            string             `json:"commit"`
			Commits           []string           `json:"commits"`
			ExitCode          *int               `json:"exit_code"`
			Error             string             `json:"error"`
			Origin            string             `json:"origin"`
			IdempotencyKey    string             `json:"idempotency_key"`
			Reason            string             `json:"reason"`
			Live              *JobLiveness       `json:"live"`
			HindsightMemory   map[string]any     `json:"hindsight_memory"`
			QueuedMessages    []QueuedMessage    `json:"queued_messages"`
			DeliveredMessages []DeliveredMessage `json:"delivered_messages"`
		} `json:"job"`
		JobID             string             `json:"job_id"`
		Status            string             `json:"status"`
		Project           string             `json:"project"`
		Prompt            string             `json:"prompt"`
		Engine            string             `json:"engine"`
		Model             string             `json:"model"`
		Branch            string             `json:"branch"`
		Worktree          string             `json:"worktree_path"`
		ConversationID    string             `json:"conversation_id"`
		CreatedAt         string             `json:"created_at"`
		StartedAt         string             `json:"started_at"`
		CompletedAt       string             `json:"completed_at"`
		FinishedAt        string             `json:"finished_at"`
		ElapsedSeconds    int64              `json:"elapsed_seconds"`
		Commit            string             `json:"commit"`
		Commits           []string           `json:"commits"`
		ExitCode          *int               `json:"exit_code"`
		Error             string             `json:"error"`
		Origin            string             `json:"origin"`
		IdempotencyKey    string             `json:"idempotency_key"`
		Reason            string             `json:"reason"`
		Live              *JobLiveness       `json:"live"`
		HindsightMemory   map[string]any     `json:"hindsight_memory"`
		QueuedMessages    []QueuedMessage    `json:"queued_messages"`
		DeliveredMessages []DeliveredMessage `json:"delivered_messages"`
	}
	if err := json.Unmarshal(b, &wrapper); err != nil {
		return j.unmarshalTolerant(b)
	}
	if wrapper.Job != nil {
		j.JobID = wrapper.Job.JobID
		j.Status = wrapper.Job.Status
		j.Project = wrapper.Job.Project
		j.Prompt = wrapper.Job.Prompt
		j.Engine = wrapper.Job.Engine
		j.Model = wrapper.Job.Model
		j.Branch = wrapper.Job.Branch
		j.Worktree = wrapper.Job.Worktree
		j.ConversationID = wrapper.Job.ConversationID
		j.CreatedAt = wrapper.Job.CreatedAt
		j.StartedAt = wrapper.Job.StartedAt
		j.CompletedAt = wrapper.Job.CompletedAt
		j.FinishedAt = wrapper.Job.FinishedAt
		j.ElapsedSeconds = wrapper.Job.ElapsedSeconds
		j.Commit = wrapper.Job.Commit
		j.Commits = wrapper.Job.Commits
		j.ExitCode = wrapper.Job.ExitCode
		j.Error = wrapper.Job.Error
		j.Origin = wrapper.Job.Origin
		j.IdempotencyKey = wrapper.Job.IdempotencyKey
		j.Reason = wrapper.Job.Reason
		j.Live = wrapper.Job.Live
		j.HindsightMemory = wrapper.Job.HindsightMemory
		j.QueuedMessages = wrapper.Job.QueuedMessages
		j.DeliveredMessages = wrapper.Job.DeliveredMessages
	} else {
		j.JobID = wrapper.JobID
		j.Status = wrapper.Status
		j.Project = wrapper.Project
		j.Prompt = wrapper.Prompt
		j.Engine = wrapper.Engine
		j.Model = wrapper.Model
		j.Branch = wrapper.Branch
		j.Worktree = wrapper.Worktree
		j.ConversationID = wrapper.ConversationID
		j.CreatedAt = wrapper.CreatedAt
		j.StartedAt = wrapper.StartedAt
		j.CompletedAt = wrapper.CompletedAt
		j.FinishedAt = wrapper.FinishedAt
		j.ElapsedSeconds = wrapper.ElapsedSeconds
		j.Commit = wrapper.Commit
		j.Commits = wrapper.Commits
		j.ExitCode = wrapper.ExitCode
		j.Error = wrapper.Error
		j.Origin = wrapper.Origin
		j.IdempotencyKey = wrapper.IdempotencyKey
		j.Reason = wrapper.Reason
		j.Live = wrapper.Live
		j.HindsightMemory = wrapper.HindsightMemory
		j.QueuedMessages = wrapper.QueuedMessages
		j.DeliveredMessages = wrapper.DeliveredMessages
	}
	return nil
}

// unmarshalTolerant decodes a Job JSON object field-by-field so wrong-typed
// optional fields become zero/unknown instead of failing the whole decode.
func (j *Job) unmarshalTolerant(b []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		return err
	}
	if rawJob, ok := top["job"]; ok && len(rawJob) > 0 && string(rawJob) != "null" {
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(rawJob, &nested); err == nil {
			top = nested
		}
	}
	decodeField := func(key string, dst any) {
		raw, ok := top[key]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			return
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			TolerantDecodeFallbacks.Add(1)
		}
	}
	decodeField("job_id", &j.JobID)
	decodeField("status", &j.Status)
	decodeField("project", &j.Project)
	decodeField("prompt", &j.Prompt)
	decodeField("engine", &j.Engine)
	decodeField("model", &j.Model)
	decodeField("branch", &j.Branch)
	decodeField("worktree_path", &j.Worktree)
	decodeField("conversation_id", &j.ConversationID)
	decodeField("created_at", &j.CreatedAt)
	decodeField("started_at", &j.StartedAt)
	decodeField("completed_at", &j.CompletedAt)
	decodeField("finished_at", &j.FinishedAt)
	decodeField("elapsed_seconds", &j.ElapsedSeconds)
	decodeField("commit", &j.Commit)
	decodeField("commits", &j.Commits)
	if rawEC, ok := top["exit_code"]; ok && len(rawEC) > 0 && string(rawEC) != "null" {
		var ec int
		if err := json.Unmarshal(rawEC, &ec); err == nil {
			j.ExitCode = &ec
		} else {
			TolerantDecodeFallbacks.Add(1)
		}
	}
	decodeField("error", &j.Error)
	decodeField("origin", &j.Origin)
	decodeField("idempotency_key", &j.IdempotencyKey)
	decodeField("reason", &j.Reason)
	decodeField("hindsight_memory", &j.HindsightMemory)
	decodeField("queued_messages", &j.QueuedMessages)
	decodeField("delivered_messages", &j.DeliveredMessages)
	if rawLive, ok := top["live"]; ok && len(rawLive) > 0 && string(rawLive) != "null" {
		var liveObj map[string]json.RawMessage
		if err := json.Unmarshal(rawLive, &liveObj); err != nil {
			TolerantDecodeFallbacks.Add(1)
		} else {
			l := &JobLiveness{}
			if r, ok := liveObj["pid_alive"]; ok && len(r) > 0 && string(r) != "null" {
				var v bool
				if err := json.Unmarshal(r, &v); err == nil {
					l.PIDAlive = &v
				} else {
					TolerantDecodeFallbacks.Add(1)
				}
			}
			if r, ok := liveObj["pid_start_time_match"]; ok && len(r) > 0 && string(r) != "null" {
				var v bool
				if err := json.Unmarshal(r, &v); err == nil {
					l.PIDStartTimeMatch = &v
				} else {
					TolerantDecodeFallbacks.Add(1)
				}
			}
			if r, ok := liveObj["last_activity_at"]; ok && len(r) > 0 && string(r) != "null" {
				if err := json.Unmarshal(r, &l.LastActivityAt); err != nil {
					TolerantDecodeFallbacks.Add(1)
				}
			}
			if r, ok := liveObj["busy_child"]; ok && len(r) > 0 && string(r) != "null" {
				var v bool
				if err := json.Unmarshal(r, &v); err == nil {
					l.HasBusyChild = &v
				} else {
					TolerantDecodeFallbacks.Add(1)
				}
			}
			if r, ok := liveObj["compacting"]; ok && len(r) > 0 && string(r) != "null" {
				if err := json.Unmarshal(r, &l.Compacting); err != nil {
					TolerantDecodeFallbacks.Add(1)
				}
			}
			if r, ok := liveObj["child_count"]; ok && len(r) > 0 && string(r) != "null" {
				var v int32
				if err := json.Unmarshal(r, &v); err == nil {
					l.ChildCount = &v
				} else {
					TolerantDecodeFallbacks.Add(1)
				}
			}
			j.Live = l
		}
	}
	return nil
}

type ListFilter struct {
	Project string
	Status  []string
	Engine  string
}

// JobUsage represents token counts and cost of a job execution.
type JobUsage struct {
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	ReasoningTokens int64   `json:"reasoning_tokens"`
	CacheTokens     int64   `json:"cache_tokens"`
	Cost            float64 `json:"cost"`
}

// JobResult represents the final structured result of a job.
type JobResult struct {
	JobID    string `json:"job_id"`
	Status   string `json:"status"`
	Response string `json:"response"`
	Error    string `json:"error"`
	// Reason is the worker's recorded cause of a non-done terminal outcome
	// (engine error text, or the kill reason for stopped/timed-out jobs).
	Reason string    `json:"reason,omitempty"`
	Usage  *JobUsage `json:"usage,omitempty"`
}

// Event represents a Server-Sent Event emitted by GET /api/v1/jobs/{id}/events.
type Event struct {
	Kind           string `json:"kind"` // "status", "log", "end"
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

// WaitResult represents the outcome of waiting for jobs.
type WaitResult struct {
	JobIDs   []string          `json:"job_ids"`
	Statuses map[string]string `json:"statuses,omitempty"`
}

// Start submits a new job.
func (c *Client) Start(ctx context.Context, req StartRequest) (*Job, error) {
	var resp struct {
		Job *Job `json:"job"`
		// Start also returns command output envelope with data
		Data        *Job `json:"data"`
		JobEnvelope struct {
			JobID string `json:"job_id"`
		} `json:"job_envelope"`
	}
	var job Job
	_, err := c.do(ctx, http.MethodPost, "/api/v1/jobs", nil, req, &job)
	if err != nil {
		return nil, err
	}
	// If ID wasn't unmarshaled directly, inspect envelope
	if job.JobID == "" {
		_ = json.Unmarshal(job.Raw, &resp)
		if resp.Job != nil && resp.Job.JobID != "" {
			return resp.Job, nil
		}
		if resp.Data != nil && resp.Data.JobID != "" {
			return resp.Data, nil
		}
	}
	return &job, nil
}

// List retrieves jobs according to the filter.
func (c *Client) List(ctx context.Context, filter ListFilter) ([]Job, error) {
	q := make(url.Values)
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
	_, err := c.do(ctx, http.MethodGet, "/api/v1/jobs", q, nil, &wrapper)
	if err != nil {
		return nil, err
	}
	return wrapper.Jobs, nil
}

// Get retrieves a job by ID or unique prefix.
func (c *Client) Get(ctx context.Context, jobID string) (*Job, error) {
	var job Job
	path := fmt.Sprintf("/api/v1/jobs/%s", url.PathEscape(jobID))
	_, err := c.do(ctx, http.MethodGet, path, nil, nil, &job)
	if err != nil {
		return nil, err
	}
	return &job, nil
}

// Result retrieves the final result of a job.
func (c *Client) Result(ctx context.Context, jobID string) (*JobResult, error) {
	path := fmt.Sprintf("/api/v1/jobs/%s/result", url.PathEscape(jobID))
	var res JobResult
	_, err := c.do(ctx, http.MethodGet, path, nil, nil, &res)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Log reads log bytes starting from offset. Returns the log text and the next offset from Agent-Run-Log-Offset.
func (c *Client) Log(ctx context.Context, jobID string, offset uint64) (string, uint64, error) {
	text, next, _, err := c.LogPlanePortion(ctx, jobID, offset, "", 0)
	return text, next, err
}

// DefaultLogLimit is the default byte budget of a single log read when the
// caller does not specify one.
const DefaultLogLimit = 256 * 1024

// MaxLogLimit is the largest byte budget a single log read may request.
const MaxLogLimit = 4 * 1024 * 1024

// LogPortion reads up to `limit` bytes of job log starting from offset, cut at
// a full line, and reports whether more of the log remains. A limit of 0 keeps
// the worker's whole-rest behaviour.
func (c *Client) LogPortion(ctx context.Context, jobID string, offset uint64, limit uint64) (text string, nextOffset uint64, hasMore bool, err error) {
	return c.LogPlanePortion(ctx, jobID, offset, "", limit)
}

// LogPlane reads log bytes for a job filtered to a log plane ("" = worker
// default, "data", "control", or "all"), starting from offset. Returns the log
// text and the next offset from Agent-Run-Log-Offset.
func (c *Client) LogPlane(ctx context.Context, jobID string, offset uint64, plane string) (string, uint64, error) {
	text, next, _, err := c.LogPlanePortion(ctx, jobID, offset, plane, 0)
	return text, next, err
}

// LogPlanePortion is LogPlane bounded to `limit` bytes (0 = whole rest). It
// also reports whether more of the log remains past the returned portion.
func (c *Client) LogPlanePortion(ctx context.Context, jobID string, offset uint64, plane string, limit uint64) (string, uint64, bool, error) {
	path := fmt.Sprintf("/api/v1/jobs/%s/log", url.PathEscape(jobID))
	q := make(url.Values)
	if offset > 0 {
		q.Set("offset", strconv.FormatUint(offset, 10))
	}
	if plane != "" {
		q.Set("plane", plane)
	}
	if limit > 0 {
		q.Set("limit", strconv.FormatUint(limit, 10))
	}

	resp, body, err := c.doRaw(ctx, http.MethodGet, path, q, nil, nil)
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

	hasMore := resp.Header.Get("Agent-Run-Log-Has-More") == "true"
	return string(body), nextOffset, hasMore, nil
}

// Transcript returns the typed entries of the engine session (the "data" log
// plane) from offset on, as the worker wrote them, and the next offset.
func (c *Client) Transcript(ctx context.Context, jobID string, offset uint64) (json.RawMessage, uint64, error) {
	entries, next, _, err := c.TranscriptPortion(ctx, jobID, offset, 0)
	return entries, next, err
}

// TranscriptPortion is Transcript bounded to `limit` bytes (0 = whole rest). It
// also reports whether more of the transcript remains past the returned portion.
func (c *Client) TranscriptPortion(ctx context.Context, jobID string, offset uint64, limit uint64) (json.RawMessage, uint64, bool, error) {
	path := fmt.Sprintf("/api/v1/jobs/%s/log", url.PathEscape(jobID))
	q := url.Values{"plane": {"data"}, "format": {"json"}, "offset": {strconv.FormatUint(offset, 10)}}
	if limit > 0 {
		q.Set("limit", strconv.FormatUint(limit, 10))
	}
	var res struct {
		Entries json.RawMessage `json:"entries"`
		Offset  uint64          `json:"offset"`
		HasMore bool            `json:"has_more"`
	}
	if _, err := c.do(ctx, http.MethodGet, path, q, nil, &res); err != nil {
		return nil, 0, false, err
	}
	return res.Entries, res.Offset, res.HasMore, nil
}

// Events opens an SSE connection streaming events for the job.
// It closes the returned channel on completion, error, or context cancellation.
func (c *Client) Events(ctx context.Context, jobID string) (<-chan Event, error) {
	path := fmt.Sprintf("/api/v1/jobs/%s/events", url.PathEscape(jobID))
	reqURL := c.BaseURL + path

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("creating sse request: %w", err)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.streamingHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("connecting sse: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, parseAPIError(resp.StatusCode, body)
	}

	ch := make(chan Event, 16)
	go func() {
		defer func() {
			_ = resp.Body.Close()
			close(ch)
		}()

		reader := bufio.NewReader(resp.Body)
		var currentEvent string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")

			// Ignore keepalive comments
			if strings.HasPrefix(line, ":") {
				continue
			}

			if line == "" {
				currentEvent = ""
				continue
			}

			if strings.HasPrefix(line, "event:") {
				currentEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
				continue
			}

			if strings.HasPrefix(line, "data:") {
				data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				ev := Event{Kind: currentEvent}
				if currentEvent == "status" {
					var s struct {
						Status         string `json:"status"`
						ElapsedSeconds int64  `json:"elapsed_seconds"`
					}
					if json.Unmarshal([]byte(data), &s) == nil {
						ev.Status = s.Status
						ev.ElapsedSeconds = s.ElapsedSeconds
					}
				} else if currentEvent == "log" {
					var l struct {
						Offset uint64 `json:"offset"`
						Text   string `json:"text"`
					}
					if json.Unmarshal([]byte(data), &l) == nil {
						ev.Offset = l.Offset
						ev.Text = l.Text
					}
				} else if currentEvent == "end" {
					var e struct {
						Status string `json:"status"`
					}
					if json.Unmarshal([]byte(data), &e) == nil {
						ev.Status = e.Status
					}
				}

				select {
				case <-ctx.Done():
					return
				case ch <- ev:
				}

				if currentEvent == "end" {
					return
				}
			}
		}
	}()

	return ch, nil
}

// Kill terminates a running job.
func (c *Client) Kill(ctx context.Context, jobID string) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/kill", url.PathEscape(jobID))
	_, err := c.do(ctx, http.MethodPost, path, nil, struct{}{}, nil)
	return err
}

// RetryOptions carries the optional fields of a retry request.
type RetryOptions struct {
	// Model replaces the model of the job. Empty keeps it.
	Model string
	// Hindsight toggles hindsight for the retry (on|off).
	Hindsight string
	// HindsightQuery is a hindsight search query for the retry.
	HindsightQuery string
	// HindsightTurnSync stores the turns of the retry as they end. Nil keeps
	// the setting of the job.
	HindsightTurnSync *bool
	// Compact compacts the conversation before the retry is started. A false
	// value starts the retry without compaction. Nil uses the compaction rules
	// of the Job and Agent.
	Compact *bool
	// Credentials carries the per-run credentials for this retry attempt.
	// A non-nil empty payload clears the daemon's expected-credentials marker.
	Credentials *RunCredsPayload
}

// Retry retries a job with an optional follow-up prompt.
func (c *Client) Retry(ctx context.Context, jobID string, prompt string) error {
	return c.RetryWithOptions(ctx, jobID, prompt, RetryOptions{})
}

// RetryWithOptions retries a job with an optional follow-up prompt and hindsight options.
func (c *Client) RetryWithOptions(ctx context.Context, jobID string, prompt string, opts RetryOptions) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/retry", url.PathEscape(jobID))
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
	_, err := c.do(ctx, http.MethodPost, path, nil, body, nil)
	return err
}

// Commit commits uncommitted changes in a job's worktree.
func (c *Client) Commit(ctx context.Context, jobID string, message string, only, exclude []string) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/commit", url.PathEscape(jobID))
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
	_, err := c.do(ctx, http.MethodPost, path, nil, body, nil)
	return err
}

// Discard deletes untracked files from a job's worktree.
func (c *Client) Discard(ctx context.Context, jobID string, files []string) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/discard", url.PathEscape(jobID))
	body := map[string]any{
		"paths": files,
	}
	_, err := c.do(ctx, http.MethodPost, path, nil, body, nil)
	return err
}

// Clean deletes the worktree of a job.
func (c *Client) Clean(ctx context.Context, jobID string, force, purgeLog bool) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/clean", url.PathEscape(jobID))
	q := make(url.Values)
	if force {
		q.Set("force", "true")
	}
	if purgeLog {
		q.Set("purge_log", "true")
	}
	_, err := c.do(ctx, http.MethodDelete, path, q, nil, nil)
	return err
}

// Repair repairs an orphaned git worktree for a specific job.
func (c *Client) Repair(ctx context.Context, jobID string) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/repair", url.PathEscape(jobID))
	_, err := c.do(ctx, http.MethodPost, path, nil, struct{}{}, nil)
	return err
}

// RepairAll repairs all orphaned git worktrees across jobs.
func (c *Client) RepairAll(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodPost, "/api/v1/jobs/repair", nil, struct{}{}, nil)
	return err
}

// Review initiates a code review of a job's changes.
func (c *Client) Review(ctx context.Context, jobID string, reviewerModel string) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/review", url.PathEscape(jobID))
	body := map[string]any{}
	if reviewerModel != "" {
		body["reviewer_model"] = reviewerModel
	}
	_, err := c.do(ctx, http.MethodPost, path, nil, body, nil)
	return err
}

// Export streams the exported change set of the job as raw bytes. `format` is
// one of "tar" (a git archive tar stream, which the operator gzips and serves
// as "<job>-<jobID>.tar.gz") or "patch" (a git format-patch stream served as
// "<job>-<jobID>.patch"); any other value is rejected by the operator before
// the worker is called, so pass only known formats. A non-empty message
// commits the job's uncommitted changes with that message before exporting
// (the worker refuses an export of a dirty worktree without one); it is
// forwarded to the worker in both formats. Caller must close the returned
// io.ReadCloser.
func (c *Client) Export(ctx context.Context, jobID, format, message string) (io.ReadCloser, error) {
	path := fmt.Sprintf("/api/v1/jobs/%s/export", url.PathEscape(jobID))
	q := url.Values{}
	if format != "" {
		q.Set("format", format)
	}
	if message != "" {
		q.Set("message", message)
	}
	reqURL := c.BaseURL + path + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("creating export request: %w", err)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.streamingHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("executing export request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, parseAPIError(resp.StatusCode, body)
	}

	return resp.Body, nil
}

// Diff returns the git diff of the job's worktree.
func (c *Client) Diff(ctx context.Context, jobID string, stat bool) (string, error) {
	path := fmt.Sprintf("/api/v1/jobs/%s/diff", url.PathEscape(jobID))
	q := make(url.Values)
	if stat {
		q.Set("stat", "true")
	}

	var raw string
	_, err := c.do(ctx, http.MethodGet, path, q, nil, &raw)
	if err != nil {
		return "", err
	}
	return unwrapDiffText(raw), nil
}

// unwrapDiffText extracts the diff text from the worker's answer, which is the
// plain diff or a JSON envelope {"data":{"diff":...}} / {"diff":...}.
func unwrapDiffText(raw string) string {
	var wrapper struct {
		Data struct {
			Diff string `json:"diff"`
		} `json:"data"`
		Diff string `json:"diff"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapper); err == nil {
		if wrapper.Data.Diff != "" {
			return wrapper.Data.Diff
		}
		if wrapper.Diff != "" {
			return wrapper.Diff
		}
	}
	return raw
}

// DiffTooLargeError is returned by DiffLimited when the worker's diff answer
// is larger than the limit the caller can serve.
type DiffTooLargeError struct {
	// Limit is the size limit in bytes the diff exceeded.
	Limit int64
}

// Error implements error.
func (e *DiffTooLargeError) Error() string {
	return fmt.Sprintf("the diff is larger than the %d byte limit", e.Limit)
}

// DiffLimited is Diff with a size limit on the worker's answer: the body is
// read at most limit+1 bytes, and a body over the limit fails with
// DiffTooLargeError instead of being read in full, so a caller can answer
// "too large" for a diff it does not serve. A non-2xx answer from the worker
// is an API error, as for every other call.
func (c *Client) DiffLimited(ctx context.Context, jobID string, stat bool, limit int64) (string, error) {
	path := fmt.Sprintf("/api/v1/jobs/%s/diff", url.PathEscape(jobID))
	q := make(url.Values)
	if stat {
		q.Set("stat", "true")
	}
	reqURL := c.BaseURL + path + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return "", fmt.Errorf("creating diff request: %w", err)
	}

	// Forward the request id the server put into the context, so a line of
	// the server and a line of the daemon can be joined by it.
	if requestID := logging.RequestIDFromContext(ctx); requestID != "" {
		req.Header.Set("X-Request-Id", requestID)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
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

// FileEntry is one entry of a worktree listing as the worker reports it.
type FileEntry struct {
	// Name is the path relative to the listed directory.
	Name string `json:"name"`
	// Type is "f" (file), "d" (directory) or "l" (symbolic link).
	Type  string `json:"type"`
	Size  int64  `json:"size"`
	Mtime string `json:"mtime,omitempty"`
}

// Files lists the entries of a directory of the job's worktree (the root by default).
func (c *Client) Files(ctx context.Context, jobID string, pathFilter string, depth *uint32) ([]FileEntry, error) {
	return c.listFiles(ctx, fmt.Sprintf("/api/v1/jobs/%s/files", url.PathEscape(jobID)), pathFilter, depth)
}

// listFiles lists the files of the folder of a job or session.
func (c *Client) listFiles(ctx context.Context, path, pathFilter string, depth *uint32) ([]FileEntry, error) {
	q := make(url.Values)
	if pathFilter != "" {
		q.Set("path", pathFilter)
	}
	if depth != nil {
		q.Set("depth", strconv.FormatUint(uint64(*depth), 10))
	}

	// The worker answers with its command envelope: data = {path, entries: [{name,type,size,mtime}]}.
	var wrapper struct {
		Entries []FileEntry `json:"entries"`
	}
	if _, err := c.do(ctx, http.MethodGet, path, q, nil, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Entries, nil
}

// Cat reads a file from the job's worktree.
func (c *Client) Cat(ctx context.Context, jobID, filePath string, lines string, maxBytes *uint64) (string, error) {
	return c.readFile(ctx, fmt.Sprintf("/api/v1/jobs/%s/cat", url.PathEscape(jobID)), filePath, lines, maxBytes)
}

// readFile reads one file of the folder of a job or session.
func (c *Client) readFile(ctx context.Context, path, filePath, lines string, maxBytes *uint64) (string, error) {
	q := make(url.Values)
	q.Set("path", filePath)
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
	// The worker answers with its command envelope: data = {path, content, truncated}.
	var env struct {
		Data *struct {
			Content string `json:"content"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(raw), &env); err == nil && env.Data != nil {
		return env.Data.Content, nil
	}
	return raw, nil
}

// Fetch streams a read-only tar archive of the job's worktree (or the selected
// paths) as raw bytes. It is bounded and secret-masked by the worker exactly as
// the worker's own HTTP archive route, and the masked paths are returned too.
// The caller must close the returned io.ReadCloser.
func (c *Client) Fetch(ctx context.Context, jobID string, paths []string) (io.ReadCloser, []string, error) {
	path := fmt.Sprintf("/api/v1/jobs/%s/archive", url.PathEscape(jobID))
	q := url.Values{}
	for _, p := range paths {
		q.Add("path", p)
	}
	reqURL := c.BaseURL + path
	if len(q) > 0 {
		reqURL += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("creating fetch request: %w", err)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.streamingHTTPClient().Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("executing fetch request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, nil, parseAPIError(resp.StatusCode, body)
	}
	masked := []string{}
	if h := resp.Header.Get("x-archive-masked"); h != "" {
		masked = strings.Split(h, ",")
	}
	return resp.Body, masked, nil
}

// Wait waits for jobs to finish.
func (c *Client) Wait(ctx context.Context, ids []string, deadline string) (*WaitResult, error) {
	req := WaitRequest{
		JobIDs:  ids,
		Timeout: deadline,
	}
	var res WaitResult
	_, err := c.do(ctx, http.MethodPost, "/api/v1/jobs/wait", nil, req, &res)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// MessageResult reports how the worker handled a message for a job.
type MessageResult struct {
	// Delivered is true when the message reached the job's running turn.
	Delivered bool `json:"delivered,omitempty"`
	// Queued is true when the message was queued for the job's next turn.
	Queued bool `json:"queued,omitempty"`
	// Delivery is the worker's own label for what happened with the message:
	// "live" (stored in the engine's conversation and seen in the turn that is
	// running right now), "stored" (saved in the conversation, seen at the next
	// step or turn) or "queued" (held by the worker, delivered at the next
	// resume or retry). Empty for older workers that answer only the flags.
	Delivery string `json:"delivery,omitempty"`
}

// Message delivers a message to a job's queue (POST /api/v1/jobs/{id}/message).
// The worker reports how it handled the message: the delivered/queued flags
// plus a delivery label ("live", "stored" or "queued"); older workers answer
// without the label, which the caller falls back to the flags.
func (c *Client) Message(ctx context.Context, jobID, text string) (*MessageResult, error) {
	path := fmt.Sprintf("/api/v1/jobs/%s/message", url.PathEscape(jobID))
	body := map[string]string{
		"message": text,
	}
	var res MessageResult
	if _, err := c.do(ctx, http.MethodPost, path, nil, body, &res); err != nil {
		return nil, err
	}
	return &res, nil
}
