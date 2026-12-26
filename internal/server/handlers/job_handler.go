// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/features"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
	"github.com/cjblackout/kubeadp/internal/teams"
)

// JobHandler handles job-related HTTP requests
type JobHandler struct {
	defaultClient client.Client
	clusterDomain string
	// clientset and the A2A policy dependencies are set by WithMesh; they let
	// a run (a session or a job) start a job through the operator by
	// presenting its own kubeadp-mesh ServiceAccount token.
	clientset kubernetes.Interface
	a2aStore  *a2a.BundleStore
	a2aReader client.Reader
}

// NewJobHandler creates a new JobHandler
func NewJobHandler(c client.Client) *JobHandler {
	return &JobHandler{
		defaultClient: c,
		clusterDomain: "cluster.local",
	}
}

// NewJobHandlerWithClusterDomain creates a new JobHandler with the given cluster domain,
// used to validate Agent worker URLs when a podless (agentRef) Job falls back to the
// worker's job log.
func NewJobHandlerWithClusterDomain(c client.Client, clusterDomain string) *JobHandler {
	h := NewJobHandler(c)
	if clusterDomain != "" {
		h.clusterDomain = clusterDomain
	}
	return h
}

// WithMesh wires the mesh authentication dependencies a run needs to start a
// job through the operator: the clientset (TokenReview and SubjectAccessReview),
// the compiled A2A policy store, and the reader used for its snapshot.
func (h *JobHandler) WithMesh(clientset kubernetes.Interface, a2aStore *a2a.BundleStore, a2aReader client.Reader) *JobHandler {
	h.clientset = clientset
	h.a2aStore = a2aStore
	h.a2aReader = a2aReader
	return h
}

// ResolveMeshRun authenticates a kubeadp-mesh token as a run (session, job or
// agent) that may start a job through the operator. It returns a nil principal
// and zero status when the token is not a mesh credential (the caller then falls
// back to the user path), a Forbidden status for a mesh token that does not
// resolve, and an error on a Kubernetes API failure.
func (h *JobHandler) ResolveMeshRun(ctx context.Context, token string) (*a2a.Principal, int, error) {
	if h.a2aStore == nil || h.clientset == nil {
		return nil, 0, nil
	}
	return resolveMeshRun(ctx, h.defaultClient, h.clientset, func(ctx context.Context) (*a2a.PolicyBundle, error) {
		bundle, _, _, err := h.a2aStore.Snapshot(ctx, h.a2aReader, time.Now())
		return bundle, err
	}, token)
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

	// Filter by name, phase and state (in-memory)
	var filteredItems []kubeadpv1alpha1.Job
	for _, job := range jobList.Items {
		if !MatchesResourceNameFilter(job.Name, job.Spec.DisplayName, filterOpts.Name) {
			continue
		}
		if filterOpts.Phase != "" && !MatchesPhaseFilter(string(job.Status.Phase), filterOpts.Phase) {
			continue
		}
		if filterOpts.State != "" && !MatchesPhaseFilter(jobState(&job), filterOpts.State) {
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
		writeK8sError(w, "Failed to get Job", err)
		return
	}

	writeResourceOutput(w, r, http.StatusOK, &job, jobToResponse(&job))
}

// Create creates a new job
func (h *JobHandler) Create(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)
	readClient := k8sClient
	if run, isRun := meshRunFromContext(ctx); isRun {
		if namespace != run.Namespace {
			writeJSONError(w, http.StatusForbidden, "Forbidden: a run can only start jobs in its own namespace")
			return
		}
		readClient = h.defaultClient
	}

	var req types.CreateJobRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	// Description is required
	if req.Description == "" {
		writeError(w, http.StatusBadRequest, "Description is required", "")
		return
	}
	if req.DisplayName != "" {
		if err := validateDisplayName(req.DisplayName); err != nil {
			writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
			return
		}
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
		},
		Spec: kubeadpv1alpha1.JobSpec{},
	}

	job.Spec.Access = normalizeAccessSpec(req.Access)
	job.Spec.Credentials = req.Credentials

	// Set description if provided
	if req.Description != "" {
		job.Spec.Description = &req.Description
	}

	// Set an explicit name, or leave the name to be computed from the display
	// name below.
	if req.Name != "" {
		job.Name = req.Name
	}

	job.Spec.DisplayName = req.DisplayName

	if req.AgentRef == nil {
		writeError(w, http.StatusBadRequest, "Invalid request", "agentRef is required: a job runs on an Agent")
		return
	}
	var agent kubeadpv1alpha1.Agent
	if err := readClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: req.AgentRef.Name}, &agent); err != nil {
		if !apierrors.IsNotFound(err) {
			writeK8sError(w, "Failed to get agent", err)
			return
		}
	} else if agent.Namespace == namespace && !agent.HostsJobs() {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("Agent %s does not host jobs", req.AgentRef.Name), "")
		return
	}
	job.Spec.AgentRef = &kubeadpv1alpha1.AgentReference{Name: req.AgentRef.Name}

	// With no explicit name, the object name is derived once from the display
	// name and the Agent name (never silently changed to a second name; a
	// collision answers 409). Without a display name either, present behaviour
	// stays: the name is server-generated.
	if job.Name == "" {
		if req.DisplayName != "" {
			n, err := computeResourceName(req.DisplayName, req.AgentRef.Name)
			if err != nil {
				writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
				return
			}
			job.Name = n
		} else {
			job.GenerateName = "job-"
		}
	}

	// A Job runs in a Project attached to its Agent. Without one the create is
	// refused (the controller would otherwise fail the Job on submission); a
	// repository must belong to that Project.
	if !resolveRequestedProject(ctx, readClient, w, &agent, namespace, req.Project, req.Repository) {
		return
	}

	if !requireModel(w, req.Model) {
		return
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

	job.Spec.Contexts = req.Contexts
	job.Spec.Grants = req.Grants
	job.Spec.Skills = req.Skills
	job.Spec.MCPServers = req.MCPServers
	job.Spec.Instructions = req.Instructions

	// Copy request annotations (for example the quota-override annotation of
	// the "Start Anyway" choice); admission policies validate them.
	if len(req.Annotations) > 0 {
		job.Annotations = req.Annotations
	}

	// A run (a session or a job) starting a job is authorized by its own mesh
	// token, not by a user's Kubernetes RBAC. The starter is recorded in the
	// origin labels and is never taken from the request body.
	if run, ok := meshRunFromContext(ctx); ok {
		if !h.checkRunJobOptions(ctx, readClient, w, run, &req) {
			return
		}
		if !h.authorizeRunJobStart(ctx, w, run, namespace, req.AgentRef.Name) {
			return
		}
		if !stampRunOrigin(w, job, run) {
			return
		}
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
			writeError(w, http.StatusConflict, "Conflict", "This job was modified by another user. Reload the page and repeat the change.")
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

// PatchDisplayName changes the display name of a Job. The display name is the
// only field a Job patch may change: the object name is immutable after
// creation, and the rest of the spec is set at creation time.
func (h *JobHandler) PatchDisplayName(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var req specPatchRequest
	if !decodeManifest(w, r, &req) {
		return
	}
	if len(req.Spec) != 1 || req.Spec["displayName"] == nil {
		writeError(w, http.StatusBadRequest, "Invalid change", "only spec.displayName can be changed on a job")
		return
	}
	displayName, ok := req.Spec["displayName"].(string)
	if !ok {
		writeError(w, http.StatusBadRequest, "Invalid change", "spec.displayName must be a string")
		return
	}
	if err := validateDisplayName(displayName); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
		return
	}

	var job kubeadpv1alpha1.Job
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &job); err != nil {
			return err
		}
		if job.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeadpv1alpha1.JobPhaseFailed {
			return errJobFinished
		}
		if req.Generation > 0 && job.Generation != req.Generation {
			return errGenerationConflict
		}
		job.Spec.DisplayName = displayName
		return k8sClient.Update(ctx, &job)
	})
	if err != nil {
		if errors.Is(err, errJobFinished) {
			writeError(w, http.StatusConflict, "Job is finished", "The display name cannot be changed on a finished job.")
			return
		}
		if errors.Is(err, errGenerationConflict) {
			writeError(w, http.StatusConflict, "Conflict", "This job was modified by another user. Reload the page and repeat the change.")
			return
		}
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "Job not found", err.Error())
			return
		}
		writeK8sError(w, "Failed to update job", err)
		return
	}
	writeJSON(w, http.StatusOK, jobToResponse(&job))
}

// Delete deletes a job
func (h *JobHandler) Delete(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var job kubeadpv1alpha1.Job
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &job); err != nil {
		writeK8sError(w, "Failed to get Job", err)
		return
	}

	if err := k8sClient.Delete(ctx, &job); err != nil {
		writeK8sError(w, "Failed to delete job", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Stop stops a job that has not ended, also one that still waits, by adding the stop annotation
func (h *JobHandler) Stop(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	// Authorized via jobs/stop subresource by authzMiddleware; use server client
	// so callers with only jobs/stop do not need full update on jobs.
	k8sClient := h.defaultClient

	var job kubeadpv1alpha1.Job
	var endedPhase kubeadpv1alpha1.JobPhase
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		endedPhase = ""
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &job); err != nil {
			return err
		}
		if job.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeadpv1alpha1.JobPhaseFailed {
			endedPhase = job.Status.Phase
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
	if endedPhase != "" {
		writeError(w, http.StatusBadRequest, "Job has ended", fmt.Sprintf("Job phase is %s", endedPhase))
		return
	}

	writeJSON(w, http.StatusOK, jobToResponse(&job))
}

// GetLogs streams the log of a Job from the worker of its Agent as Server-Sent Events.
func (h *JobHandler) GetLogs(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	ctx := r.Context()
	k8sClient := h.getClient(ctx)

	var job kubeadpv1alpha1.Job
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &job); err != nil {
		writeK8sError(w, "Failed to get Job", err)
		return
	}

	// The caller was already authorized for jobs/logs by the authz middleware, so the worker token
	// Secret is read with the server's own identity.
	h.streamWorkerLog(ctx, w, r, k8sClient, namespace, name, &job)
}

// streamWorkerLog polls the job log endpoint of the worker at a small interval and
// streams what is new, so clients (dashboard, CLI) get one consistent stream.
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
	// so drain it once and end the stream. A polling stream that never ends would hang non-SSE
	// consumers (e.g. a plain GET from the CLI or a test harness).
	terminal := job.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeadpv1alpha1.JobPhaseFailed
	offset := uint64(0)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		// Read the control-plane log in bounded portions so a long log is never
		// buffered whole in memory; drain any further portions before pausing.
		for {
			content, nextOffset, hasMore, err := adpClient.LogPlanePortion(ctx, jobID, offset, "control", kubeadp.DefaultLogLimit)
			if err != nil {
				break
			}
			if content != "" && nextOffset > offset {
				text := content
				writeSSEEvent(w, flusher, types.LogEvent{Type: "log", Content: &text})
			}
			if nextOffset <= offset {
				break
			}
			offset = nextOffset
			if !hasMore {
				break
			}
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
		DisplayName: job.Spec.DisplayName,
		Description: description,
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
	resp.Project = job.Spec.Project
	resp.Repository = job.Spec.Repository
	resp.Model = job.Spec.Model
	resp.ActionRequests = job.Spec.ActionRequests
	resp.Actions = job.Status.Actions
	resp.ResourceVersion = job.ResourceVersion
	resp.Generation = job.Generation
	resp.Access = job.Spec.Access
	resp.AccessStatus = job.Status.Access
	resp.Credentials = job.Spec.Credentials
	resp.CredentialsStatus = job.Status.Credentials
	resp.Effective = job.Status.Effective
	resp.TrackerTask = job.Annotations[kubeadpv1alpha1.AnnotationTrackerTask]
	resp.TrackerURL = job.Annotations[kubeadpv1alpha1.AnnotationTrackerURL]
	if job.Status.QuotaNextCheck != nil {
		resp.QuotaNextCheck = &job.Status.QuotaNextCheck.Time
	}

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
	spec.Repository = o.Repository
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
		spec.Hindsight = &kubeadpv1alpha1.JobHindsight{
			Enabled:  o.Hindsight.Enabled,
			Query:    o.Hindsight.Query,
			TurnSync: o.Hindsight.TurnSync,
		}
	}
	spec.FromWorktree = o.FromWorktree
	if o.MaxRuntime != "" {
		d, err := time.ParseDuration(o.MaxRuntime)
		if err != nil || d <= 0 {
			return fmt.Errorf("maxRuntime: expected a positive Go duration")
		}
		spec.MaxRuntime = &metav1.Duration{Duration: d}
	}
	if o.StallPolicy != nil {
		sp := &kubeadpv1alpha1.StallPolicy{
			Enabled:    o.StallPolicy.Enabled,
			MaxRetries: o.StallPolicy.MaxRetries,
		}
		if o.StallPolicy.Threshold != "" {
			d, err := time.ParseDuration(o.StallPolicy.Threshold)
			if err != nil || d <= 0 {
				return fmt.Errorf("stallPolicy.threshold: expected a positive Go duration")
			}
			sp.Threshold = &metav1.Duration{Duration: d}
		}
		if o.StallPolicy.Backoff != "" {
			d, err := time.ParseDuration(o.StallPolicy.Backoff)
			if err != nil || d <= 0 {
				return fmt.Errorf("stallPolicy.backoff: expected a positive Go duration")
			}
			sp.Backoff = &metav1.Duration{Duration: d}
		}
		if o.StallPolicy.BackoffMax != "" {
			d, err := time.ParseDuration(o.StallPolicy.BackoffMax)
			if err != nil || d <= 0 {
				return fmt.Errorf("stallPolicy.backoffMax: expected a positive Go duration")
			}
			sp.BackoffMax = &metav1.Duration{Duration: d}
		}
		spec.StallPolicy = sp
	}
	if o.Compaction != nil {
		spec.Compaction = &kubeadpv1alpha1.JobCompaction{
			BeforeRetry: o.Compaction.BeforeRetry,
		}
	}
	if o.FromPatch != nil {
		fp := &kubeadpv1alpha1.FromPatchSource{
			ConfigMapKeyRef: o.FromPatch.ConfigMapKeyRef,
		}
		if o.FromPatch.Text != "" {
			fp.Text = o.FromPatch.Text
		}
		spec.FromPatch = fp
	}
	return nil
}

// checkRunJobOptions refuses options that would let an untrusted run leave its
// sandbox or read resources outside what its own starter was allowed.
//
// Fields a run may set freely: name, displayName, description, agentRef,
// timeout, project, repository, gitRef, model, effort, plan, printTimeout,
// hindsight, maxRuntime, stallPolicy, Text contexts, inline fromPatch.text,
// access (checked by Kubernetes access-policy under the impersonated run
// account), and annotations (origin labels are overwritten; quota-override is
// checked by Kubernetes admission policy under the impersonated run account).
//
// Restricted fields (refused with 403 unless the starter had the same):
//   - sandbox: false
//   - addDirs
//   - fromWorktree
//   - proxy
//   - fromPatch.configMapKeyRef
//   - non-Text contexts (Git, ConfigMap, URL, etc.); ConfigMap is also allowed
//     when a SubjectAccessReview grants the run get on that ConfigMap
//   - grants: only paths and environment variables the starter was granted
//   - skills: only skills the starter declared (name, repository, ref)
//   - mcpServers: only servers the starter declared (name, package)
//   - instructions: only the ConfigMap name and key the starter had
func (h *JobHandler) checkRunJobOptions(ctx context.Context, readClient client.Client, w http.ResponseWriter, run *a2a.Principal, req *types.CreateJobRequest) bool {
	wantsSandboxOff := req.Sandbox != nil && !*req.Sandbox
	wantsAddDirs := len(req.AddDirs) > 0
	wantsWorktree := req.FromWorktree != ""
	wantsProxy := req.Proxy != ""
	wantsPatchCM := req.FromPatch != nil && req.FromPatch.ConfigMapKeyRef != nil
	wantsNonTextCtx := false
	for _, c := range req.Contexts {
		if c.Type != kubeadpv1alpha1.ContextTypeText {
			wantsNonTextCtx = true
			break
		}
	}
	wantsGrants := req.Grants != nil
	wantsSkills := len(req.Skills) > 0
	wantsMCPServers := len(req.MCPServers) > 0
	wantsInstructions := req.Instructions != nil

	if !wantsSandboxOff && !wantsAddDirs && !wantsWorktree && !wantsProxy && !wantsPatchCM && !wantsNonTextCtx &&
		!wantsGrants && !wantsSkills && !wantsMCPServers && !wantsInstructions {
		return true
	}

	var starterJob *kubeadpv1alpha1.Job
	var starterSession *kubeadpv1alpha1.AgentSession
	switch run.Kind {
	case a2a.PrincipalKindJob:
		var j kubeadpv1alpha1.Job
		if err := readClient.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: run.Name}, &j); err != nil {
			writeJSONError(w, http.StatusForbidden, "Forbidden: cannot verify starter job options")
			return false
		}
		starterJob = &j
	case a2a.PrincipalKindSession:
		var s kubeadpv1alpha1.AgentSession
		if err := readClient.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: run.Name}, &s); err != nil {
			writeJSONError(w, http.StatusForbidden, "Forbidden: cannot verify starter session options")
			return false
		}
		starterSession = &s
	}

	if wantsSandboxOff {
		allowed := (starterJob != nil && starterJob.Spec.Sandbox != nil && !*starterJob.Spec.Sandbox) ||
			(starterSession != nil && starterSession.Spec.Sandbox != nil && !*starterSession.Spec.Sandbox)
		if !allowed {
			writeJSONError(w, http.StatusForbidden, "Forbidden: a run cannot disable the sandbox")
			return false
		}
	}
	if wantsAddDirs {
		if starterJob == nil {
			writeJSONError(w, http.StatusForbidden, "Forbidden: a run cannot set addDirs")
			return false
		}
		for _, dir := range req.AddDirs {
			if !slices.Contains(starterJob.Spec.AddDirs, dir) {
				writeJSONError(w, http.StatusForbidden, "Forbidden: a run cannot add directories outside its own allowed addDirs")
				return false
			}
		}
	}
	if wantsWorktree {
		if starterJob == nil || starterJob.Spec.FromWorktree != req.FromWorktree {
			writeJSONError(w, http.StatusForbidden, "Forbidden: a run cannot start a job from another worktree")
			return false
		}
	}
	if wantsProxy {
		if starterJob == nil || starterJob.Spec.Proxy != req.Proxy {
			writeJSONError(w, http.StatusForbidden, "Forbidden: a run cannot override proxy")
			return false
		}
	}
	if wantsPatchCM {
		same := starterJob != nil &&
			starterJob.Spec.FromPatch != nil &&
			starterJob.Spec.FromPatch.ConfigMapKeyRef != nil &&
			starterJob.Spec.FromPatch.ConfigMapKeyRef.Name == req.FromPatch.ConfigMapKeyRef.Name &&
			starterJob.Spec.FromPatch.ConfigMapKeyRef.Key == req.FromPatch.ConfigMapKeyRef.Key
		if !same {
			writeJSONError(w, http.StatusForbidden, "Forbidden: a run cannot reference a ConfigMap patch its starter did not have")
			return false
		}
	}
	if wantsNonTextCtx {
		if !h.checkRunContexts(ctx, w, run, starterJob, req.Contexts) {
			return false
		}
	}
	if wantsGrants {
		var starter *kubeadpv1alpha1.SessionGrants
		switch {
		case starterJob != nil:
			starter = starterJob.Spec.Grants
		case starterSession != nil:
			starter = starterSession.Spec.Grants
		}
		if !starterGrantsContain(starter, req.Grants) {
			writeJSONError(w, http.StatusForbidden, "Forbidden: a run cannot grant paths or environment variables its starter was not granted")
			return false
		}
	}
	if wantsSkills {
		var skills []kubeadpv1alpha1.SkillSource
		switch {
		case starterJob != nil:
			skills = starterJob.Spec.Skills
		case starterSession != nil:
			skills = starterSession.Spec.Skills
		}
		for _, want := range req.Skills {
			if !starterHasSkill(skills, want) {
				writeJSONError(w, http.StatusForbidden, fmt.Sprintf("Forbidden: a run cannot add a skill its starter did not have (%s)", want.Name))
				return false
			}
		}
	}
	if wantsMCPServers {
		var servers []kubeadpv1alpha1.MCPServerSpec
		switch {
		case starterJob != nil:
			servers = starterJob.Spec.MCPServers
		case starterSession != nil:
			servers = starterSession.Spec.MCPServers
		}
		for _, want := range req.MCPServers {
			if !starterHasMCPServer(servers, want) {
				writeJSONError(w, http.StatusForbidden, fmt.Sprintf("Forbidden: a run cannot add an MCP server its starter did not have (%s)", want.Name))
				return false
			}
		}
	}
	if wantsInstructions {
		var starterInstr *corev1.ConfigMapKeySelector
		switch {
		case starterJob != nil:
			starterInstr = starterJob.Spec.Instructions
		case starterSession != nil:
			starterInstr = starterSession.Spec.Instructions
		}
		if starterInstr == nil || starterInstr.Name != req.Instructions.Name || starterInstr.Key != req.Instructions.Key {
			writeJSONError(w, http.StatusForbidden, "Forbidden: a run cannot reference instruction ConfigMaps its starter did not have")
			return false
		}
	}
	return true
}

// starterGrantsContain reports whether every path and environment variable of
// want is already granted to the starter.
func starterGrantsContain(starter, want *kubeadpv1alpha1.SessionGrants) bool {
	if want == nil {
		return true
	}
	if starter == nil {
		return false
	}
	for _, v := range want.Env {
		if !slices.Contains(starter.Env, v) {
			return false
		}
	}
	for _, p := range want.ROPaths {
		if !slices.Contains(starter.ROPaths, p) {
			return false
		}
	}
	for _, p := range want.RWPaths {
		if !slices.Contains(starter.RWPaths, p) {
			return false
		}
	}
	return true
}

// starterHasSkill reports whether the starter declared the same skill: same
// name and repository, and — when the request pins a ref — the same ref.
func starterHasSkill(skills []kubeadpv1alpha1.SkillSource, want kubeadpv1alpha1.SkillSource) bool {
	for _, have := range skills {
		if have.Name != want.Name || have.Git == nil || want.Git == nil {
			continue
		}
		if have.Git.Repository != want.Git.Repository {
			continue
		}
		if want.Git.Ref != "" && have.Git.Ref != want.Git.Ref {
			continue
		}
		if sameGitSecretRef(have.Git.SecretRef, want.Git.SecretRef) {
			return true
		}
	}
	return false
}

// starterHasMCPServer reports whether the starter declared an MCP server with
// the same name and package.
func starterHasMCPServer(servers []kubeadpv1alpha1.MCPServerSpec, want kubeadpv1alpha1.MCPServerSpec) bool {
	for _, have := range servers {
		if have.Name == want.Name && have.Package == want.Package {
			return true
		}
	}
	return false
}

func (h *JobHandler) checkRunContexts(ctx context.Context, w http.ResponseWriter, run *a2a.Principal, starterJob *kubeadpv1alpha1.Job, contexts []kubeadpv1alpha1.ContextItem) bool {
	for _, c := range contexts {
		if c.Type == kubeadpv1alpha1.ContextTypeText {
			continue
		}
		label := c.Name
		if label == "" {
			label = string(c.Type)
		}
		if starterHasContext(starterJob, c) {
			continue
		}
		if c.Type == kubeadpv1alpha1.ContextTypeConfigMap && c.ConfigMap != nil && c.ConfigMap.Name != "" && h.clientset != nil {
			sar := &authzv1.SubjectAccessReview{Spec: authzv1.SubjectAccessReviewSpec{
				User: run.Subject(),
				ResourceAttributes: &authzv1.ResourceAttributes{
					Namespace: run.Namespace,
					Verb:      "get",
					Group:     "",
					Resource:  "configmaps",
					Name:      c.ConfigMap.Name,
				},
			}}
			res, err := h.clientset.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
			if err != nil {
				writeK8sError(w, "Failed to authorize context configmap", err)
				return false
			}
			if res.Status.Allowed {
				continue
			}
		}
		writeJSONError(w, http.StatusForbidden, fmt.Sprintf("Forbidden: context %q (%s) is not allowed for this run", label, c.Type))
		return false
	}
	return true
}

func starterHasContext(starter *kubeadpv1alpha1.Job, want kubeadpv1alpha1.ContextItem) bool {
	if starter == nil {
		return false
	}
	for _, have := range starter.Spec.Contexts {
		if have.Type != want.Type {
			continue
		}
		switch want.Type {
		case kubeadpv1alpha1.ContextTypeConfigMap:
			if have.ConfigMap != nil && want.ConfigMap != nil &&
				have.ConfigMap.Name == want.ConfigMap.Name &&
				have.ConfigMap.Key == want.ConfigMap.Key {
				return true
			}
		case kubeadpv1alpha1.ContextTypeGit:
			if have.Git != nil && want.Git != nil &&
				have.Git.Repository == want.Git.Repository &&
				have.Git.Path == want.Git.Path &&
				sameGitSecretRef(have.Git.SecretRef, want.Git.SecretRef) {
				return true
			}
		case kubeadpv1alpha1.ContextTypeURL:
			if have.URL != nil && want.URL != nil &&
				have.URL.Source == want.URL.Source &&
				sameURLSecretRef(have.URL.SecretRef, want.URL.SecretRef) {
				return true
			}
		default:
			return true
		}
	}
	return false
}

func sameGitSecretRef(a, b *kubeadpv1alpha1.GitSecretReference) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func sameURLSecretRef(a, b *kubeadpv1alpha1.URLSecretReference) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// authorizeRunJobStart checks that a run may start a job on the named Agent:
// the A2A policy must allow the run the jobs:start action against that Agent,
// and the run's own ServiceAccount must have the create-jobs right in the
// namespace. On a missing right it writes a 403 naming it and returns false.
func (h *JobHandler) authorizeRunJobStart(ctx context.Context, w http.ResponseWriter, run *a2a.Principal, namespace, agentName string) bool {
	bundle, _, _, err := h.a2aStore.Snapshot(ctx, h.a2aReader, time.Now())
	if err != nil {
		writeK8sError(w, "Failed to evaluate job start policy", err)
		return false
	}
	target, ok := bundle.Principals["system:serviceaccount:"+namespace+":"+a2a.AgentSAName(agentName)]
	if !ok {
		writeJSONError(w, http.StatusForbidden, "Forbidden: the target agent cannot start jobs")
		return false
	}
	if decision := a2a.Decide(bundle.Rules, *run, target, a2a.ActionJobsStart, a2a.RequestContext{Time: time.Now(), State: "running"}); !decision.Allow {
		writeJSONError(w, http.StatusForbidden, "Forbidden: missing permission jobs:start")
		return false
	}
	sar := &authzv1.SubjectAccessReview{Spec: authzv1.SubjectAccessReviewSpec{
		User: run.Subject(),
		ResourceAttributes: &authzv1.ResourceAttributes{
			Namespace: namespace,
			Verb:      "create",
			Group:     kubeadpv1alpha1.GroupVersion.Group,
			Resource:  "jobs",
		},
	}}
	res, err := h.clientset.AuthorizationV1().SubjectAccessReviews().Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		writeK8sError(w, "Failed to authorize job create", err)
		return false
	}
	if !res.Status.Allowed {
		writeJSONError(w, http.StatusForbidden, "Forbidden: missing permission create on jobs (kubeadp.io)")
		return false
	}
	return true
}

// stampRunOrigin records the authenticated starter on the created Job in the
// origin labels. It is only ever called with the principal derived from the
// caller's own token, so a starter forged in the request body is ignored.
func stampRunOrigin(w http.ResponseWriter, job *kubeadpv1alpha1.Job, run *a2a.Principal) bool {
	if job.Labels == nil {
		job.Labels = map[string]string{}
	}
	job.Labels[teams.OriginLabel] = run.Name
	if run.Kind == a2a.PrincipalKindSession {
		job.Labels[teams.OriginSessionLabel] = run.Name
	}
	for _, v := range job.Labels {
		if errs := validation.IsValidLabelValue(v); len(errs) > 0 {
			writeError(w, http.StatusBadRequest, "Invalid origin label value", strings.Join(errs, "; "))
			return false
		}
	}
	return true
}
