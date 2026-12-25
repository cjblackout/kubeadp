// Copyright Contributors to the kubeadp project

package fake

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// RequestRecord captures details of an HTTP request received by the fake worker.
type RequestRecord struct {
	Method        string
	Path          string
	Authorization string
	Header        http.Header
	Query         url.Values
	Body          []byte
}

// InjectedFailure defines a configured failure for a route.
type InjectedFailure struct {
	Status  int
	Code    string
	Message string
}

// Worker is an in-memory httptest fake implementing the kubeadp-agent worker HTTP API.
type Worker struct {
	server *httptest.Server
	mu     sync.RWMutex

	// Token required for authenticated routes (empty: allow unauthenticated)
	Token string

	// Captured requests
	requests []RequestRecord

	// Failure injection: key is "METHOD /path" or "METHOD /path/prefix"
	failures map[string]InjectedFailure

	// In-memory state
	jobSeq              uint64
	jobs                map[string]*kubeadp.Job
	jobLogs             map[string][]byte
	jobResults          map[string]*kubeadp.JobResult
	jobFiles            map[string][]string
	jobTodos            map[string][]kubeadp.TodoItem
	jobDiffs            map[string]string
	jobCommits          map[string]string
	sessions            map[string]*kubeadp.Session
	sessionLogs         map[string]string
	models              []kubeadp.ModelEntry
	projects            []kubeadp.ProjectEntry
	capabilities        *kubeadp.CapabilitiesResponse
	quota               *kubeadp.QuotaResponse
	quotaV2             kubeadpQuotaState
	serverInfo          *kubeadp.ServerInfo
	rcStatus            kubeadp.RemoteControlStatus
	authStatus          kubeadp.AuthStatusResponse
	authStart           *kubeadp.AuthStartResponse
	jobAccessTokens     map[string]kubeadp.AccessTokenSpec
	sessionAccessTokens map[string]kubeadp.AccessTokenSpec
	// jobStartCompactBeforeRetry records the compact_before_retry value received
	// in each job's start request (nil when the request did not set it).
	jobStartCompactBeforeRetry map[string]*bool
	// jobRetryCompact records the compact value received in each job's retry
	// request (nil when the request did not set it).
	jobRetryCompact map[string]*bool
	jobRunCreds     map[string]kubeadp.RunCredsPayload
	sessionRunCreds map[string]kubeadp.RunCredsPayload
}

// kubeadpQuotaState holds the quota.v2 snapshot/decision/decisions for the fake worker.
type kubeadpQuotaState struct {
	snapshots    []kubeadp.QuotaSnapshot
	decision     *kubeadp.QuotaDecision
	decisions    []kubeadp.QuotaDecision
	refreshCount int
	lastRefresh  time.Time
}

// New creates and starts a new in-memory fake Worker.
func New(token string) *Worker {
	w := &Worker{
		Token:                      token,
		requests:                   make([]RequestRecord, 0),
		failures:                   make(map[string]InjectedFailure),
		jobs:                       make(map[string]*kubeadp.Job),
		jobLogs:                    make(map[string][]byte),
		jobResults:                 make(map[string]*kubeadp.JobResult),
		jobFiles:                   make(map[string][]string),
		jobTodos:                   make(map[string][]kubeadp.TodoItem),
		jobDiffs:                   make(map[string]string),
		jobCommits:                 make(map[string]string),
		sessions:                   make(map[string]*kubeadp.Session),
		sessionLogs:                make(map[string]string),
		jobAccessTokens:            make(map[string]kubeadp.AccessTokenSpec),
		sessionAccessTokens:        make(map[string]kubeadp.AccessTokenSpec),
		jobRunCreds:                make(map[string]kubeadp.RunCredsPayload),
		sessionRunCreds:            make(map[string]kubeadp.RunCredsPayload),
		jobStartCompactBeforeRetry: make(map[string]*bool),
		jobRetryCompact:            make(map[string]*bool),
		rcStatus: kubeadp.RemoteControlStatus{
			Enabled: false,
		},
		authStatus: kubeadp.AuthStatusResponse{
			Authenticated: true,
		},
	}

	w.initDefaults()
	w.server = httptest.NewServer(http.HandlerFunc(w.handleHTTP))
	return w
}

// URL returns the base HTTP URL of the fake worker.
func (w *Worker) URL() string {
	return w.server.URL
}

// Close shuts down the fake worker.
func (w *Worker) Close() {
	w.server.Close()
}

// AddJob registers or updates a job in the fake worker.
func (w *Worker) AddJob(job *kubeadp.Job) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.jobs[job.JobID] = job
}

// SetLog sets the log of a job.
func (w *Worker) SetLog(jobID string, log []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.jobLogs[jobID] = log
}

// SetResult sets the result for a job.
func (w *Worker) SetResult(jobID string, res *kubeadp.JobResult) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.jobResults[jobID] = res
}

// StartCompactBeforeRetry returns the compact_before_retry value the fake worker
// received in the start request of the given job (nil when it was not set).
func (w *Worker) StartCompactBeforeRetry(jobID string) *bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.jobStartCompactBeforeRetry[jobID]
}

// RetryCompact returns the compact value the fake worker received in the most
// recent retry request of the given job (nil when it was not set).
func (w *Worker) RetryCompact(jobID string) *bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.jobRetryCompact[jobID]
}

// SetTodos sets the todo items for a job.
func (w *Worker) SetTodos(jobID string, todos []kubeadp.TodoItem) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.jobTodos[jobID] = todos
}

// SetCommit records that the job's worktree has been committed to the given
// git sha, so a subsequent export without a message no longer answers
// export_uncommitted (a committed worktree is exportable). This mirrors what
// the controller's commit action does on the real worker.
func (w *Worker) SetCommit(jobID, sha string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if sha == "" {
		sha = "fake-commit"
	}
	w.jobCommits[jobID] = sha
}

// SetDiff sets the diff text for a job.
func (w *Worker) SetDiff(jobID string, diff string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.jobDiffs[jobID] = diff
}

// SetModels sets available models on the worker.
func (w *Worker) SetModels(models []kubeadp.ModelEntry) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.models = models
}

// SetProjects sets projects on the worker.
func (w *Worker) SetProjects(projects []kubeadp.ProjectEntry) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.projects = projects
}

// SetQuota sets the quota response on the worker.
func (w *Worker) SetQuota(q *kubeadp.QuotaResponse) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.quota = q
}

// SetQuotaV2 sets the provider quota snapshot and decision returned by GET /api/v1/quota
// and POST /api/v1/quota/refresh. When set, GET /quota also reports them alongside the
// legacy buckets.
func (w *Worker) SetQuotaV2(snapshots []kubeadp.QuotaSnapshot, decision *kubeadp.QuotaDecision) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.quotaV2.snapshots = snapshots
	w.quotaV2.decision = decision
}

// SetQuotaDecision sets the decision returned by GET /api/v1/quota/decisions and the
// decision embedded in GET /api/v1/quota.
func (w *Worker) SetQuotaDecision(d *kubeadp.QuotaDecision) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.quotaV2.decision = d
}

// SetQuotaDecisions sets the decision history returned by GET /api/v1/quota/decisions.
func (w *Worker) SetQuotaDecisions(list []kubeadp.QuotaDecision) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.quotaV2.decisions = list
}

// QuotaRefreshCount returns how many times POST /api/v1/quota/refresh has been called.
func (w *Worker) QuotaRefreshCount() int {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.quotaV2.refreshCount
}

// SetServerInfo sets the info snapshot on the worker.
func (w *Worker) SetServerInfo(info *kubeadp.ServerInfo) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.serverInfo = info
}

// SetRemoteControlStatus sets remote control status on the worker.
func (w *Worker) SetRemoteControlStatus(rc kubeadp.RemoteControlStatus) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rcStatus = rc
}

// SetAuthStatus sets auth status on the worker.
func (w *Worker) SetAuthStatus(auth kubeadp.AuthStatusResponse) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.authStatus = auth
}

// SetAuthStart configures the response returned by POST /auth/start. When nil
// (the default) the worker answers "already authenticated".
func (w *Worker) SetAuthStart(resp *kubeadp.AuthStartResponse) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.authStart = resp
}

// InjectFailure sets a forced failure for "METHOD /path".
func (w *Worker) InjectFailure(key string, f InjectedFailure) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failures[key] = f
}

// ClearFailures removes all injected failures.
func (w *Worker) ClearFailures() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failures = make(map[string]InjectedFailure)
}

// Requests returns a copy of all recorded requests.
func (w *Worker) Requests() []RequestRecord {
	w.mu.RLock()
	defer w.mu.RUnlock()
	copied := make([]RequestRecord, len(w.requests))
	copy(copied, w.requests)
	return copied
}

func (w *Worker) initDefaults() {
	w.capabilities = &kubeadp.CapabilitiesResponse{
		Capabilities: []kubeadp.CapabilityTable{
			{
				Engine: "opencode",
				Endpoints: map[string]string{
					"job.start":        "native",
					"job.status":       "native",
					"job.events":       "native",
					"session.start":    "emulated",
					"session.stop":     "emulated",
					"session.message":  "native",
					"a2a.send_message": "native",
					"a2a.inject":       "native",
				},
				InjectChannels: []string{"hook", "tool_result", "idle_turn"},
			},
			{
				Engine: "antigravity",
				Endpoints: map[string]string{
					"job.start":        "native",
					"job.status":       "native",
					"session.start":    "emulated",
					"session.message":  "emulated",
					"a2a.send_message": "native",
					"a2a.inject":       "native",
				},
				InjectChannels: []string{"hook", "tool_result", "idle_turn"},
			},
			{
				Engine:    "claude-code",
				Transport: "pty",
				Endpoints: map[string]string{
					"job.start":        "native",
					"job.status":       "native",
					"session.start":    "native",
					"session.message":  "native",
					"a2a.send_message": "native",
					"a2a.inject":       "native",
				},
				InjectChannels: []string{"hook", "tool_result", "idle_turn"},
			},
		},
		Defaults: map[string]string{
			"job":     "opencode",
			"session": "claude-code",
		},
	}

	w.models = []kubeadp.ModelEntry{
		{ID: "mock/mock-1", Name: "Mock 1", Provider: "mock"},
		{ID: "claude-3-7-sonnet", Name: "Claude 3.7", Provider: "anthropic"},
	}

	w.projects = []kubeadp.ProjectEntry{
		{Name: "workspace", Branch: "main", Head: "abcdef0"},
	}

	w.serverInfo = &kubeadp.ServerInfo{
		Server: map[string]any{"version": "0.1.0"},
	}

	w.quota = &kubeadp.QuotaResponse{
		Buckets: []kubeadp.QuotaEntry{
			{Name: "default", Used: 10, Limit: 100, Remaining: 90, Percent: 10.0},
		},
	}
}

func (w *Worker) handleHTTP(rw http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	record := RequestRecord{
		Method:        req.Method,
		Path:          req.URL.Path,
		Authorization: req.Header.Get("Authorization"),
		Header:        req.Header.Clone(),
		Query:         req.URL.Query(),
		Body:          body,
	}

	w.mu.Lock()
	w.requests = append(w.requests, record)
	w.mu.Unlock()

	// Handle unauthenticated routes first
	if req.URL.Path == "/healthz" || req.URL.Path == "/readyz" {
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte("ok\n"))
		return
	}

	// Auth check for /api/v1 routes
	if w.Token != "" {
		expected := "Bearer " + w.Token
		if record.Authorization != expected {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"code":  "unauthorized",
				"error": "unauthorized",
			})
			return
		}
	}

	// Check failure injection
	routeKey := fmt.Sprintf("%s %s", req.Method, req.URL.Path)
	w.mu.RLock()
	failure, hasFailure := w.failures[routeKey]
	w.mu.RUnlock()
	if hasFailure {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(failure.Status)
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"code":  failure.Code,
			"error": failure.Message,
		})
		return
	}

	// Route dispatch
	p := req.URL.Path
	m := req.Method

	switch {
	// Jobs
	case m == http.MethodPost && p == "/api/v1/jobs":
		w.handleJobStart(rw, body)
	case m == http.MethodGet && p == "/api/v1/jobs":
		w.handleJobList(rw, req.URL.Query())
	case m == http.MethodPost && p == "/api/v1/jobs/wait":
		w.handleJobWait(rw, body)
	case m == http.MethodPost && p == "/api/v1/jobs/repair":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"repaired": true}})
	case strings.HasPrefix(p, "/api/v1/jobs/"):
		w.handleJobSubroute(rw, req, p, m, body)

	// Capabilities
	case m == http.MethodGet && p == "/api/v1/capabilities":
		w.mu.RLock()
		caps := w.capabilities
		w.mu.RUnlock()
		w.writeJSON(rw, http.StatusOK, caps)

	// System
	case m == http.MethodGet && p == "/api/v1/info":
		w.mu.RLock()
		info := w.serverInfo
		w.mu.RUnlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": info})
	case m == http.MethodGet && p == "/api/v1/models":
		w.mu.RLock()
		mods := w.models
		w.mu.RUnlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"models": mods}})
	case m == http.MethodGet && p == "/api/v1/quota":
		w.handleQuota(rw)
	case m == http.MethodPost && p == "/api/v1/quota/refresh":
		w.handleQuotaRefresh(rw)
	case m == http.MethodGet && p == "/api/v1/quota/decisions":
		w.handleQuotaDecisions(rw)
	case m == http.MethodGet && p == "/api/v1/projects":
		w.mu.RLock()
		projs := w.projects
		w.mu.RUnlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"projects": projs}})
	case m == http.MethodPost && p == "/api/v1/gc":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"removed_jobs": 0, "dry_run": false}})
	case m == http.MethodPost && p == "/api/v1/init":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{}})

	// Auth
	case m == http.MethodGet && p == "/api/v1/auth/status":
		w.mu.RLock()
		st := w.authStatus
		w.mu.RUnlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": st})
	case m == http.MethodPost && p == "/api/v1/auth":
		w.mu.RLock()
		start := w.authStart
		w.mu.RUnlock()
		if start != nil {
			w.writeJSON(rw, http.StatusOK, map[string]any{"data": start})
			break
		}
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"authenticated": true}})
	case m == http.MethodPost && p == "/api/v1/auth/code":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"authenticated": true}})
	case m == http.MethodPost && p == "/api/v1/auth/cancel":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"cancelled": true}})

	// Remote Control
	case m == http.MethodPost && p == "/api/v1/remote-control/enable":
		w.mu.Lock()
		w.rcStatus.Enabled = true
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"enabled": true}})
	case m == http.MethodPost && p == "/api/v1/remote-control/disable":
		w.mu.Lock()
		w.rcStatus.Enabled = false
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"enabled": false}})
	case m == http.MethodGet && p == "/api/v1/remote-control/status":
		w.mu.RLock()
		st := w.rcStatus
		w.mu.RUnlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": st})

	// Sessions
	case strings.HasPrefix(p, "/api/v1/sessions"):
		w.handleSessionRoutes(rw, req, p, m, body)

	// Runs
	case strings.HasPrefix(p, "/api/v1/runs/"):
		w.handleRunRoutes(rw, req, p, m, body)

	default:
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"code":  "not_found",
			"error": "not found",
		})
	}
}

func (w *Worker) handleJobStart(rw http.ResponseWriter, body []byte) {
	var req kubeadp.StartRequest
	if err := json.Unmarshal(body, &req); err != nil {
		w.writeError(rw, http.StatusBadRequest, "invalid_body", "failed to parse request")
		return
	}

	id := fmt.Sprintf("%08x", atomic.AddUint64(&w.jobSeq, 1))
	job := &kubeadp.Job{
		JobID:          id,
		Status:         "running",
		Project:        req.Project,
		Prompt:         req.Prompt,
		Engine:         req.Engine,
		CreatedAt:      time.Now().UTC().Format(time.RFC3339),
		IdempotencyKey: req.IdempotencyKey,
	}
	if job.Engine == "" {
		job.Engine = "opencode"
	}

	w.mu.Lock()
	w.jobs[id] = job
	w.jobStartCompactBeforeRetry[id] = req.CompactBeforeRetry
	if req.Access != nil {
		w.jobAccessTokens[id] = *req.Access
	}
	if req.Credentials != nil {
		w.jobRunCreds[id] = *req.Credentials
	}
	w.jobLogs[id] = []byte("starting job...\n")
	w.jobResults[id] = &kubeadp.JobResult{
		JobID:    id,
		Status:   "done",
		Response: "completed successfully",
		Usage: &kubeadp.JobUsage{
			InputTokens:  100,
			OutputTokens: 200,
			Cost:         0.005,
		},
	}
	w.mu.Unlock()

	// Return command envelope with data.job
	w.writeJSON(rw, http.StatusOK, map[string]any{
		"stdout_lines": []string{fmt.Sprintf("Job ID:       %s", id)},
		"exit_code":    0,
		"data": map[string]any{
			"job": job,
		},
	})
}

func (w *Worker) handleJobList(rw http.ResponseWriter, q url.Values) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	projectFilter := q.Get("project")
	engineFilter := q.Get("engine")
	statuses := q["status"]

	var res []kubeadp.Job
	for _, j := range w.jobs {
		if projectFilter != "" && j.Project != projectFilter {
			continue
		}
		if engineFilter != "" && j.Engine != engineFilter {
			continue
		}
		if len(statuses) > 0 {
			matched := false
			for _, s := range statuses {
				if j.Status == s {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		res = append(res, *j)
	}

	w.writeJSON(rw, http.StatusOK, map[string]any{
		"data": map[string]any{
			"jobs": res,
		},
	})
}

func (w *Worker) handleJobWait(rw http.ResponseWriter, body []byte) {
	var req kubeadp.WaitRequest
	_ = json.Unmarshal(body, &req)

	w.mu.RLock()
	defer w.mu.RUnlock()

	statuses := make(map[string]string)
	for _, id := range req.JobIDs {
		if j, ok := w.jobs[id]; ok {
			statuses[id] = j.Status
		} else {
			statuses[id] = "unknown"
		}
	}

	w.writeJSON(rw, http.StatusOK, map[string]any{
		"data": map[string]any{
			"job_ids":  req.JobIDs,
			"statuses": statuses,
		},
	})
}

func (w *Worker) handleJobSubroute(rw http.ResponseWriter, req *http.Request, p, m string, body []byte) {
	sub := strings.TrimPrefix(p, "/api/v1/jobs/")
	parts := strings.SplitN(sub, "/", 2)
	jobID := parts[0]

	w.mu.Lock()
	job, exists := w.jobs[jobID]
	w.mu.Unlock()

	if !exists {
		w.writeError(rw, http.StatusNotFound, "not_found", fmt.Sprintf("no such job: '%s'", jobID))
		return
	}

	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	switch {
	case m == http.MethodGet && action == "":
		w.writeJSON(rw, http.StatusOK, map[string]any{
			"data": map[string]any{"job": job},
		})
	case m == http.MethodDelete && action == "clean":
		w.mu.Lock()
		delete(w.jobs, jobID)
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"cleaned": true}})
	case m == http.MethodPut && action == "access-token":
		var spec kubeadp.AccessTokenSpec
		if err := json.Unmarshal(body, &spec); err != nil {
			w.writeError(rw, http.StatusBadRequest, "invalid_body", "failed to parse request")
			return
		}
		w.mu.Lock()
		w.jobAccessTokens[jobID] = spec
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"installed": true}})
	case m == http.MethodDelete && action == "access-token":
		w.mu.Lock()
		delete(w.jobAccessTokens, jobID)
		w.mu.Unlock()
		rw.WriteHeader(http.StatusNoContent)
	case m == http.MethodPut && action == "credentials":
		w.mu.RLock()
		st := job.Status
		w.mu.RUnlock()
		if st == "done" || st == "completed" || st == "failed" || st == "killed" || st == "self-terminated" || st == "incomplete" {
			w.writeError(rw, http.StatusConflict, "job_finished", "cannot deliver credentials to a finished job")
			return
		}
		var payload kubeadp.RunCredsPayload
		if err := json.Unmarshal(body, &payload); err != nil {
			w.writeError(rw, http.StatusBadRequest, "invalid_body", "failed to parse request")
			return
		}
		w.mu.Lock()
		w.jobRunCreds[jobID] = payload
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"installed": true}})
	case m == http.MethodDelete && action == "credentials":
		w.mu.Lock()
		delete(w.jobRunCreds, jobID)
		w.mu.Unlock()
		rw.WriteHeader(http.StatusNoContent)
	case m == http.MethodPost && action == "kill":
		w.mu.Lock()
		job.Status = "killed"
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"killed": true}})
	case m == http.MethodPost && action == "retry":
		var retryReq struct {
			Compact     *bool                    `json:"compact"`
			Credentials *kubeadp.RunCredsPayload `json:"credentials"`
		}
		_ = json.Unmarshal(body, &retryReq)
		w.mu.Lock()
		job.Status = "running"
		w.jobRetryCompact[jobID] = retryReq.Compact
		if retryReq.Credentials != nil {
			if len(retryReq.Credentials.Items) == 0 {
				delete(w.jobRunCreds, jobID)
			} else {
				w.jobRunCreds[jobID] = *retryReq.Credentials
			}
		}
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"retried": true}})
	case m == http.MethodPost && action == "repair":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"repaired": true}})
	case m == http.MethodPost && action == "commit":
		w.mu.Lock()
		if _, ok := w.jobCommits[jobID]; !ok {
			w.jobCommits[jobID] = "fake-commit"
		}
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"committed": true}})
	case m == http.MethodPost && action == "discard":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"discarded": true}})
	case m == http.MethodPost && action == "review":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"reviewed": true}})
	case m == http.MethodPost && action == "message":
		// Mirrors the worker: a message reaches the running turn of a running
		// job and is queued for the next turn otherwise.
		w.mu.RLock()
		running := job.Status == "running"
		w.mu.RUnlock()
		if running {
			w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"delivered": true}})
		} else {
			w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"queued": true}})
		}
	case m == http.MethodGet && action == "result":
		w.mu.RLock()
		res := w.jobResults[jobID]
		w.mu.RUnlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": res})
	case m == http.MethodGet && action == "log":
		offset := uint64(0)
		if off := req.URL.Query().Get("offset"); off != "" {
			offset, _ = strconv.ParseUint(off, 10, 64)
		}
		w.mu.RLock()
		logs := w.jobLogs[jobID]
		w.mu.RUnlock()

		if offset > uint64(len(logs)) {
			offset = uint64(len(logs))
		}
		slice := logs[offset:]
		nextOffset := offset + uint64(len(slice))

		if req.URL.Query().Get("format") == "json" {
			entries := []map[string]string{}
			if text := strings.TrimSpace(string(slice)); text != "" {
				entries = append(entries, map[string]string{"plane": "data", "kind": "assistant", "text": text})
			}
			w.writeJSON(rw, http.StatusOK, map[string]any{"entries": entries, "offset": nextOffset})
			return
		}

		rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
		rw.Header().Set("Agent-Run-Log-Offset", strconv.FormatUint(nextOffset, 10))
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write(slice)
	case m == http.MethodGet && action == "diff":
		stat := req.URL.Query().Get("stat") == "true"
		w.mu.RLock()
		diff := w.jobDiffs[jobID]
		w.mu.RUnlock()
		if stat {
			w.writeJSON(rw, http.StatusOK, map[string]any{
				"data": map[string]any{"diff": diff, "stat": true},
			})
		} else {
			rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(diff))
		}
	case m == http.MethodGet && action == "files":
		w.mu.RLock()
		files := w.jobFiles[jobID]
		w.mu.RUnlock()
		if files == nil {
			files = []string{"README.md"}
		}
		// The real worker's shape: data = {path, entries: [{name,type,size,mtime}]}.
		entries := make([]map[string]any, 0, len(files))
		for _, name := range files {
			entries = append(entries, map[string]any{"name": name, "type": "f", "size": 0, "mtime": "2026-01-01T00:00:00Z"})
		}
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"path": ".", "entries": entries}})
	case m == http.MethodGet && action == "cat":
		filePath := req.URL.Query().Get("path")
		// The real worker's shape: data = {path, content, truncated}.
		w.writeJSON(rw, http.StatusOK, map[string]any{
			"stdout_lines": []string{},
			"data":         map[string]any{"path": filePath, "content": fmt.Sprintf("content of %s\n", filePath), "truncated": false},
		})
	case m == http.MethodGet && action == "export":
		// The real worker refuses to export a dirty worktree without a commit
		// message and commits it first when one is given (command export.rs).
		// The fake mirrors that: uncommitted + no message -> export_uncommitted;
		// a message commits (records a commit) and then exports.
		w.mu.Lock()
		_, alreadyCommitted := w.jobCommits[jobID]
		commitMsg := req.URL.Query().Get("message")
		if commitMsg != "" && !alreadyCommitted {
			w.jobCommits[jobID] = commitMsg
			alreadyCommitted = true
		}
		uncommitted := !alreadyCommitted
		w.mu.Unlock()
		if uncommitted {
			w.writeError(rw, http.StatusBadRequest, "export_uncommitted",
				"Job has uncommitted changes: pass a commit message to export them")
			return
		}
		rw.Header().Set("Content-Type", "application/octet-stream")
		rw.WriteHeader(http.StatusOK)
		body := "fake-tar-export-content"
		if req.URL.Query().Get("format") != "tar" {
			// The real worker treats any non-"tar" format as a git patch
			// stream (format=patch is the default).
			body = "fake-patch-content"
		}
		_, _ = rw.Write([]byte(body))
	case m == http.MethodGet && action == "events":
		w.handleSSEEvents(rw, req, job)
	case m == http.MethodPost && action == "interrupt":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"interrupted": true}})
	case m == http.MethodPost && action == "pause":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"paused": true}})
	case m == http.MethodPost && action == "compact":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"compacted": true}})
	case m == http.MethodPost && action == "fork":
		// A job fork creates a real worker job record: a finished, idle git
		// worktree on its own branch (agent-run/<id>) at the source HEAD,
		// carrying the source's uncommitted state. The controller then reads
		// the record via GET and creates the child Job CR.
		w.mu.Lock()
		seq := atomic.AddUint64(&w.jobSeq, 1)
		forkID := fmt.Sprintf("%s-fork-%08x", job.JobID, seq)
		fork := *job
		fork.JobID = forkID
		fork.Status = "done"
		fork.ConversationID = ""
		fork.StartedAt = ""
		fork.CompletedAt = job.CompletedAt
		fork.FinishedAt = job.FinishedAt
		fork.Origin = "fork"
		fork.Live = nil
		fork.Branch = "agent-run/" + forkID
		if src := job.Worktree; src != "" {
			fork.Worktree = filepath.Join(filepath.Dir(src), filepath.Base(src)+"-fork")
		}
		w.jobs[forkID] = &fork
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{
			"job_id":      job.JobID,
			"run_id":      forkID,
			"forked_from": job.JobID,
		}})
	case m == http.MethodPost && action == "revert":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"reverted": true}})
	case m == http.MethodGet && action == "todo":
		w.mu.RLock()
		todos := w.jobTodos[jobID]
		w.mu.RUnlock()
		if todos == nil {
			todos = []kubeadp.TodoItem{}
		}
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"todos": todos}, "todos": todos})
	case m == http.MethodGet && action == "permissions":
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"permissions": []any{}}, "permissions": []any{}})
	default:
		w.writeError(rw, http.StatusNotFound, "not_found", "unknown job route")
	}
}

func (w *Worker) handleSSEEvents(rw http.ResponseWriter, req *http.Request, job *kubeadp.Job) {
	flusher, ok := rw.(http.Flusher)
	if !ok {
		http.Error(rw, "Streaming unsupported!", http.StatusInternalServerError)
		return
	}

	rw.Header().Set("Content-Type", "text/event-stream")
	rw.Header().Set("Cache-Control", "no-cache")
	rw.Header().Set("Connection", "keep-alive")
	rw.WriteHeader(http.StatusOK)
	flusher.Flush()

	// Emit initial status
	_, _ = fmt.Fprintf(rw, "event: status\ndata: {\"status\":\"%s\",\"elapsed_seconds\":1}\n\n", job.Status)
	flusher.Flush()

	// Emit log
	_, _ = fmt.Fprintf(rw, "event: log\ndata: {\"offset\":10,\"text\":\"working...\"}\n\n")
	flusher.Flush()

	// Emit end
	_, _ = fmt.Fprintf(rw, "event: end\ndata: {\"status\":\"done\"}\n\n")
	flusher.Flush()
}

func (w *Worker) handleSessionRoutes(rw http.ResponseWriter, req *http.Request, p, m string, body []byte) {
	if p == "/api/v1/sessions" && m == http.MethodGet {
		w.mu.RLock()
		defer w.mu.RUnlock()
		var list []kubeadp.Session
		for _, s := range w.sessions {
			list = append(list, *s)
		}
		w.writeJSON(rw, http.StatusOK, map[string]any{"sessions": list})
		return
	}

	sub := strings.TrimPrefix(p, "/api/v1/sessions/")
	parts := strings.SplitN(sub, "/", 2)
	name := parts[0]

	w.mu.Lock()
	sess, exists := w.sessions[name]
	if !exists && (m == http.MethodPost || m == http.MethodGet) && !strings.Contains(name, "/") {
		// Auto-create default session for testing convenience
		pid := 1234
		sess = &kubeadp.Session{
			Name:       name,
			Status:     "running",
			PID:        &pid,
			Controlled: true,
		}
		w.sessions[name] = sess
		exists = true
	}
	w.mu.Unlock()

	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	switch {
	case m == http.MethodPut && action == "":
		var raw any
		if err := json.Unmarshal(body, &raw); err != nil {
			w.writeJSON(rw, http.StatusBadRequest, map[string]string{"code": "invalid_body", "error": err.Error()})
			return
		}
		canonical, _ := json.Marshal(raw)
		hash := fmt.Sprintf("%x", sha256.Sum256(canonical))
		w.mu.Lock()
		defer w.mu.Unlock()
		if existing, ok := w.sessions[name]; ok {
			if existing.Source == "file" {
				w.writeJSON(rw, http.StatusConflict, map[string]string{"code": "session_defined_in_file", "error": "session is defined in config file"})
				return
			}
			applied := kubeadp.SessionAppliedReplaced
			if existing.ConfigHash == hash {
				applied = kubeadp.SessionAppliedUnchanged
			}
			existing.ConfigHash = hash
			existing.Source = "api"
			w.writeJSON(rw, http.StatusOK, kubeadp.ApplySessionResult{
				Session:    *existing,
				ConfigHash: hash,
				Applied:    applied,
			})
			return
		}
		pid := 1234
		created := &kubeadp.Session{
			Name:       name,
			Status:     "running",
			PID:        &pid,
			Controlled: true,
			ConfigHash: hash,
			Source:     "api",
		}
		w.sessions[name] = created
		w.writeJSON(rw, http.StatusCreated, kubeadp.ApplySessionResult{
			Session:    *created,
			ConfigHash: hash,
			Applied:    kubeadp.SessionAppliedCreated,
		})
	case m == http.MethodDelete && action == "":
		w.mu.Lock()
		defer w.mu.Unlock()
		existing, ok := w.sessions[name]
		if !ok {
			w.writeJSON(rw, http.StatusNotFound, map[string]string{"code": "session_not_found", "error": "session not found"})
			return
		}
		if existing.Source == "file" {
			w.writeJSON(rw, http.StatusConflict, map[string]string{"code": "session_defined_in_file", "error": "session is defined in config file"})
			return
		}
		delete(w.sessions, name)
		rw.WriteHeader(http.StatusNoContent)
	case m == http.MethodGet && action == "":
		w.writeJSON(rw, http.StatusOK, sess)
	case m == http.MethodPut && action == "access-token":
		var spec kubeadp.AccessTokenSpec
		if err := json.Unmarshal(body, &spec); err != nil {
			w.writeError(rw, http.StatusBadRequest, "invalid_body", "failed to parse request")
			return
		}
		w.mu.Lock()
		w.sessionAccessTokens[name] = spec
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"installed": true}})
	case m == http.MethodDelete && action == "access-token":
		w.mu.Lock()
		delete(w.sessionAccessTokens, name)
		w.mu.Unlock()
		rw.WriteHeader(http.StatusNoContent)
	case m == http.MethodPut && action == "credentials":
		var payload kubeadp.RunCredsPayload
		if err := json.Unmarshal(body, &payload); err != nil {
			w.writeError(rw, http.StatusBadRequest, "invalid_body", "failed to parse request")
			return
		}
		w.mu.Lock()
		w.sessionRunCreds[name] = payload
		w.mu.Unlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"data": map[string]any{"installed": true}})
	case m == http.MethodDelete && action == "credentials":
		w.mu.Lock()
		delete(w.sessionRunCreds, name)
		w.mu.Unlock()
		rw.WriteHeader(http.StatusNoContent)
	case m == http.MethodPost && action == "start":
		sess.Status = "running"
		sess.Paused = false
		w.writeJSON(rw, http.StatusOK, sess)
	case m == http.MethodPost && action == "stop":
		sess.Status = "stopped"
		sess.Paused = true
		w.writeJSON(rw, http.StatusOK, sess)
	case m == http.MethodPost && action == "restart":
		sess.Status = "running"
		sess.Paused = false
		sess.RestartCount++
		w.writeJSON(rw, http.StatusOK, sess)
	case m == http.MethodGet && action == "log":
		w.mu.RLock()
		logText := w.sessionLogs[name]
		w.mu.RUnlock()
		w.writeJSON(rw, http.StatusOK, map[string]any{"session": name, "log": logText})
	case m == http.MethodPost && action == "message":
		var reqMsg struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(body, &reqMsg)
		if sess.Status != "running" {
			w.writeError(rw, http.StatusConflict, "not_running", "session not running")
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(rw).Encode(kubeadp.SessionMessageResponse{
			Session:  name,
			Accepted: true,
			Bytes:    len(reqMsg.Text),
		})
	default:
		w.writeError(rw, http.StatusNotFound, "session_not_found", fmt.Sprintf("no session named '%s'", name))
	}
}

func (w *Worker) handleRunRoutes(rw http.ResponseWriter, req *http.Request, p, m string, body []byte) {
	sub := strings.TrimPrefix(p, "/api/v1/runs/")
	parts := strings.SplitN(sub, "/", 2)
	runID := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	switch {
	case m == http.MethodPost && action == "interrupt":
		w.writeJSON(rw, http.StatusOK, map[string]any{"run_id": runID, "interrupted": true})
	case m == http.MethodPost && action == "pause":
		w.writeJSON(rw, http.StatusOK, map[string]any{"run_id": runID, "paused": true})
	case m == http.MethodPost && action == "compact":
		w.writeJSON(rw, http.StatusOK, map[string]any{"run_id": runID, "compacted": true})
	case m == http.MethodPost && action == "fork":
		w.writeJSON(rw, http.StatusOK, map[string]any{"run_id": "fork-" + runID, "forked_from": runID})
	case m == http.MethodPost && action == "revert":
		w.writeJSON(rw, http.StatusOK, map[string]any{"run_id": runID, "reverted": true})
	case m == http.MethodGet && action == "todo":
		w.writeJSON(rw, http.StatusOK, map[string]any{"run_id": runID, "todos": []any{}})
	case m == http.MethodGet && action == "permissions":
		w.writeJSON(rw, http.StatusOK, map[string]any{"run_id": runID, "permissions": []any{}})
	default:
		w.writeError(rw, http.StatusNotFound, "not_found", "unknown run")
	}
}

func (w *Worker) writeJSON(rw http.ResponseWriter, status int, data any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(data)
}

func (w *Worker) writeError(rw http.ResponseWriter, status int, code, msg string) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(map[string]any{
		"code":  code,
		"error": msg,
	})
}

// SetFeatures configures the feature flags returned by GET /api/v1/capabilities.
// JobAccessToken returns the last access token payload delivered for a job.
func (w *Worker) JobAccessToken(jobID string) (kubeadp.AccessTokenSpec, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	spec, ok := w.jobAccessTokens[jobID]
	return spec, ok
}

// SessionAccessToken returns the last access token payload delivered for a session.
func (w *Worker) SessionAccessToken(name string) (kubeadp.AccessTokenSpec, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	spec, ok := w.sessionAccessTokens[name]
	return spec, ok
}

// JobRunCreds returns the last per-run credentials payload delivered for a job.
func (w *Worker) JobRunCreds(jobID string) (kubeadp.RunCredsPayload, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	p, ok := w.jobRunCreds[jobID]
	return p, ok
}

// SessionRunCreds returns the last per-run credentials payload delivered for a session.
func (w *Worker) SessionRunCreds(name string) (kubeadp.RunCredsPayload, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	p, ok := w.sessionRunCreds[name]
	return p, ok
}

// SetFeatures sets the feature flags returned by GET /api/v1/capabilities.
func (w *Worker) SetFeatures(features []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.capabilities.Features = append([]string(nil), features...)
}

// SetFileSession registers a file-defined session on the fake worker.
func (w *Worker) SetFileSession(name, configHash string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	pid := 1234
	w.sessions[name] = &kubeadp.Session{
		Name:       name,
		Status:     "running",
		PID:        &pid,
		Controlled: true,
		ConfigHash: configHash,
		Source:     "file",
	}
}

// ClearFileSession removes a file-defined session from the fake worker (e.g. after pod roll).
func (w *Worker) ClearFileSession(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s, ok := w.sessions[name]; ok && s.Source == "file" {
		delete(w.sessions, name)
	}
}
func (w *Worker) handleQuota(rw http.ResponseWriter) {
	w.mu.RLock()
	q := w.quota
	snaps := w.quotaV2.snapshots
	dec := w.quotaV2.decision
	w.mu.RUnlock()

	if q == nil {
		q = &kubeadp.QuotaResponse{}
	}
	q.Snapshots = snaps
	q.Decision = dec
	w.writeJSON(rw, http.StatusOK, map[string]any{"data": q})
}

// handleQuotaRefresh serves POST /api/v1/quota/refresh: it reports the stored
// snapshots/decision and rate-limits a probe repeated within five seconds with a
// 429 and Retry-After header.
func (w *Worker) handleQuotaRefresh(rw http.ResponseWriter) {
	w.mu.Lock()
	now := time.Now()
	if !w.quotaV2.lastRefresh.IsZero() && now.Sub(w.quotaV2.lastRefresh) < 5*time.Second {
		rw.Header().Set("Retry-After", "5")
		w.mu.Unlock()
		w.writeError(rw, http.StatusTooManyRequests, "rate_limited", "quota refresh rate limited")
		return
	}
	w.quotaV2.refreshCount++
	w.quotaV2.lastRefresh = now
	snaps := append([]kubeadp.QuotaSnapshot(nil), w.quotaV2.snapshots...)
	dec := w.quotaV2.decision
	w.mu.Unlock()

	w.writeJSON(rw, http.StatusOK, map[string]any{"data": kubeadp.QuotaRefreshResponse{
		Snapshots: snaps,
		Decision:  dec,
	}})
}

// handleQuotaDecisions serves GET /api/v1/quota/decisions.
func (w *Worker) handleQuotaDecisions(rw http.ResponseWriter) {
	w.mu.RLock()
	list := append([]kubeadp.QuotaDecision(nil), w.quotaV2.decisions...)
	w.mu.RUnlock()
	if len(list) > 100 {
		list = list[len(list)-100:]
	}
	w.writeJSON(rw, http.StatusOK, map[string]any{"data": kubeadp.QuotaDecisionsResponse{
		Decisions: list,
	}})
}
