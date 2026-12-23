// Copyright Contributors to the kubeadp project

package handlers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/features"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// JobHandler handles job-related HTTP requests
type JobHandler struct {
	defaultClient    client.Client
	defaultClientset kubernetes.Interface
	restConfig       *rest.Config
	clusterDomain    string
}

// NewJobHandler creates a new JobHandler
func NewJobHandler(c client.Client, clientset kubernetes.Interface, restConfig *rest.Config) *JobHandler {
	return &JobHandler{
		defaultClient:    c,
		defaultClientset: clientset,
		restConfig:       restConfig,
		clusterDomain:    "cluster.local",
	}
}

// NewJobHandlerWithClusterDomain creates a new JobHandler with the given cluster domain,
// used to validate Agent worker URLs when a podless (agentRef) Job falls back to the
// worker's job log.
func NewJobHandlerWithClusterDomain(c client.Client, clientset kubernetes.Interface, restConfig *rest.Config, clusterDomain string) *JobHandler {
	h := NewJobHandler(c, clientset, restConfig)
	if clusterDomain != "" {
		h.clusterDomain = clusterDomain
	}
	return h
}

func (h *JobHandler) getClient(ctx context.Context) client.Client {
	return clientFromContext(ctx, h.defaultClient)
}

// ListAll returns all jobs across all namespaces with filtering and pagination
func (h *JobHandler) ListAll(w http.ResponseWriter, r *http.Request) {
	h.listJobs(w, r, "")
}

// List returns all jobs in a namespace with sorting, filtering, and pagination
func (h *JobHandler) List(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	h.listJobs(w, r, namespace)
}

// listJobs is the shared implementation for List and ListAll
func (h *JobHandler) listJobs(w http.ResponseWriter, r *http.Request, namespace string) {
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	// Parse filter options
	filterOpts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}

	var jobList kubeadpv1alpha1.JobList
	listOpts := BuildListOptions(namespace, filterOpts)

	if err := k8sClient.List(ctx, &jobList, listOpts...); err != nil {
		writeK8sError(w, "Failed to list jobs", err)
		return
	}

	// Filter by name and phase (in-memory)
	var filteredItems []kubeadpv1alpha1.Job
	for _, job := range jobList.Items {
		if !MatchesNameFilter(job.Name, filterOpts.Name) {
			continue
		}
		if filterOpts.Phase != "" && !MatchesPhaseFilter(string(job.Status.Phase), filterOpts.Phase) {
			continue
		}
		filteredItems = append(filteredItems, job)
	}

	// Sort by CreationTimestamp
	sort.Slice(filteredItems, func(i, j int) bool {
		if filterOpts.SortOrder == "asc" {
			return filteredItems[i].CreationTimestamp.Before(&filteredItems[j].CreationTimestamp)
		}
		return filteredItems[j].CreationTimestamp.Before(&filteredItems[i].CreationTimestamp)
	})

	totalCount := len(filteredItems)

	// Apply pagination bounds
	start := min(filterOpts.Offset, totalCount)
	end := min(start+filterOpts.Limit, totalCount)

	paginatedItems := filteredItems[start:end]
	hasMore := end < totalCount

	response := types.JobListResponse{
		Jobs:  make([]types.JobResponse, 0, len(paginatedItems)),
		Total: totalCount,
		Pagination: &types.Pagination{
			Limit:      filterOpts.Limit,
			Offset:     filterOpts.Offset,
			TotalCount: totalCount,
			HasMore:    hasMore,
		},
	}

	for _, job := range paginatedItems {
		response.Jobs = append(response.Jobs, jobToResponse(&job))
	}

	writeJSON(w, http.StatusOK, response)
}

// Get returns a specific job
func (h *JobHandler) Get(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var job kubeadpv1alpha1.Job
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &job); err != nil {
		writeError(w, http.StatusNotFound, "Job not found", err.Error())
		return
	}

	writeResourceOutput(w, r, http.StatusOK, &job, jobToResponse(&job))
}

// Create creates a new job
func (h *JobHandler) Create(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var req types.CreateJobRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	// Description is required unless an existing worker job is attached
	if req.Attach != nil {
		if req.AgentRef == nil || req.TemplateRef != nil {
			writeError(w, http.StatusBadRequest, "attach requires agentRef and no templateRef", "")
			return
		}
	} else if req.Description == "" {
		writeError(w, http.StatusBadRequest, "Description is required", "")
		return
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
		},
		Spec: kubeadpv1alpha1.JobSpec{},
	}

	if req.Attach != nil {
		job.Spec.Attach = req.Attach
	}
	job.Spec.Access = normalizeAccessSpec(req.Access)

	// Set description if provided
	if req.Description != "" {
		job.Spec.Description = &req.Description
	}

	// Set name or generate name
	if req.Name != "" {
		job.Name = req.Name
	} else {
		job.GenerateName = "job-"
	}

	// Validate mutually exclusive agentRef/templateRef
	if req.AgentRef != nil && req.TemplateRef != nil {
		writeError(w, http.StatusBadRequest, "Invalid request", "only one of agentRef or templateRef can be specified")
		return
	}
	if req.AgentRef == nil && req.TemplateRef == nil {
		writeError(w, http.StatusBadRequest, "Invalid request", "either agentRef or templateRef must be specified")
		return
	}

	// Set agent reference or template reference
	if req.AgentRef != nil {
		var agent kubeadpv1alpha1.Agent
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: req.AgentRef.Name}, &agent); err != nil {
			if !apierrors.IsNotFound(err) {
				writeK8sError(w, "Failed to get agent", err)
				return
			}
		} else if agent.Namespace == namespace && agent.Spec.Role == kubeadpv1alpha1.AgentRoleOrchestrator {
			writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("agent %s is an orchestrator; jobs run on worker agents (use a session on an orchestrator)", req.AgentRef.Name), "")
			return
		}
		job.Spec.AgentRef = &kubeadpv1alpha1.AgentReference{
			Name: req.AgentRef.Name,
		}
	}
	if req.TemplateRef != nil {
		job.Spec.TemplateRef = &kubeadpv1alpha1.AgentTemplateReference{
			Name: req.TemplateRef.Name,
		}
	}

	// Set timeout if provided
	if req.Timeout != "" {
		d, err := time.ParseDuration(req.Timeout)
		if err != nil || d <= 0 {
			writeError(w, http.StatusBadRequest, "Invalid timeout format", "expected a positive Go duration (e.g. 30m, 1h, 2h30m)")
			return
		}
		job.Spec.Timeout = &metav1.Duration{Duration: d}
	}

	if err := applyJobOptions(&job.Spec, req.JobStartOptions); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid job options", err.Error())
		return
	}

	// Convert contexts
	for _, c := range req.Contexts {
		item := kubeadpv1alpha1.ContextItem{
			Name:        c.Name,
			Description: c.Description,
			MountPath:   c.MountPath,
		}
		if c.Type == "Text" {
			item.Type = kubeadpv1alpha1.ContextTypeText
			item.Text = c.Text
		}
		job.Spec.Contexts = append(job.Spec.Contexts, item)
	}

	if err := k8sClient.Create(ctx, job); err != nil {
		writeK8sError(w, "Failed to create job", err)
		return
	}

	writeJSON(w, http.StatusCreated, jobToResponse(job))
}

// UpdateAccess updates a Job's access configuration with optimistic concurrency control.
// Finished jobs (Completed or Failed) are read-only and return 409 Conflict.
func (h *JobHandler) UpdateAccess(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req types.UpdateAccessRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if req.Generation == nil {
		writeError(w, http.StatusBadRequest, "Missing generation", "The current generation is required to update access.")
		return
	}

	var existing kubeadpv1alpha1.Job
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &existing); err != nil {
			return err
		}
		if existing.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted || existing.Status.Phase == kubeadpv1alpha1.JobPhaseFailed {
			return errJobFinished
		}
		if existing.Generation != *req.Generation {
			return errGenerationConflict
		}
		existing.Spec.Access = normalizeAccessSpec(req.Access)
		return k8sClient.Update(ctx, &existing)
	})
	if err != nil {
		if errors.Is(err, errJobFinished) {
			writeError(w, http.StatusConflict, "Job is finished", "Access cannot be changed on a finished job.")
			return
		}
		if errors.Is(err, errGenerationConflict) {
			writeError(w, http.StatusConflict, "Conflict", "This job was modified by someone else. Reload and try again.")
			return
		}
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Job not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to update job access", err)
		return
	}
	writeJSON(w, http.StatusOK, jobToResponse(&existing))
}

// Delete deletes a job
func (h *JobHandler) Delete(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var job kubeadpv1alpha1.Job
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &job); err != nil {
		writeError(w, http.StatusNotFound, "Job not found", err.Error())
		return
	}

	if err := k8sClient.Delete(ctx, &job); err != nil {
		writeK8sError(w, "Failed to delete job", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Stop stops a running job by adding the stop annotation
func (h *JobHandler) Stop(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	// Authorized via jobs/stop subresource by authzMiddleware; use server client
	// so callers with only jobs/stop do not need full update on jobs.
	k8sClient := h.defaultClient

	var job kubeadpv1alpha1.Job
	var notRunningPhase kubeadpv1alpha1.JobPhase
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		notRunningPhase = ""
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &job); err != nil {
			return err
		}
		if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
			notRunningPhase = job.Status.Phase
			return nil
		}
		if job.Annotations == nil {
			job.Annotations = make(map[string]string)
		}
		job.Annotations["kubeadp.io/stop"] = "true"
		return k8sClient.Update(ctx, &job)
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Job not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to stop job", err)
		return
	}
	if notRunningPhase != "" {
		writeError(w, http.StatusBadRequest, "Job is not running", fmt.Sprintf("Job phase is %s", notRunningPhase))
		return
	}

	writeJSON(w, http.StatusOK, jobToResponse(&job))
}

// GetLogs streams job logs via Server-Sent Events. Podless (agentRef) Jobs run on
// the Agent's worker pod, so their log is served from the worker's job log
// endpoint instead of a Job Pod.
func (h *JobHandler) GetLogs(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	// Check if follow mode is requested (default: true for SSE)
	follow := r.URL.Query().Get("follow") != "false"
	// Container name (default: agent)
	container := r.URL.Query().Get("container")
	if container == "" {
		container = "agent"
	}

	var job kubeadpv1alpha1.Job
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &job); err != nil {
		writeError(w, http.StatusNotFound, "Job not found", err.Error())
		return
	}

	if job.Status.PodName == "" {
		// Podless Job (agentRef): stream the Agent worker's job log. The caller was
		// already authorized for jobs/logs by the authz middleware, so the worker
		// token Secret is read with the server's own identity.
		h.streamWorkerLog(ctx, w, r, k8sClient, namespace, name, &job)
		return
	}

	// Pod is always in the same namespace as the Job
	podNamespace := namespace

	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming not supported", "")
		return
	}

	// Check if pod exists
	var pod corev1.Pod
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: podNamespace, Name: job.Status.PodName}, &pod); err != nil {
		writeSSEEvent(w, flusher, types.LogEvent{Type: "error", Message: fmt.Sprintf("Pod not found: %s", err.Error())})
		return
	}

	// Send initial status
	phase := string(job.Status.Phase)
	podPhase := string(pod.Status.Phase)
	writeSSEEvent(w, flusher, types.LogEvent{Type: "status", Phase: &phase, PodPhase: &podPhase})

	// Stream pod logs using impersonated clientset for RBAC enforcement
	clientset := clientsetFromContext(ctx, h.defaultClientset)
	h.streamPodLogs(ctx, w, flusher, clientset, podNamespace, job.Status.PodName, container, follow, namespace, name)
}

// streamWorkerLog serves the log of a podless (agentRef) Job from its Agent's
// worker. The worker's job-log endpoint is polled at a small interval and
// streamed as SSE events so clients (dashboard, CLI) get one consistent stream.
func (h *JobHandler) streamWorkerLog(ctx context.Context, w http.ResponseWriter, r *http.Request, k8sClient client.Client, namespace, name string, job *kubeadpv1alpha1.Job) {
	adpClient, _, jobID, err := resolveJobWorkerClient(ctx, k8sClient, h.defaultClient, h.clusterDomain, namespace, name)
	if err != nil {
		writeResolveError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming not supported", "")
		return
	}

	follow := r.URL.Query().Get("follow") != "false"
	phase := string(job.Status.Phase)
	writeSSEEvent(w, flusher, types.LogEvent{Type: "status", Phase: &phase})

	// For a job that already reached a terminal phase the worker log is complete,
	// so drain it once and end the stream (mirrors pod logs of a finished pod
	// closing at EOF). A polling stream that never ends would hang non-SSE
	// consumers (e.g. a plain GET from the CLI or a test harness).
	terminal := job.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeadpv1alpha1.JobPhaseFailed
	offset := uint64(0)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		content, nextOffset, err := adpClient.LogPlane(ctx, jobID, offset, "control")
		if err == nil && nextOffset > offset {
			if content != "" {
				text := content
				writeSSEEvent(w, flusher, types.LogEvent{Type: "log", Content: &text})
			}
			offset = nextOffset
		}
		if !follow || terminal {
			writeSSEEvent(w, flusher, types.LogEvent{Type: "complete", Phase: &phase})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// streamPodLogs streams actual pod logs using the provided clientset (impersonated for RBAC).
func (h *JobHandler) streamPodLogs(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, clientset kubernetes.Interface, podNamespace, podName, container string, follow bool, jobNamespace, jobName string) {
	// Create pod log options
	logOptions := &corev1.PodLogOptions{
		Container: container,
		Follow:    follow,
	}

	// Get log stream from clientset (uses impersonated identity for RBAC)
	req := clientset.CoreV1().Pods(podNamespace).GetLogs(podName, logOptions)
	stream, err := req.Stream(ctx)
	if err != nil {
		// If container not found or not ready, try without specifying container
		logOptions.Container = ""
		req = clientset.CoreV1().Pods(podNamespace).GetLogs(podName, logOptions)
		stream, err = req.Stream(ctx)
		if err != nil {
			// PodInitializing is expected during init container execution, not a real error
			if strings.Contains(err.Error(), "PodInitializing") || strings.Contains(err.Error(), "is waiting to start") {
				writeSSEEvent(w, flusher, types.LogEvent{Type: "info", Message: "Pod is initializing, logs will be available shortly..."})
			} else {
				writeSSEEvent(w, flusher, types.LogEvent{Type: "error", Message: fmt.Sprintf("Failed to get logs: %s", err.Error())})
			}
			return
		}
	}
	defer func() { _ = stream.Close() }()

	// Read logs line by line and send as SSE events
	reader := bufio.NewReader(stream)
	for {
		select {
		case <-ctx.Done():
			return
		default:
			line, err := reader.ReadBytes('\n')
			if len(line) > 0 {
				logContent := string(line)
				writeSSEEvent(w, flusher, types.LogEvent{Type: "log", Content: &logContent})
			}
			if err != nil {
				if err == io.EOF {
					// Check if job is completed
					k8sClient := h.getClient(ctx)
					var job kubeadpv1alpha1.Job
					phase := "Unknown"
					if getErr := k8sClient.Get(ctx, client.ObjectKey{Namespace: jobNamespace, Name: jobName}, &job); getErr == nil {
						phase = string(job.Status.Phase)
					}
					writeSSEEvent(w, flusher, types.LogEvent{Type: "complete", Phase: &phase})
					return
				}
				writeSSEEvent(w, flusher, types.LogEvent{Type: "error", Message: fmt.Sprintf("Read error: %s", err.Error())})
				return
			}
		}
	}
}

// writeSSEEvent marshals a LogEvent to JSON and writes it as an SSE data event
func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, event types.LogEvent) {
	data, err := json.Marshal(event)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

// jobToResponse converts a Job CRD to an API response
func jobToResponse(job *kubeadpv1alpha1.Job) types.JobResponse {
	var description string
	if job.Spec.Description != nil {
		description = *job.Spec.Description
	}

	resp := types.JobResponse{
		Name:        job.Name,
		Namespace:   job.Namespace,
		Phase:       string(job.Status.Phase),
		Description: description,
		PodName:     job.Status.PodName,
		CreatedAt:   job.CreationTimestamp.Time,
		Labels:      job.Labels,
	}

	// Timeout
	if job.Spec.Timeout != nil {
		resp.Timeout = job.Spec.Timeout.Duration.String()
	}

	resp.JobID = job.Status.JobID
	resp.Worker = job.Status.Worker
	resp.Stall = job.Status.Stall
	resp.ActionRequests = job.Spec.ActionRequests
	resp.Actions = job.Status.Actions
	resp.ResourceVersion = job.ResourceVersion
	resp.Generation = job.Generation
	resp.Access = job.Spec.Access
	resp.AccessStatus = job.Status.Access
	resp.TrackerTask = job.Annotations[kubeadpv1alpha1.AnnotationTrackerTask]
	resp.TrackerURL = job.Annotations[kubeadpv1alpha1.AnnotationTrackerURL]

	if job.Spec.AgentRef != nil {
		resp.AgentRef = &types.AgentReference{
			Name: job.Spec.AgentRef.Name,
		}
	}

	// Use resolved agent ref from status if available
	if job.Status.AgentRef != nil {
		resp.AgentRef = &types.AgentReference{
			Name: job.Status.AgentRef.Name,
		}
	}

	// Template ref
	if job.Spec.TemplateRef != nil {
		resp.TemplateRef = &types.AgentTemplateReference{
			Name: job.Spec.TemplateRef.Name,
		}
	}
	if job.Status.TemplateRef != nil {
		resp.TemplateRef = &types.AgentTemplateReference{
			Name: job.Status.TemplateRef.Name,
		}
	}

	// Session info
	if job.Status.Session != nil {
		resp.Session = &types.SessionInfoResponse{
			ID:    job.Status.Session.ID,
			Title: job.Status.Session.Title,
		}
		if job.Status.Session.Summary != nil {
			s := job.Status.Session.Summary
			resp.Session.Summary = &types.SessionSummaryResponse{
				MessageCount: s.MessageCount,
				Cost:         s.Cost,
				FilesChanged: s.FilesChanged,
				Additions:    s.Additions,
				Deletions:    s.Deletions,
			}
			if s.TokenUsage != nil {
				resp.Session.Summary.TokenUsage = &types.TokenUsageResponse{
					Input:     s.TokenUsage.Input,
					Output:    s.TokenUsage.Output,
					Reasoning: s.TokenUsage.Reasoning,
					Cache:     s.TokenUsage.Cache,
				}
			}
		}
	}

	if job.Status.StartTime != nil {
		t := job.Status.StartTime.Time
		resp.StartTime = &t
	}

	if job.Status.CompletionTime != nil {
		t := job.Status.CompletionTime.Time
		resp.CompletionTime = &t
	}

	// Calculate duration
	if resp.StartTime != nil {
		endTime := time.Now()
		if resp.CompletionTime != nil {
			endTime = *resp.CompletionTime
		}
		resp.Duration = endTime.Sub(*resp.StartTime).Round(time.Second).String()
	}

	// Convert conditions
	for _, c := range job.Status.Conditions {
		resp.Conditions = append(resp.Conditions, types.Condition{
			Type:    c.Type,
			Status:  string(c.Status),
			Reason:  c.Reason,
			Message: c.Message,
		})
	}

	resp.Features = features.Compute(features.ScopeInput{Job: job})
	return resp
}

// applyJobOptions copies the worker job options of a request onto a JobSpec.
func applyJobOptions(spec *kubeadpv1alpha1.JobSpec, o types.JobStartOptions) error {
	spec.Project = o.Project
	spec.GitRef = o.GitRef
	spec.Model = o.Model
	spec.Effort = o.Effort
	spec.Sandbox = o.Sandbox
	spec.AddDirs = o.AddDirs
	spec.Plan = o.Plan
	spec.Proxy = o.Proxy
	if o.PrintTimeout != "" {
		d, err := time.ParseDuration(o.PrintTimeout)
		if err != nil || d <= 0 {
			return fmt.Errorf("printTimeout: expected a positive Go duration")
		}
		spec.PrintTimeout = &metav1.Duration{Duration: d}
	}
	if o.Hindsight != nil {
		spec.Hindsight = &kubeadpv1alpha1.JobHindsight{Enabled: o.Hindsight.Enabled, Bank: o.Hindsight.Bank, Query: o.Hindsight.Query}
	}
	if o.FromPatch != "" {
		spec.FromPatch = &kubeadpv1alpha1.FromPatchSource{Text: o.FromPatch}
	}
	return nil
}
