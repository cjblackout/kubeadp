// Copyright Contributors to the KubeOpenCode project

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/kubeopencode/kubeopencode/internal/kubeadp"
)

const (
	// jobSubmitPollInterval is how often the job status is polled as a safety
	// net next to the SSE stream (the stream can drop; the status endpoint is the
	// source of truth).
	jobSubmitPollInterval = 3 * time.Second

	// defaultTerminationLog is where the Kubernetes runtime reads the container
	// termination message from. The Job controller reads the job ID from it.
	defaultTerminationLog = "/dev/termination-log"

	// killTimeout bounds the best-effort kill request sent on cancellation.
	killTimeout = 10 * time.Second
)

// jobIDPattern extracts the job ID from the human-readable start output
// ("Job ID:       <8 hex>") that the kubeadp-agent job API returns in stdout_lines.
var jobIDPattern = regexp.MustCompile(`Job ID:\s+([0-9a-f]+)`)

var jobSubmitCmd = &cobra.Command{
	Use:   "job-submit",
	Short: "Submit a job to a kubeadp-agent worker and wait for completion",
	Long: `Submit a job prompt to a kubeadp-agent worker through its /api/v1 job API,
stream the job log until the job reaches a terminal status and exit with a code
that reflects the final status (0 only for "done").

The job ID is written to the container termination message (JSON, key "jobId")
so the Job controller can resolve the session information after the Pod ends.
On SIGTERM or SIGINT (Job stop, timeout) the job is killed on the worker.

This is used internally by KubeOpenCode for Job Pods that reference an Agent.`,
	RunE: runJobSubmit,
}

var (
	jobSubmitServerURL        string
	jobSubmitJobFile          string
	jobSubmitTokenFile        string
	jobSubmitProject          string
	jobSubmitModel            string
	jobSubmitEngine           string
	jobSubmitEffort           string
	jobSubmitGitRef           string
	jobSubmitSandbox          bool
	jobSubmitPlan             bool
	jobSubmitPrintTimeout     string
	jobSubmitProxy            string
	jobSubmitJobsetID         string
	jobSubmitAddDirs          []string
	jobSubmitHindsight        string
	jobSubmitHindsightBank    string
	jobSubmitHindsightQuery   string
	jobSubmitFromWorktree     string
	jobSubmitFromPatchContent string
	jobSubmitTimeout          time.Duration
	jobSubmitTermination      string
)

func init() {
	jobSubmitCmd.Flags().StringVar(&jobSubmitServerURL, "url", "", "kubeadp-agent worker URL (e.g., http://server:4096)")
	jobSubmitCmd.Flags().StringVar(&jobSubmitJobFile, "job-file", "", "Path to the job prompt file")
	jobSubmitCmd.Flags().StringVar(&jobSubmitTokenFile, "token-file", "", "Path to the bearer token file")
	jobSubmitCmd.Flags().StringVar(&jobSubmitProject, "project", "workspace", "Project (git repository directory under the worker workspace root) the job runs in")
	jobSubmitCmd.Flags().StringVar(&jobSubmitEngine, "engine", "opencode", "Engine for job execution (opencode, agy, claude)")
	jobSubmitCmd.Flags().StringVar(&jobSubmitModel, "model", "", "Model for job execution")
	jobSubmitCmd.Flags().StringVar(&jobSubmitEffort, "effort", "", "Effort level")
	jobSubmitCmd.Flags().StringVar(&jobSubmitGitRef, "git-ref", "", "Git ref to checkout")
	jobSubmitCmd.Flags().BoolVar(&jobSubmitSandbox, "sandbox", false, "Sandbox mode toggle")
	jobSubmitCmd.Flags().BoolVar(&jobSubmitPlan, "plan", false, "Plan-only mode")
	jobSubmitCmd.Flags().StringVar(&jobSubmitPrintTimeout, "print-timeout", "", "Output print timeout")
	jobSubmitCmd.Flags().StringVar(&jobSubmitProxy, "proxy", "", "Proxy URL")
	jobSubmitCmd.Flags().StringVar(&jobSubmitJobsetID, "jobset-id", "", "Jobset ID")
	jobSubmitCmd.Flags().StringSliceVar(&jobSubmitAddDirs, "add-dir", nil, "Additional directories")
	jobSubmitCmd.Flags().StringVar(&jobSubmitHindsight, "hindsight", "", "Hindsight toggle")
	jobSubmitCmd.Flags().StringVar(&jobSubmitHindsightBank, "hindsight-bank", "", "Hindsight memory bank")
	jobSubmitCmd.Flags().StringVar(&jobSubmitHindsightQuery, "hindsight-query", "", "Hindsight query")
	jobSubmitCmd.Flags().StringVar(&jobSubmitFromWorktree, "from-worktree", "", "Existing worktree path or job ID to branch from")
	jobSubmitCmd.Flags().StringVar(&jobSubmitFromPatchContent, "from-patch-content", "", "Inline patch content to apply")
	jobSubmitCmd.Flags().DurationVar(&jobSubmitTimeout, "timeout", 0, "Maximum job runtime (sent as max_runtime); 0 means unbounded")
	jobSubmitCmd.Flags().StringVar(&jobSubmitTermination, "termination-log", defaultTerminationLog, "File the job ID is written to for the Job controller")
	_ = jobSubmitCmd.MarkFlagRequired("url")
	_ = jobSubmitCmd.MarkFlagRequired("job-file")
	rootCmd.AddCommand(jobSubmitCmd)
}

// jobCreateRequest is the body of POST /api/v1/jobs.
type jobCreateRequest = kubeadp.StartRequest

// commandOutput is the envelope the kubeadp-agent job API wraps every answer in.
type commandOutput struct {
	StdoutLines []string        `json:"stdout_lines"`
	StderrLines []string        `json:"stderr_lines"`
	ExitCode    int             `json:"exit_code"`
	Data        json.RawMessage `json:"data"`
}

// jobData is the part of the "data" object the submit command needs. Answers of
// GET /api/v1/jobs/{id} nest the record under "job"; answers of
// GET /api/v1/jobs/{id}/result carry status, response and error at the top level.
type jobData struct {
	Job *struct {
		JobID  string `json:"job_id"`
		Status string `json:"status"`
	} `json:"job"`
	JobID    string `json:"job_id"`
	Status   string `json:"status"`
	Response string `json:"response"`
	Error    string `json:"error"`
}

// jobUsage is the optional usage object of the result.
type jobUsage struct {
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	ReasoningTokens int64   `json:"reasoning_tokens"`
	CacheTokens     int64   `json:"cache_tokens"`
	Cost            float64 `json:"cost"`
}

func (d *jobData) id() string {
	if d.Job != nil && d.Job.JobID != "" {
		return d.Job.JobID
	}
	return d.JobID
}

func (d *jobData) status() string {
	if d.Job != nil && d.Job.Status != "" {
		return d.Job.Status
	}
	return d.Status
}

// isTerminalJobStatus reports whether the job can no longer change status.
func isTerminalJobStatus(s string) bool {
	switch s {
	case "done", "failed", "self-terminated", "incomplete", "quota-exhausted", "killed", "lost":
		return true
	}
	return false
}

// formatMaxRuntime renders a duration in the worker's duration syntax, always in
// whole seconds so that no unit is ambiguous.
func formatMaxRuntime(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	secs := int64(d / time.Second)
	if secs < 1 {
		secs = 1
	}
	return fmt.Sprintf("%ds", secs)
}

// decodeEnvelope decodes a job API answer and returns the data object.
func decodeEnvelope(body []byte) (*commandOutput, *jobData, error) {
	var out commandOutput
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, nil, fmt.Errorf("decoding response: %w", err)
	}
	var data jobData
	if len(out.Data) > 0 && string(out.Data) != "null" {
		if err := json.Unmarshal(out.Data, &data); err != nil {
			return &out, nil, fmt.Errorf("decoding response data: %w", err)
		}
	}
	return &out, &data, nil
}

// jobClient talks to the kubeadp-agent job API.
type jobClient struct {
	http    *http.Client
	baseURL string
	token   string
}

func (c *jobClient) newRequest(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	return req, nil
}

// do performs a request and returns the status code and the (bounded) body.
func (c *jobClient) do(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	req, err := c.newRequest(ctx, method, path, body)
	if err != nil {
		return 0, nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, data, err
}

// apiError builds an error from a non-2xx answer without ever echoing request
// headers (the bearer token only travels in the Authorization header).
func apiError(action string, status int, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 400 {
		msg = msg[:400] + "..."
	}
	return fmt.Errorf("%s: unexpected status %d: %s", action, status, msg)
}

// workerReadyTimeout bounds how long a submission waits for the worker to become ready (an Agent that
// is rolling out has no ready pod for a while).
const workerReadyTimeout = 3 * time.Minute

// waitForWorker polls the worker's readiness endpoint until it answers 200, the timeout passes or ctx is
// cancelled. A worker that never becomes ready is not an error here: the submission then reports the real
// failure itself.
func waitForWorker(ctx context.Context, c *jobClient, timeout, interval time.Duration) {
	deadline := time.Now().Add(timeout)
	announced := false
	for {
		if status, _, err := c.do(ctx, http.MethodGet, "/readyz", nil); err == nil && status == http.StatusOK {
			return
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			return
		}
		if !announced {
			fmt.Println("[job-submit] worker not ready yet, waiting")
			announced = true
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// submit creates the job and returns its ID.
func (c *jobClient) submit(ctx context.Context, req jobCreateRequest) (string, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	status, resp, err := c.do(ctx, http.MethodPost, "/api/v1/jobs", body)
	if err != nil {
		return "", fmt.Errorf("creating job: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated && status != http.StatusAccepted {
		return "", apiError("creating job", status, resp)
	}
	out, data, err := decodeEnvelope(resp)
	if err != nil {
		return "", err
	}
	if id := data.id(); id != "" {
		return id, nil
	}
	for _, line := range out.StdoutLines {
		if m := jobIDPattern.FindStringSubmatch(line); m != nil {
			return m[1], nil
		}
	}
	return "", fmt.Errorf("creating job: no job ID in the response")
}

// jobStatus returns the current job status.
func (c *jobClient) jobStatus(ctx context.Context, id string) (string, error) {
	status, resp, err := c.do(ctx, http.MethodGet, "/api/v1/jobs/"+id, nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", apiError("job status", status, resp)
	}
	_, data, err := decodeEnvelope(resp)
	if err != nil {
		return "", err
	}
	return data.status(), nil
}

// result returns the final status, response text, error text and usage.
func (c *jobClient) result(ctx context.Context, id string) (status, response, errText string, usage *jobUsage, err error) {
	code, resp, err := c.do(ctx, http.MethodGet, "/api/v1/jobs/"+id+"/result", nil)
	if err != nil {
		return "", "", "", nil, err
	}
	if code != http.StatusOK {
		return "", "", "", nil, apiError("job result", code, resp)
	}
	_, data, err := decodeEnvelope(resp)
	if err != nil {
		return "", "", "", nil, err
	}
	var withUsage struct {
		Data struct {
			Usage *jobUsage `json:"usage"`
		} `json:"data"`
	}
	_ = json.Unmarshal(resp, &withUsage)
	return data.status(), data.Response, data.Error, withUsage.Data.Usage, nil
}

// kill asks the worker to kill the job (best effort).
func (c *jobClient) kill(id string) error {
	ctx, cancel := context.WithTimeout(context.Background(), killTimeout)
	defer cancel()
	status, resp, err := c.do(ctx, http.MethodPost, "/api/v1/jobs/"+id+"/kill", []byte("{}"))
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return apiError("killing job", status, resp)
	}
	return nil
}

// streamLog copies the log events of the job SSE stream to out until the stream
// ends or ctx is cancelled. It never fails the run: the status poll is the
// authority on the final state.
func (c *jobClient) streamLog(ctx context.Context, id string, out io.Writer) {
	req, err := c.newRequest(ctx, http.MethodGet, "/api/v1/jobs/"+id+"/events", nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "text/event-stream")
	// The stream is long-lived: no client timeout, ctx bounds it.
	streamClient := &http.Client{}
	resp, err := streamClient.Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 8<<20)
	var event string
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			switch event {
			case "log":
				var ev struct {
					Text string `json:"text"`
				}
				if json.Unmarshal([]byte(payload), &ev) == nil {
					_, _ = io.WriteString(out, ev.Text)
				}
			case "end":
				return
			}
		case line == "":
			event = ""
		}
	}
}

// writeTerminationMessage publishes the job ID for the Job controller. It is
// best effort: a missing termination log (running outside Kubernetes) is fine.
func writeTerminationMessage(path, jobID string) {
	if path == "" || jobID == "" {
		return
	}
	msg, err := json.Marshal(map[string]string{"jobId": jobID})
	if err != nil {
		return
	}
	if err := os.WriteFile(path, msg, 0o644); err != nil { //nolint:gosec
		fmt.Printf("[job-submit] note: cannot write termination message %s: %v\n", path, err)
	}
}

func runJobSubmit(cmd *cobra.Command, args []string) error {
	jobContent, err := os.ReadFile(jobSubmitJobFile) //nolint:gosec
	if err != nil {
		return fmt.Errorf("failed to read job file %s: %w", jobSubmitJobFile, err)
	}
	prompt := strings.TrimSpace(string(jobContent))
	if prompt == "" {
		return fmt.Errorf("job file is empty: %s", jobSubmitJobFile)
	}

	var token string
	if jobSubmitTokenFile != "" {
		tokenBytes, err := os.ReadFile(jobSubmitTokenFile) //nolint:gosec
		if err != nil {
			return fmt.Errorf("failed to read token file %s: %w", jobSubmitTokenFile, err)
		}
		token = strings.TrimSpace(string(tokenBytes))
	}

	project := jobSubmitProject
	if project == "" {
		project = "workspace"
	}
	client := &jobClient{
		http:    &http.Client{Timeout: 30 * time.Second},
		baseURL: strings.TrimRight(jobSubmitServerURL, "/"),
		token:   token,
	}

	fmt.Printf("[job-submit] server: %s\n", client.baseURL)
	fmt.Printf("[job-submit] job file: %s (%d bytes)\n", jobSubmitJobFile, len(prompt))
	fmt.Printf("[job-submit] project: %s\n", project)

	// SIGTERM (Job stop, timeout, pod deletion) and SIGINT cancel the run; the
	// job is then killed on the worker so it does not outlive the Job.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	engine := jobSubmitEngine
	if engine == "" {
		engine = "opencode"
	}

	waitForWorker(ctx, client, workerReadyTimeout, 2*time.Second)

	hindsight := jobSubmitHindsight
	if hindsight == "true" {
		hindsight = "on"
	} else if hindsight == "false" {
		hindsight = "off"
	}

	jobID, err := client.submit(ctx, jobCreateRequest{
		Project:          project,
		Prompt:           prompt,
		Engine:           engine,
		Model:            jobSubmitModel,
		Effort:           jobSubmitEffort,
		GitRef:           jobSubmitGitRef,
		Sandbox:          jobSubmitSandbox,
		Plan:             jobSubmitPlan,
		PrintTimeout:     jobSubmitPrintTimeout,
		Proxy:            jobSubmitProxy,
		JobsetID:         jobSubmitJobsetID,
		AddDirs:          jobSubmitAddDirs,
		Hindsight:        hindsight,
		HindsightBank:    jobSubmitHindsightBank,
		HindsightQuery:   jobSubmitHindsightQuery,
		FromWorktree:     jobSubmitFromWorktree,
		FromPatchContent: jobSubmitFromPatchContent,
		MaxRuntime:       formatMaxRuntime(jobSubmitTimeout),
	})
	if err != nil {
		return fmt.Errorf("failed to create job: %w", err)
	}
	fmt.Printf("[job-submit] job created: %s\n", jobID)
	writeTerminationMessage(jobSubmitTermination, jobID)

	streamCtx, cancelStream := context.WithCancel(ctx)
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		client.streamLog(streamCtx, jobID, os.Stdout)
	}()

	finalStatus, waitErr := waitForJob(ctx, client, jobID)
	if ctx.Err() != nil {
		cancelStream()
		fmt.Println("\n[job-submit] interrupted, killing job")
		if err := client.kill(jobID); err != nil {
			fmt.Printf("[job-submit] kill failed: %v\n", err)
		}
		return fmt.Errorf("interrupted while job %s was running", jobID)
	}
	// Let the log stream drain briefly after the terminal status, then stop it.
	select {
	case <-streamDone:
	case <-time.After(3 * time.Second):
	}
	cancelStream()
	if waitErr != nil {
		return fmt.Errorf("waiting for job %s: %w", jobID, waitErr)
	}

	fmt.Printf("\n[job-submit] job finished with status: %s\n", finalStatus)
	resultCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, response, errText, usage, rerr := client.result(resultCtx, jobID)
	if rerr != nil {
		fmt.Printf("[job-submit] note: cannot read the job result: %v\n", rerr)
	}
	if usage != nil {
		fmt.Printf("[job-submit] usage: input=%d output=%d reasoning=%d cache=%d cost=%.6f\n",
			usage.InputTokens, usage.OutputTokens, usage.ReasoningTokens, usage.CacheTokens, usage.Cost)
	}
	if finalStatus != "done" {
		if errText != "" {
			return fmt.Errorf("job ended with status %s: %s", finalStatus, errText)
		}
		return fmt.Errorf("job ended with status %s", finalStatus)
	}
	if response != "" {
		fmt.Printf("[job-submit] response: %s\n", response)
	}
	fmt.Println("[job-submit] job completed successfully")
	return nil
}

// waitForJob polls the job status until it is terminal or ctx is cancelled.
// Transient request failures are tolerated; a worker that stays unreachable for
// a long stretch ends the wait with an error.
func waitForJob(ctx context.Context, c *jobClient, id string) (string, error) {
	const maxConsecutiveErrors = 40 // about two minutes at the poll interval
	failures := 0
	ticker := time.NewTicker(jobSubmitPollInterval)
	defer ticker.Stop()
	for {
		status, err := c.jobStatus(ctx, id)
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			failures++
			if failures >= maxConsecutiveErrors {
				return "", fmt.Errorf("worker unreachable: %w", err)
			}
		default:
			failures = 0
			if isTerminalJobStatus(status) {
				return status, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}
