// Copyright Contributors to the kubeadp project

package handlers

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

type CronJobHandler struct {
	ObjectHandler[kubeadpv1alpha1.CronJob, *kubeadpv1alpha1.CronJob, types.CronJobResponse]
}

type cronJobKind struct {
	handler *CronJobHandler
}

func (cronJobKind) KindName() string        { return "CronJob" }
func (cronJobKind) FilterAndPaginate() bool { return true }
func (cronJobKind) UseResourceOutput() bool { return true }
func (cronJobKind) ErrorTexts() ErrorTexts {
	return ErrorTexts{List: "Failed to list CronJobs"}
}

func (cronJobKind) NewList() (client.ObjectList, func() []kubeadpv1alpha1.CronJob) {
	l := &kubeadpv1alpha1.CronJobList{}
	return l, func() []kubeadpv1alpha1.CronJob { return l.Items }
}

func (cronJobKind) ToResp(ct *kubeadpv1alpha1.CronJob, _ bool) types.CronJobResponse {
	return cronJobToResponse(ct)
}

func (cronJobKind) WrapList(items []types.CronJobResponse, total int, p *types.Pagination) any {
	return types.CronJobListResponse{CronJobs: items, Total: total, Pagination: p}
}

func (cronJobKind) ValidateUpdate(w http.ResponseWriter, r *http.Request, c client.Client, cj *kubeadpv1alpha1.CronJob) bool {
	return validateCronJobProject(w, r, c, cj)
}

func (cronJobKind) SetSuspend(ct *kubeadpv1alpha1.CronJob, s bool) { ct.Spec.Suspend = &s }

func (k cronJobKind) DecodeUpdate(w http.ResponseWriter, r *http.Request, existing *kubeadpv1alpha1.CronJob) (func(), bool) {
	return k.handler.decodeUpdate(w, r, existing)
}

func NewCronJobHandler(c client.Client) *CronJobHandler {
	h := &CronJobHandler{}
	h.ObjectHandler = newObjectHandler(c, cronJobKind{handler: h})
	return h
}

func (h *CronJobHandler) Create(w http.ResponseWriter, r *http.Request) {
	ns, _, _ := h.key(r)
	k8s := h.getClient(r.Context())
	var req types.CreateCronJobRequest
	if !decodeJSON(w, r, &req, "Invalid request body") {
		return
	}
	if req.Schedule == "" {
		writeError(w, http.StatusBadRequest, "Schedule is required", "")
		return
	}
	if _, err := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow).Parse(req.Schedule); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid cron schedule", err.Error())
		return
	}
	if req.ConcurrencyPolicy != "" && req.ConcurrencyPolicy != "Allow" && req.ConcurrencyPolicy != "Forbid" && req.ConcurrencyPolicy != "Replace" {
		writeError(w, http.StatusBadRequest, "Invalid concurrencyPolicy", "must be one of: Allow, Forbid, Replace")
		return
	}
	if req.AgentRef == nil {
		writeError(w, http.StatusBadRequest, "Invalid request", "agentRef is required: a job runs on an Agent")
		return
	}
	var agent kubeadpv1alpha1.Agent
	if err := k8s.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: req.AgentRef.Name}, &agent); err != nil && !apierrors.IsNotFound(err) {
		writeK8sError(w, "Failed to get agent", err)
		return
	}
	if !resolveRequestedProject(r.Context(), k8s, w, &agent, ns, req.Project, req.Repository) || !requireModel(w, req.Model) {
		return
	}
	cj := &kubeadpv1alpha1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: req.Name},
		Spec: kubeadpv1alpha1.CronJobSpec{
			Schedule:                req.Schedule,
			ConcurrencyPolicy:       kubeadpv1alpha1.ConcurrencyPolicy(req.ConcurrencyPolicy),
			SkipOnFailure:           req.SkipOnFailure,
			StartingDeadlineSeconds: req.StartingDeadlineSeconds,
			MaxRetainedJobs:         req.MaxRetainedJobs,
			JobTemplate: kubeadpv1alpha1.JobTemplateSpec{Spec: kubeadpv1alpha1.JobSpec{
				DisplayName:  req.DisplayName,
				AgentRef:     &kubeadpv1alpha1.AgentReference{Name: req.AgentRef.Name},
				Access:       normalizeAccessSpec(req.Access),
				Contexts:     req.Contexts,
				Grants:       req.Grants,
				Skills:       req.Skills,
				MCPServers:   req.MCPServers,
				Credentials:  req.Credentials,
				Instructions: req.Instructions,
			}},
		},
	}
	if cj.Name == "" && req.DisplayName != "" {
		name, err := computeResourceName(req.DisplayName, req.AgentRef.Name)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid displayName", err.Error())
			return
		}
		cj.Name = name
	} else if cj.Name == "" {
		cj.GenerateName = "cronjob-"
	}
	if req.TimeZone != "" {
		cj.Spec.TimeZone = &req.TimeZone
	}
	if req.Suspend {
		cj.Spec.Suspend = &req.Suspend
	}
	js := &cj.Spec.JobTemplate.Spec
	if req.Description != "" {
		js.Description = &req.Description
	}
	if err := applyJobOptions(js, req.JobStartOptions); err != nil {
		writeError(w, http.StatusBadRequest, "Invalid job options", err.Error())
		return
	}
	if req.Timeout != "" {
		d, err := time.ParseDuration(req.Timeout)
		if err != nil || d <= 0 {
			writeError(w, http.StatusBadRequest, "Invalid timeout format", "expected a positive Go duration (e.g. 30m, 1h, 2h30m)")
			return
		}
		js.Timeout = &metav1.Duration{Duration: d}
	}
	if len(req.JobTemplateAnnotations) > 0 {
		cj.Spec.JobTemplate.Metadata.Annotations = req.JobTemplateAnnotations
	}
	if err := k8s.Create(r.Context(), cj); err != nil {
		writeK8sError(w, "Failed to create CronJob", err)
		return
	}
	writeJSON(w, http.StatusCreated, cronJobToResponse(cj))
}

func (h *CronJobHandler) decodeUpdate(w http.ResponseWriter, r *http.Request, existing *kubeadpv1alpha1.CronJob) (func(), bool) {
	k8s := h.getClient(r.Context())
	if strings.Contains(r.Header.Get("Content-Type"), "yaml") {
		var submitted kubeadpv1alpha1.CronJob
		if !decodeBody(w, r, &submitted, false) {
			return nil, false
		}
		if submitted.Generation > 0 && submitted.Generation != existing.Generation {
			writeError(w, http.StatusConflict, "Conflict", "This cron job was modified by another user. Reload the page and repeat the change.")
			return nil, false
		}
		existing.Spec = submitted.Spec
		if !validateCronJobProject(w, r, k8s, existing) {
			return nil, false
		}
		return func() { existing.Spec = submitted.Spec }, true
	}
	var req types.UpdateCronJobRequest
	if !decodeJSON(w, r, &req, "Invalid request body") {
		return nil, false
	}
	if req.Generation != nil && *req.Generation > 0 && *req.Generation != existing.Generation {
		writeError(w, http.StatusConflict, "Conflict", "This cron job was modified by another user. Reload the page and repeat the change.")
		return nil, false
	}
	return func() {
		s := &existing.Spec
		if req.Schedule != "" {
			s.Schedule = req.Schedule
		}
		if req.ConcurrencyPolicy != "" {
			s.ConcurrencyPolicy = kubeadpv1alpha1.ConcurrencyPolicy(req.ConcurrencyPolicy)
		}
		setIf(&s.TimeZone, req.TimeZone)
		setVal(&s.SkipOnFailure, req.SkipOnFailure)
		setIf(&s.Suspend, req.Suspend)
		setIf(&s.MaxRetainedJobs, req.MaxRetainedJobs)
		setIf(&s.StartingDeadlineSeconds, req.StartingDeadlineSeconds)
		setIf(&s.JobTemplate.Spec.Description, req.Description)
		if req.Access != nil {
			s.JobTemplate.Spec.Access = normalizeAccessSpec(req.Access)
		}
	}, true
}

func validateCronJobProject(w http.ResponseWriter, r *http.Request, c client.Client, cj *kubeadpv1alpha1.CronJob) bool {
	ts := cj.Spec.JobTemplate.Spec
	if ts.AgentRef == nil || (ts.Project == "" && ts.Repository == "") {
		return true
	}
	var agent kubeadpv1alpha1.Agent
	if err := c.Get(r.Context(), client.ObjectKey{Namespace: cj.Namespace, Name: ts.AgentRef.Name}, &agent); err != nil && !apierrors.IsNotFound(err) {
		writeK8sError(w, "Failed to get agent", err)
		return false
	}
	return resolveRequestedProject(r.Context(), c, w, &agent, cj.Namespace, ts.Project, ts.Repository)
}

func (h *CronJobHandler) Trigger(w http.ResponseWriter, r *http.Request) {
	_, name, key := h.key(r)
	k8s := h.getClient(r.Context())
	cj, ok := h.get(w, r, k8s, key, "get")
	if !ok {
		return
	}
	reason, message, err := controller.TriggerPrecheck(r.Context(), k8s, cj)
	if err != nil {
		writeK8sError(w, "Failed to trigger CronJob", err)
		return
	}
	orig := cj.DeepCopy()
	if cj.Annotations == nil {
		cj.Annotations = map[string]string{}
	}
	cj.Annotations[kubeadpv1alpha1.CronJobTriggerAnnotation] = "true"
	if err := k8s.Patch(r.Context(), cj, client.MergeFrom(orig)); err != nil {
		writeK8sError(w, "Failed to trigger CronJob", err)
		return
	}
	if reason != "" {
		writeError(w, http.StatusConflict, "CronJob trigger skipped", message)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": fmt.Sprintf("CronJob %q triggered", name)})
}

func (h *CronJobHandler) History(w http.ResponseWriter, r *http.Request) {
	ns, name, _ := h.key(r)
	opts, err := ParseFilterOptions(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Invalid filter parameters", err.Error())
		return
	}
	var list kubeadpv1alpha1.JobList
	if err := h.getClient(r.Context()).List(r.Context(), &list, client.InNamespace(ns), client.MatchingLabels{kubeadpv1alpha1.CronJobLabelKey: name}); err != nil {
		writeK8sError(w, "Failed to list child Jobs", err)
		return
	}
	sort.Slice(list.Items, func(i, j int) bool {
		return list.Items[j].CreationTimestamp.Before(&list.Items[i].CreationTimestamp)
	})
	pageItems, total, page := paginateSlice(list.Items, opts)
	jobs := make([]types.JobResponse, 0, len(pageItems))
	for _, job := range pageItems {
		jobs = append(jobs, jobToResponse(&job))
	}
	writeJSON(w, http.StatusOK, types.JobListResponse{Jobs: jobs, Total: total, Pagination: page})
}

func cronJobToResponse(ct *kubeadpv1alpha1.CronJob) types.CronJobResponse {
	resp := types.CronJobResponse{
		Name:                    ct.Name,
		Namespace:               ct.Namespace,
		Schedule:                ct.Spec.Schedule,
		ConcurrencyPolicy:       string(ct.Spec.ConcurrencyPolicy),
		Active:                  ct.Status.Active,
		TotalExecutions:         ct.Status.TotalExecutions,
		CreatedAt:               ct.CreationTimestamp.Time,
		Labels:                  ct.Labels,
		Conditions:              conditionsToResponse(ct.Status.Conditions),
		ResourceVersion:         ct.ResourceVersion,
		Generation:              ct.Generation,
		Spec:                    &ct.Spec,
		StartingDeadlineSeconds: ct.Spec.StartingDeadlineSeconds,
		JobTemplate: types.CronJobTemplateInfo{
			Project:    ct.Spec.JobTemplate.Spec.Project,
			Repository: ct.Spec.JobTemplate.Spec.Repository,
			Access:     ct.Spec.JobTemplate.Spec.Access,
			Spec:       &ct.Spec.JobTemplate.Spec,
		},
	}
	if ct.Spec.TimeZone != nil {
		resp.TimeZone = *ct.Spec.TimeZone
	}
	if ct.Spec.Suspend != nil {
		resp.Suspend = *ct.Spec.Suspend
	}
	if ct.Spec.MaxRetainedJobs != nil {
		resp.MaxRetainedJobs = *ct.Spec.MaxRetainedJobs
	}
	resp.LastScheduleTime = metaTime(ct.Status.LastScheduleTime)
	resp.LastSuccessfulTime = metaTime(ct.Status.LastSuccessfulTime)
	resp.NextScheduleTime = metaTime(ct.Status.NextScheduleTime)
	if ct.Spec.JobTemplate.Spec.Description != nil {
		resp.JobTemplate.Description = *ct.Spec.JobTemplate.Spec.Description
	}
	if ct.Spec.JobTemplate.Spec.AgentRef != nil {
		resp.JobTemplate.AgentRef = &types.AgentReference{Name: ct.Spec.JobTemplate.Spec.AgentRef.Name}
	}
	return resp
}
