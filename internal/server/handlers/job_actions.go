// Copyright Contributors to the KubeOpenCode project

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
	"github.com/kubeopencode/kubeopencode/internal/controller"
	"github.com/kubeopencode/kubeopencode/internal/kubeadp"
	authmiddleware "github.com/kubeopencode/kubeopencode/internal/server/middleware"
)

var actionLog = ctrl.Log.WithName("job-actions")

// JobActionHandler handles proxying actions from Jobs to the corresponding Agent's worker.
type JobActionHandler struct {
	defaultClient    client.Client
	defaultClientset kubernetes.Interface
	clusterDomain    string
	recorder         record.EventRecorder
}

// NewJobActionHandler creates a new JobActionHandler.
func NewJobActionHandler(c client.Client, cs kubernetes.Interface, clusterDomain string) *JobActionHandler {
	return &JobActionHandler{
		defaultClient:    c,
		defaultClientset: cs,
		clusterDomain:    clusterDomain,
	}
}

// resolveJobWorker looks up a Job, resolves its Agent, creates an internal/kubeadp client,
// and returns the client along with the worker job ID.
func (h *JobActionHandler) resolveJobWorker(ctx context.Context, namespace, jobName string) (*kubeadp.Client, *kubeopenv1alpha1.Job, string, error) {
	k8sClient := clientFromContext(ctx, h.defaultClient)

	var job kubeopenv1alpha1.Job
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err != nil {
		return nil, nil, "", fmt.Errorf("job not found: %w", err)
	}

	jobID := ""
	if job.Status.JobID != "" {
		jobID = job.Status.JobID
	} else if job.Status.Session != nil && job.Status.Session.ID != "" {
		jobID = job.Status.Session.ID
	}
	if jobID == "" {
		return nil, nil, "", fmt.Errorf("job %q has no running or completed worker job", jobName)
	}

	agentName := ""
	if job.Spec.AgentRef != nil {
		agentName = job.Spec.AgentRef.Name
	} else if job.Status.AgentRef != nil {
		agentName = job.Status.AgentRef.Name
	}
	if agentName == "" {
		return nil, nil, "", fmt.Errorf("job %q has no agent reference", jobName)
	}

	var agent kubeopenv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: agentName}, &agent); err != nil {
		return nil, nil, "", fmt.Errorf("agent %q not found: %w", agentName, err)
	}

	if agent.Status.URL == "" {
		return nil, nil, "", fmt.Errorf("agent %q has no server URL in status", agentName)
	}

	if err := validateServerURL(agent.Status.URL, h.clusterDomain); err != nil {
		return nil, nil, "", fmt.Errorf("agent %q has invalid server URL: %w", agentName, err)
	}

	var token string
	var secret corev1.Secret
	// The worker token is read with the server's own identity: the caller was already authorized for this
	// route, and read-only roles must not need access to Secrets.
	if err := h.defaultClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: controller.KubeadpSecretNameFor(&agent)}, &secret); err == nil {
		if tok, ok := secret.Data[controller.KubeadpAPITokenKey]; ok {
			token = strings.TrimSpace(string(tok))
		}
	}

	adpClient, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		return nil, nil, "", fmt.Errorf("failed to create worker client: %w", err)
	}

	return adpClient, &job, jobID, nil
}

func (h *JobActionHandler) recordAction(ctx context.Context, job *kubeopenv1alpha1.Job, action string, message string) {
	k8sClient := clientFromContext(ctx, h.defaultClient)
	clientset := clientsetFromContext(ctx, h.defaultClientset)

	now := metav1.Now()
	// Update lastAction in job status if possible
	if job.Status.Worker == nil {
		job.Status.Worker = &kubeopenv1alpha1.WorkerJobStatus{}
	}
	job.Status.Worker.LastAction = &kubeopenv1alpha1.JobAction{
		Type:   action,
		Time:   now,
		Result: message,
	}
	_ = k8sClient.Status().Update(ctx, job)

	// Also record Kubernetes Event
	if clientset != nil {
		event := &corev1.Event{
			ObjectMeta: metav1.ObjectMeta{
				GenerateName: job.Name + "-",
				Namespace:    job.Namespace,
			},
			InvolvedObject: corev1.ObjectReference{
				Kind:       "Job",
				Namespace:  job.Namespace,
				Name:       job.Name,
				UID:        job.UID,
				APIVersion: "kubeopencode.io/v1alpha1",
			},
			Reason:         "JobAction" + strings.Title(action),
			Message:        message,
			Type:           corev1.EventTypeNormal,
			FirstTimestamp: now,
			LastTimestamp:  now,
			Count:          1,
		}
		_, _ = clientset.CoreV1().Events(job.Namespace).Create(ctx, event, metav1.CreateOptions{})
	}
}

// callerIdentity returns the authenticated Kubernetes user of the request.
// Request headers are never trusted for it.
func callerIdentity(r *http.Request) string {
	if u := authmiddleware.GetUserInfo(r.Context()); u != nil && u.Username != "" {
		return u.Username
	}
	return "anonymous"
}

func (h *JobActionHandler) appendActionRequest(w http.ResponseWriter, r *http.Request, namespace, jobName string, req kubeopenv1alpha1.JobActionRequest, statusResp string) {
	// The route was authorized per capability (jobs/<action>) by the authz
	// middleware; the append itself is done with the server's own client so that
	// a caller holding only that capability does not also need update on jobs.
	// The caller's identity is recorded in the request.
	k8sClient := h.defaultClient
	var job kubeopenv1alpha1.Job
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err != nil {
		writeError(w, http.StatusNotFound, "NotFound", fmt.Sprintf("job not found: %v", err))
		return
	}
	if req.ID == "" {
		req.ID = fmt.Sprintf("%s-%d", req.Type, time.Now().UnixNano())
	}
	if req.By == "" {
		req.By = callerIdentity(r)
	}
	job.Spec.ActionRequests = append(job.Spec.ActionRequests, req)
	if err := k8sClient.Update(r.Context(), &job); err != nil {
		writeError(w, http.StatusInternalServerError, "UpdateError", fmt.Sprintf("failed to append actionRequest: %v", err))
		return
	}
	h.respondWithActionResult(w, r, namespace, jobName, req.ID, statusResp)
}

// actionResultWait is how long an action request waits for the controller to execute it, so that the
// answer carries the real outcome (a refused retry is an error, not "retried"). Zero answers at once.
var actionResultWait = 4 * time.Second

// respondWithActionResult answers 200 with the controller's result, 409 with the worker's error when the
// action failed, and 202 when the controller has not recorded a result within actionResultWait.
func (h *JobActionHandler) respondWithActionResult(w http.ResponseWriter, r *http.Request, namespace, jobName, id, statusResp string) {
	if actionResultWait <= 0 {
		writeJSON(w, http.StatusOK, map[string]string{"status": statusResp, "actionId": id})
		return
	}
	deadline := time.Now().Add(actionResultWait)
	for {
		var job kubeopenv1alpha1.Job
		if err := h.defaultClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err == nil {
			for _, a := range job.Status.Actions {
				if a.ID != id {
					continue
				}
				if a.Error != "" {
					status := http.StatusConflict
					errLower := strings.ToLower(a.Error)
					if strings.Contains(errLower, "not found") || strings.Contains(errLower, "status 404") {
						status = http.StatusNotFound
					} else if strings.Contains(errLower, "status 409") || strings.Contains(errLower, "already") || strings.Contains(errLower, "conflict") {
						status = http.StatusConflict
					} else if strings.Contains(errLower, "invalid") || strings.Contains(errLower, "validation") || strings.Contains(errLower, "bad request") || strings.Contains(errLower, "status 400") {
						status = http.StatusBadRequest
					}
					writeError(w, status, "ActionFailed", a.Error)
					return
				}
				writeJSON(w, http.StatusOK, map[string]string{"status": statusResp, "actionId": id})
				return
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-r.Context().Done():
			writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued", "actionId": id})
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	// Not executed yet (the controller is busy or the worker slow): the result appears in status.actions.
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued", "actionId": id})
}

// Retry handles POST .../jobs/{name}/retry
func (h *JobActionHandler) Retry(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Prompt string `json:"prompt"`
		Model  string `json:"model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{
		Type:   "retry",
		Prompt: req.Prompt,
		Model:  req.Model,
	}, "retried")
}

// Kill handles POST .../jobs/{name}/kill
func (h *JobActionHandler) Kill(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{
		Type: "kill",
	}, "killed")
}

// Commit handles POST .../jobs/{name}/commit
func (h *JobActionHandler) Commit(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Message string   `json:"message"`
		Only    []string `json:"only"`
		Exclude []string `json:"exclude"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{
		Type: "commit", Prompt: req.Message, Only: req.Only, Exclude: req.Exclude,
	}, "committed")
}

// Discard handles POST .../jobs/{name}/discard
func (h *JobActionHandler) Discard(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Files []string `json:"files"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if len(req.Files) == 0 {
		writeError(w, http.StatusBadRequest, "BadRequest", "files is required: the untracked files to delete")
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{
		Type: "discard", Files: req.Files,
	}, "discarded")
}

// Clean handles POST .../jobs/{name}/clean
func (h *JobActionHandler) Clean(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{Type: "clean"}, "cleaned")
}

// Review handles POST .../jobs/{name}/review
func (h *JobActionHandler) Review(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		ReviewerModel string `json:"reviewer_model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{
		Type: "review", Model: req.ReviewerModel,
	}, "reviewed")
}

// Message handles POST .../jobs/{name}/message
func (h *JobActionHandler) Message(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Text string `json:"text"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, "BadRequest", "text is required")
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{
		Type: "message", Prompt: req.Text,
	}, "sent")
}

// Interrupt handles POST .../jobs/{name}/interrupt
func (h *JobActionHandler) Interrupt(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{Type: "interrupt"}, "interrupted")
}

// Pause handles POST .../jobs/{name}/pause
func (h *JobActionHandler) Pause(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Paused bool `json:"paused"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	typ, resp := "resume", "resumed"
	if req.Paused {
		typ, resp = "pause", "paused"
	}
	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{Type: typ}, resp)
}

// Compact handles POST .../jobs/{name}/compact
func (h *JobActionHandler) Compact(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{Type: "compact"}, "compacted")
}

// Fork handles POST .../jobs/{name}/fork. The fork is executed by the controller,
// which also creates the Job bound to the new worker job.
func (h *JobActionHandler) Fork(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{Type: "fork"}, "fork requested")
}

// Revert handles POST .../jobs/{name}/revert
func (h *JobActionHandler) Revert(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Commit string `json:"commit"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{
		Type: "revert", Prompt: req.Commit,
	}, "reverted")
}

// Resume handles POST .../jobs/{name}/resume
func (h *JobActionHandler) Resume(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Prompt string `json:"prompt"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{Type: "resume", Prompt: req.Prompt}, "resumed")
}

// Unrevert handles POST .../jobs/{name}/unrevert
func (h *JobActionHandler) Unrevert(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeopenv1alpha1.JobActionRequest{Type: "unrevert"}, "unreverted")
}

// Export handles GET .../jobs/{name}/export
func (h *JobActionHandler) Export(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ResolveError", err.Error())
		return
	}

	reader, err := adpClient.Export(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	defer reader.Close()

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s-%s.tar.gz\"", jobName, jobID))
	_, _ = io.Copy(w, reader)
}

// Diff handles GET .../jobs/{name}/diff
func (h *JobActionHandler) Diff(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	stat := r.URL.Query().Get("stat") == "true"

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ResolveError", err.Error())
		return
	}

	diffStr, err := adpClient.Diff(r.Context(), jobID, stat)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(diffStr))
}

// Files handles GET .../jobs/{name}/files
func (h *JobActionHandler) Files(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	pathFilter := r.URL.Query().Get("path")
	var depth *uint32
	if dStr := r.URL.Query().Get("depth"); dStr != "" {
		if d, err := strconv.ParseUint(dStr, 10, 32); err == nil {
			d32 := uint32(d)
			depth = &d32
		}
	}

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ResolveError", err.Error())
		return
	}

	fileList, err := adpClient.Files(r.Context(), jobID, pathFilter, depth)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	if fileList == nil {
		fileList = []kubeadp.FileEntry{}
	}
	writeJSON(w, http.StatusOK, fileList)
}

// Cat handles GET .../jobs/{name}/cat
func (h *JobActionHandler) Cat(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	filePath := r.URL.Query().Get("path")
	lines := r.URL.Query().Get("lines")
	var maxBytes *uint64
	if mbStr := r.URL.Query().Get("max_bytes"); mbStr != "" {
		if mb, err := strconv.ParseUint(mbStr, 10, 64); err == nil {
			maxBytes = &mb
		}
	}

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ResolveError", err.Error())
		return
	}

	content, err := adpClient.Cat(r.Context(), jobID, filePath, lines, maxBytes)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(content))
}

// Log handles GET .../jobs/{name}/job-log
func (h *JobActionHandler) Log(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	offset := uint64(0)
	if offStr := r.URL.Query().Get("offset"); offStr != "" {
		if off, err := strconv.ParseUint(offStr, 10, 64); err == nil {
			offset = off
		}
	}

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ResolveError", err.Error())
		return
	}

	content, nextOffset, err := adpClient.Log(r.Context(), jobID, offset)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"log":         content,
		"next_offset": nextOffset,
	})
}

// Events handles GET .../jobs/{name}/events (SSE)
func (h *JobActionHandler) Events(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ResolveError", err.Error())
		return
	}

	eventChan, err := adpClient.Events(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "StreamingUnsupported", "Streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-eventChan:
			if !open {
				return
			}
			data, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Kind, string(data))
			flusher.Flush()
		}
	}
}

// Todo handles GET .../jobs/{name}/todo
func (h *JobActionHandler) Todo(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ResolveError", err.Error())
		return
	}

	items, err := adpClient.Todo(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, items)
}

// Permissions handles GET .../jobs/{name}/permissions
func (h *JobActionHandler) Permissions(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ResolveError", err.Error())
		return
	}

	perms, err := adpClient.Permissions(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, perms)
}
