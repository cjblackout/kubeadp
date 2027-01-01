// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// CronJobHandler handles cronjob-related HTTP requests
type CronJobHandler struct {
	defaultClient client.Client
}

// NewCronJobHandler creates a new CronJobHandler
func NewCronJobHandler(c client.Client) *CronJobHandler {
	return &CronJobHandler{defaultClient: c}
}

func (h *CronJobHandler) getClient(r *http.Request) client.Client {
	return clientFromContext(r.Context(), h.defaultClient)
}

// ListAll returns all CronJobs across all namespaces
func (h *CronJobHandler) ListAll(w http.ResponseWriter, r *http.Request) {
	h.listCronJobs(w, r, "")
}

// List returns CronJobs in a namespace
func (h *CronJobHandler) List(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	h.listCronJobs(w, r, namespace)
}

func (h *CronJobHandler) listCronJobs(w http.ResponseWriter, r *http.Request, namespace string) {
	ctx := r.Context()
	k8sClient := h.getClient(r)

	filterOpts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}

	var cronJobList kubeadpv1alpha1.CronJobList
	listOpts := BuildListOptions(namespace, filterOpts)

	if err := k8sClient.List(ctx, &cronJobList, listOpts...); err != nil {
		writeK8sError(w, "Failed to list CronJobs", err)
		return
	}

	// Filter by name
	var filteredItems []kubeadpv1alpha1.CronJob
	for _, ct := range cronJobList.Items {
		if !MatchesNameFilter(ct.Name, filterOpts.Name) {
			continue
		}
		filteredItems = append(filteredItems, ct)
	}

	// Sort by CreationTimestamp
	sort.Slice(filteredItems, func(i, j int) bool {
		if filterOpts.SortOrder == "asc" {
			return filteredItems[i].CreationTimestamp.Before(&filteredItems[j].CreationTimestamp)
		}
		return filteredItems[j].CreationTimestamp.Before(&filteredItems[i].CreationTimestamp)
	})

	totalCount := len(filteredItems)
	start := min(filterOpts.Offset, totalCount)
	end := min(start+filterOpts.Limit, totalCount)
	paginatedItems := filteredItems[start:end]

	response := types.CronJobListResponse{
		CronJobs: make([]types.CronJobResponse, 0, len(paginatedItems)),
		Total:    totalCount,
		Pagination: &types.Pagination{
			Limit:      filterOpts.Limit,
			Offset:     filterOpts.Offset,
			TotalCount: totalCount,
			HasMore:    end < totalCount,
		},
	}

	for _, ct := range paginatedItems {
		response.CronJobs = append(response.CronJobs, cronJobToResponse(&ct))
	}

	writeJSON(w, http.StatusOK, response)
}

// Get returns a specific CronJob
func (h *CronJobHandler) Get(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := h.getClient(r)

	var cronJob kubeadpv1alpha1.CronJob
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &cronJob); err != nil {
		writeK8sError(w, "Failed to get CronJob", err)
		return
	}

	writeResourceOutput(w, r, http.StatusOK, &cronJob, cronJobToResponse(&cronJob))
}

// Create creates a new CronJob
func (h *CronJobHandler) Create(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	k8sClient := h.getClient(r)

	var req types.CreateCronJobRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}

	if req.Schedule == "" {
		writeError(w, http.StatusBadRequest, "Schedule is required", "")
		return
	}

	// Validate cron expression
	cronParser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	if _, err := cronParser.Parse(req.Schedule); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid cron schedule", err.Error())
		return
	}

	// Validate concurrency policy
	if req.ConcurrencyPolicy != "" {
		switch req.ConcurrencyPolicy {
		case "Allow", "Forbid", "Replace":
			// valid
		default:
			writeError(w, http.StatusBadRequest, "Invalid concurrencyPolicy", "must be one of: Allow, Forbid, Replace")
			return
		}
	}

	if req.AgentRef == nil {
		writeError(w, http.StatusBadRequest, "Invalid request", "agentRef is required: a job runs on an Agent")
		return
	}

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: req.AgentRef.Name}, &agent); err != nil {
		if !apierrors.IsNotFound(err) {
			writeK8sError(w, "Failed to get agent", err)
			return
		}
	}

	// A CronJob creates Jobs that run in a Project attached to its Agent. Without
	// a project the create is refused; a repository must belong to that Project.
	if !resolveRequestedProject(r.Context(), k8sClient, w, &agent, namespace, req.Project, req.Repository) {
		return
	}
	if !requireModel(w, req.Model) {
		return
	}

	cronJob := &kubeadpv1alpha1.CronJob{}
	cronJob.Namespace = namespace

	// Without an explicit name the object is named like a job with this display
	// name: from the display name and the Agent.
	if req.Name != "" {
		cronJob.Name = req.Name
	} else if req.DisplayName != "" {
		name, err := computeResourceName(req.DisplayName, req.AgentRef.Name)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
			return
		}
		cronJob.Name = name
	} else {
		cronJob.GenerateName = "cronjob-"
	}

	cronJob.Spec.Schedule = req.Schedule

	if req.TimeZone != "" {
		cronJob.Spec.TimeZone = &req.TimeZone
	}
	if req.ConcurrencyPolicy != "" {
		cronJob.Spec.ConcurrencyPolicy = kubeadpv1alpha1.ConcurrencyPolicy(req.ConcurrencyPolicy)
	}
	cronJob.Spec.SkipOnFailure = req.SkipOnFailure
	if req.Suspend {
		cronJob.Spec.Suspend = &req.Suspend
	}
	if req.StartingDeadlineSeconds != nil {
		cronJob.Spec.StartingDeadlineSeconds = req.StartingDeadlineSeconds
	}
	if req.MaxRetainedJobs != nil {
		cronJob.Spec.MaxRetainedJobs = req.MaxRetainedJobs
	}

	// Build job template
	jobSpec := kubeadpv1alpha1.JobSpec{DisplayName: req.DisplayName}
	if req.Description != "" {
		jobSpec.Description = &req.Description
	}
	jobSpec.AgentRef = &kubeadpv1alpha1.AgentReference{Name: req.AgentRef.Name}
	jobSpec.Access = normalizeAccessSpec(req.Access)
	jobSpec.Contexts = req.Contexts
	jobSpec.Grants = req.Grants
	jobSpec.Skills = req.Skills
	jobSpec.MCPServers = req.MCPServers
	jobSpec.Credentials = req.Credentials
	jobSpec.Instructions = req.Instructions

	if err := applyJobOptions(&jobSpec, req.JobStartOptions); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid job options", err.Error())
		return
	}

	if req.Timeout != "" {
		d, err := time.ParseDuration(req.Timeout)
		if err != nil || d <= 0 {
			writeError(w, http.StatusBadRequest, "Invalid timeout format", "expected a positive Go duration (e.g. 30m, 1h, 2h30m)")
			return
		}
		jobSpec.Timeout = &metav1.Duration{Duration: d}
	}

	// Template annotations (for example the quota-override annotation of the
	// "Start Anyway" choice) are copied to every created Job; admission
	// policies validate them.
	cronJob.Spec.JobTemplate = kubeadpv1alpha1.JobTemplateSpec{
		Spec: jobSpec,
	}
	if len(req.JobTemplateAnnotations) > 0 {
		cronJob.Spec.JobTemplate.Metadata = kubeadpv1alpha1.JobTemplateMeta{
			Annotations: req.JobTemplateAnnotations,
		}
	}

	if err := k8sClient.Create(r.Context(), cronJob); err != nil {
		writeK8sError(w, "Failed to create CronJob", err)
		return
	}

	writeJSON(w, http.StatusCreated, cronJobToResponse(cronJob))
}

// Update updates an existing CronJob.
// Accepts either JSON (UpdateCronJobRequest) or YAML (full CronJob spec replacement).
func (h *CronJobHandler) Update(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := h.getClient(r)

	var existing kubeadpv1alpha1.CronJob
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &existing); err != nil {
		writeK8sError(w, "Failed to get CronJob", err)
		return
	}

	contentType := r.Header.Get("Content-Type")
	if strings.Contains(contentType, "yaml") {
		// YAML mode: full spec replacement (like Agent and AgentTemplate Update)
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Failed to read request body", err.Error())
			return
		}

		var submitted kubeadpv1alpha1.CronJob
		if err := yaml.Unmarshal(body, &submitted); err != nil {
			writeError(w, http.StatusBadRequest, "Invalid YAML", err.Error())
			return
		}
		if submitted.Generation > 0 && submitted.Generation != existing.Generation {
			writeError(w, http.StatusConflict, "Conflict", "This cron job was modified by another user. Reload the page and repeat the change.")
			return
		}

		existing.Spec = submitted.Spec

		// The full-spec replacement may have changed the project or the agent;
		// validate both against the referenced Agent like a create would.
		if !validateCronJobProject(w, r, k8sClient, &existing) {
			return
		}

		if err := updateSpec(r.Context(), k8sClient, &existing, func() { existing.Spec = submitted.Spec }); err != nil {
			writeK8sError(w, "Failed to update CronJob", err)
			return
		}

		writeResourceOutput(w, r, http.StatusOK, &existing, cronJobToResponse(&existing))
		return
	}

	// JSON mode: partial update
	var req types.UpdateCronJobRequest
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB limit
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid request body", err.Error())
		return
	}
	if req.Generation != nil && *req.Generation != existing.Generation {
		writeError(w, http.StatusConflict, "Conflict", "This cron job was modified by another user. Reload the page and repeat the change.")
		return
	}

	if req.Schedule != "" {
		existing.Spec.Schedule = req.Schedule
	}
	if req.TimeZone != nil {
		existing.Spec.TimeZone = req.TimeZone
	}
	if req.ConcurrencyPolicy != "" {
		existing.Spec.ConcurrencyPolicy = kubeadpv1alpha1.ConcurrencyPolicy(req.ConcurrencyPolicy)
	}
	if req.SkipOnFailure != nil {
		existing.Spec.SkipOnFailure = *req.SkipOnFailure
	}
	if req.Suspend != nil {
		existing.Spec.Suspend = req.Suspend
	}
	if req.MaxRetainedJobs != nil {
		existing.Spec.MaxRetainedJobs = req.MaxRetainedJobs
	}
	if req.StartingDeadlineSeconds != nil {
		existing.Spec.StartingDeadlineSeconds = req.StartingDeadlineSeconds
	}
	if req.Description != nil {
		existing.Spec.JobTemplate.Spec.Description = req.Description
	}
	if req.Access != nil {
		existing.Spec.JobTemplate.Spec.Access = normalizeAccessSpec(req.Access)
	}

	spec := existing.Spec
	if err := updateSpec(r.Context(), k8sClient, &existing, func() { existing.Spec = spec }); err != nil {
		writeK8sError(w, "Failed to update CronJob", err)
		return
	}

	writeResourceOutput(w, r, http.StatusOK, &existing, cronJobToResponse(&existing))
}

// Patch changes the fields of the CronJob spec that the request names.
func (h *CronJobHandler) Patch(w http.ResponseWriter, r *http.Request) {
	cronJob, ok := patchSpecValidated[kubeadpv1alpha1.CronJob](w, r, h.getClient(r), "CronJob", validateCronJobProject)
	if !ok {
		return
	}
	writeResourceOutput(w, r, http.StatusOK, cronJob, cronJobToResponse(cronJob))
}

// validateCronJobProject validates the projected project and repository of a
// CronJob's job template against its referenced Agent, like a create would.
func validateCronJobProject(w http.ResponseWriter, r *http.Request, c client.Client, cronJob *kubeadpv1alpha1.CronJob) bool {
	ts := cronJob.Spec.JobTemplate.Spec
	if ts.AgentRef == nil || (ts.Project == "" && ts.Repository == "") {
		return true
	}
	var agent kubeadpv1alpha1.Agent
	if err := c.Get(r.Context(), client.ObjectKey{Namespace: cronJob.Namespace, Name: ts.AgentRef.Name}, &agent); err != nil && !apierrors.IsNotFound(err) {
		writeK8sError(w, "Failed to get agent", err)
		return false
	}
	return resolveRequestedProject(r.Context(), c, w, &agent, cronJob.Namespace, ts.Project, ts.Repository)
}

// Delete deletes a CronJob
func (h *CronJobHandler) Delete(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := h.getClient(r)

	var cronJob kubeadpv1alpha1.CronJob
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &cronJob); err != nil {
		writeK8sError(w, "Failed to get CronJob", err)
		return
	}

	if err := k8sClient.Delete(r.Context(), &cronJob); err != nil {
		writeK8sError(w, "Failed to delete CronJob", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// Suspend pauses the CronJob scheduling
func (h *CronJobHandler) Suspend(w http.ResponseWriter, r *http.Request) {
	h.setSuspendState(w, r, true)
}

// Resume resumes the CronJob scheduling
func (h *CronJobHandler) Resume(w http.ResponseWriter, r *http.Request) {
	h.setSuspendState(w, r, false)
}

func (h *CronJobHandler) setSuspendState(w http.ResponseWriter, r *http.Request, suspend bool) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := h.getClient(r)

	var cronJob kubeadpv1alpha1.CronJob
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &cronJob); err != nil {
		writeK8sError(w, "Failed to get CronJob", err)
		return
	}

	if err := updateField(r.Context(), k8sClient, &cronJob, func() { cronJob.Spec.Suspend = &suspend }); err != nil {
		writeK8sError(w, "Failed to update CronJob", err)
		return
	}

	writeJSON(w, http.StatusOK, cronJobToResponse(&cronJob))
}

// Trigger manually triggers a CronJob to create a Job immediately. The
// trigger annotation is always set (the controller consumes it and records
// the outcome as a status condition), but the response reports whether a Job
// will actually be created: 200 when it will, 409 when the trigger is skipped
// (suspended, retained limit, or concurrencyPolicy Forbid with an active Job).
func (h *CronJobHandler) Trigger(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := h.getClient(r)

	var cronJob kubeadpv1alpha1.CronJob
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: name}, &cronJob); err != nil {
		writeK8sError(w, "Failed to get CronJob", err)
		return
	}

	reason, message, err := controller.TriggerPrecheck(r.Context(), k8sClient, &cronJob)
	if err != nil {
		writeK8sError(w, "Failed to trigger CronJob", err)
		return
	}

	orig := cronJob.DeepCopy()
	if cronJob.Annotations == nil {
		cronJob.Annotations = make(map[string]string)
	}
	cronJob.Annotations[kubeadpv1alpha1.CronJobTriggerAnnotation] = "true"

	if err := k8sClient.Patch(r.Context(), &cronJob, client.MergeFrom(orig)); err != nil {
		writeK8sError(w, "Failed to trigger CronJob", err)
		return
	}

	if reason != "" {
		writeError(w, http.StatusConflict, "CronJob trigger skipped", message)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"message": fmt.Sprintf("CronJob %q triggered", name),
	})
}

// History returns the list of child Jobs created by this CronJob
func (h *CronJobHandler) History(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")
	k8sClient := h.getClient(r)

	filterOpts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}

	var jobList kubeadpv1alpha1.JobList
	if err := k8sClient.List(r.Context(), &jobList,
		client.InNamespace(namespace),
		client.MatchingLabels{kubeadpv1alpha1.CronJobLabelKey: name},
	); err != nil {
		writeK8sError(w, "Failed to list child Jobs", err)
		return
	}

	// Sort by creation time descending (newest first)
	items := jobList.Items
	sort.Slice(items, func(i, j int) bool {
		return items[j].CreationTimestamp.Before(&items[i].CreationTimestamp)
	})

	totalCount := len(items)
	start := min(filterOpts.Offset, totalCount)
	end := min(start+filterOpts.Limit, totalCount)
	paginatedItems := items[start:end]

	response := types.JobListResponse{
		Jobs:  make([]types.JobResponse, 0, len(paginatedItems)),
		Total: totalCount,
		Pagination: &types.Pagination{
			Limit:      filterOpts.Limit,
			Offset:     filterOpts.Offset,
			TotalCount: totalCount,
			HasMore:    end < totalCount,
		},
	}

	for _, job := range paginatedItems {
		response.Jobs = append(response.Jobs, jobToResponse(&job))
	}

	writeJSON(w, http.StatusOK, response)
}

// cronJobToResponse converts a CronJob CR to API response format
func cronJobToResponse(ct *kubeadpv1alpha1.CronJob) types.CronJobResponse {
	resp := types.CronJobResponse{
		Name:              ct.Name,
		Namespace:         ct.Namespace,
		Schedule:          ct.Spec.Schedule,
		ConcurrencyPolicy: string(ct.Spec.ConcurrencyPolicy),
		Active:            ct.Status.Active,
		TotalExecutions:   ct.Status.TotalExecutions,
		CreatedAt:         ct.CreationTimestamp.Time,
		Labels:            ct.Labels,
		Conditions:        conditionsToResponse(ct.Status.Conditions),
		ResourceVersion:   ct.ResourceVersion,
		Generation:        ct.Generation,
	}
	resp.Spec = &ct.Spec

	if ct.Spec.TimeZone != nil {
		resp.TimeZone = *ct.Spec.TimeZone
	}
	if ct.Spec.Suspend != nil {
		resp.Suspend = *ct.Spec.Suspend
	}
	if ct.Spec.MaxRetainedJobs != nil {
		resp.MaxRetainedJobs = *ct.Spec.MaxRetainedJobs
	}
	if ct.Spec.StartingDeadlineSeconds != nil {
		resp.StartingDeadlineSeconds = ct.Spec.StartingDeadlineSeconds
	}

	if ct.Status.LastScheduleTime != nil {
		t := ct.Status.LastScheduleTime.Time
		resp.LastScheduleTime = &t
	}
	if ct.Status.LastSuccessfulTime != nil {
		t := ct.Status.LastSuccessfulTime.Time
		resp.LastSuccessfulTime = &t
	}
	if ct.Status.NextScheduleTime != nil {
		t := ct.Status.NextScheduleTime.Time
		resp.NextScheduleTime = &t
	}

	// Job template info
	resp.JobTemplate = types.CronJobTemplateInfo{}
	if ct.Spec.JobTemplate.Spec.Description != nil {
		resp.JobTemplate.Description = *ct.Spec.JobTemplate.Spec.Description
	}
	if ct.Spec.JobTemplate.Spec.AgentRef != nil {
		resp.JobTemplate.AgentRef = &types.AgentReference{Name: ct.Spec.JobTemplate.Spec.AgentRef.Name}
	}
	resp.JobTemplate.Project = ct.Spec.JobTemplate.Spec.Project
	resp.JobTemplate.Repository = ct.Spec.JobTemplate.Spec.Repository
	resp.JobTemplate.Access = ct.Spec.JobTemplate.Spec.Access
	resp.JobTemplate.Spec = &ct.Spec.JobTemplate.Spec

	return resp
}
