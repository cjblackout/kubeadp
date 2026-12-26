// Copyright Contributors to the kubeadp project

package handlers

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/oidc"
)

var actionLog = ctrl.Log.WithName("job-actions")

// JobActionHandler handles proxying actions from Jobs to the corresponding Agent's worker.
type JobActionHandler struct {
	defaultClient    client.Client
	defaultClientset kubernetes.Interface
	clusterDomain    string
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
func (h *JobActionHandler) resolveJobWorker(ctx context.Context, namespace, jobName string) (*kubeadp.Client, *kubeadpv1alpha1.Job, string, error) {
	// The caller's (impersonated) client is used for everything it may legitimately
	// read; the worker token Secrets are only read with the server's own identity.
	k8sClient := clientFromContext(ctx, h.defaultClient)
	return resolveJobWorkerClient(ctx, k8sClient, h.defaultClient, h.clusterDomain, namespace, jobName)
}

// resolveJobWorkerClient looks up a Job, resolves its Agent, creates an internal/kubeadp client
// against the Agent's worker, and returns the client along with the worker job ID.
// The Job and Agent are read with k8sClient (usually the impersonated caller client); the
// worker token Secret is read with secretClient (the server's own identity), so read-only
// callers do not need access to Secrets.
func resolveJobWorkerClient(ctx context.Context, k8sClient client.Client, secretClient client.Client, clusterDomain, namespace, jobName string) (*kubeadp.Client, *kubeadpv1alpha1.Job, string, error) {
	var job kubeadpv1alpha1.Job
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
		return nil, nil, "", fmt.Errorf("job %q: %w", jobName, errJobNotRun)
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

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: agentName}, &agent); err != nil {
		return nil, nil, "", fmt.Errorf("agent %q not found: %w", agentName, err)
	}

	if agent.Status.URL == "" {
		return nil, nil, "", fmt.Errorf("agent %q has no server URL in status", agentName)
	}

	if err := validateServerURL(agent.Status.URL, clusterDomain); err != nil {
		return nil, nil, "", fmt.Errorf("agent %q has invalid server URL: %w", agentName, err)
	}

	var token string
	var secret corev1.Secret
	// The worker token is read with the server's own identity: the caller was already authorized for this
	// route, and read-only roles must not need access to Secrets.
	if err := secretClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: controller.KubeadpSecretNameFor(&agent)}, &secret); err == nil {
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

// callerIdentity returns the authenticated Kubernetes user of the request.
// Request headers are never trusted for it.
func callerIdentity(r *http.Request) string {
	if u := authmiddleware.GetUserInfo(r.Context()); u != nil && u.Username != "" {
		return u.Username
	}
	return "anonymous"
}

// requireJobCommitAccess checks whether the current user may commit changes
// to a job, i.e. update on the jobs/commit subresource (kubeadp.io). Export
// with a commit message commits the job's uncommitted changes upstream, so
// that path needs the same permission as an explicit commit.
//
// Like requireSessionTerminalAccess, the handlers package cannot import the
// server package (import cycle), so this mirrors server.CheckSubjectAccessReview
// for this single check.
func requireJobCommitAccess(w http.ResponseWriter, r *http.Request, clientset kubernetes.Interface, namespace string) bool {
	userInfo := authmiddleware.GetUserInfo(r.Context())
	if userInfo == nil {
		// Auth disabled or anonymous allowed.
		return true
	}
	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			UID:    userInfo.UID,
			Groups: userInfo.Groups,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace:   namespace,
				Verb:        "update",
				Group:       "kubeadp.io",
				Resource:    "jobs",
				Subresource: "commit",
			},
		},
	}
	res, err := clientset.AuthorizationV1().SubjectAccessReviews().Create(r.Context(), sar, metav1.CreateOptions{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Authorization check failed", err.Error())
		return false
	}
	if !res.Status.Allowed {
		writeError(w, http.StatusForbidden, "Forbidden",
			fmt.Sprintf("missing permission update on jobs/commit (kubeadp.io) in namespace %s", namespace))
		return false
	}
	return true
}

// requireCommitCSRF protects the commit-on-export write against cross-site
// requests from a browser. The session cookie is SameSite=Lax and the export
// endpoint is a GET, so the auth middleware's CSRF gate (which only guards
// unsafe methods) does not block a cross-site link that would otherwise make
// this endpoint commit a job's uncommitted changes with an attacker-chosen
// message. Callers that present an Authorization header (bearer/service-account
// tokens) are not browser-driven and never carry the session cookie, so they
// are exempt. Every other caller of a message-bearing export must send the same
// custom header the auth middleware requires for state changes; the dashboard
// already sends it on every API request.
func requireCommitCSRF(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "" {
		return true
	}
	if r.Header.Get(oidc.RefreshHeader) != "" {
		return true
	}
	writeError(w, http.StatusForbidden, "Forbidden",
		fmt.Sprintf("missing %s header when exporting a job with a commit message", oidc.RefreshHeader))
	return false
}

func (h *JobActionHandler) appendActionRequest(w http.ResponseWriter, r *http.Request, namespace, jobName string, req kubeadpv1alpha1.JobActionRequest, statusResp string) {
	id, ok := h.appendActionRequestID(w, r, namespace, jobName, req)
	if !ok {
		return
	}
	h.respondWithActionResult(w, r, namespace, jobName, id, statusResp)
}

// appendActionRequest appends a JobActionRequest to the job's spec with the
// server's own client (the route was already authorized per capability by the
// authz middleware, so the caller does not also need update on jobs) and
// returns its ID. It writes a NotFound/UpdateError response and returns ok
// false when the append fails.
func (h *JobActionHandler) appendActionRequestID(w http.ResponseWriter, r *http.Request, namespace, jobName string, req kubeadpv1alpha1.JobActionRequest) (string, bool) {
	k8sClient := h.defaultClient
	if req.ID == "" {
		req.ID = fmt.Sprintf("%s-%d", req.Type, time.Now().UnixNano())
	}
	if req.By == "" {
		req.By = callerIdentity(r)
	}
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var job kubeadpv1alpha1.Job
		if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err != nil {
			return err
		}
		job.Spec.ActionRequests = append(job.Spec.ActionRequests, req)
		return k8sClient.Update(r.Context(), &job)
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "NotFound", fmt.Sprintf("job not found: %v", err))
			return "", false
		}
		writeError(w, http.StatusInternalServerError, "UpdateError", fmt.Sprintf("failed to append actionRequest: %v", err))
		return "", false
	}
	return req.ID, true
}

// pendingCommitActionRequestID returns the ID of a commit action request the controller has not
// executed yet, or "". Export uses it to wait for an in-flight commit instead of recording a second
// one: once the first commit runs, the worktree is clean, and committing it again would fail and
// abort the download.
func (h *JobActionHandler) pendingCommitActionRequestID(ctx context.Context, namespace, jobName string) string {
	var job kubeadpv1alpha1.Job
	if err := h.defaultClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err != nil {
		return ""
	}
	done := make(map[string]bool, len(job.Status.Actions))
	for _, a := range job.Status.Actions {
		done[a.ID] = true
	}
	for _, req := range job.Spec.ActionRequests {
		if req.Type == "commit" && !done[req.ID] {
			return req.ID
		}
	}
	return ""
}

// actionResultWait is how long an action request waits for the controller to execute it, so that the
// answer carries the real outcome (a refused retry is an error, not "retried"). Zero answers at once.
var actionResultWait = 4 * time.Second

// exportResultWait is the longer wait an export with a commit message gives the controller to run the
// commit it recorded. It is separate from actionResultWait because an export must hand back a file,
// so it waits for the real outcome and answers an error rather than a queued status. Zero answers at
// once.
var exportResultWait = 30 * time.Second

// respondWithActionResult answers 200 with the controller's result, 409 with the worker's error when the
// action failed, and 202 when the controller has not recorded a result within actionResultWait.
func (h *JobActionHandler) respondWithActionResult(w http.ResponseWriter, r *http.Request, namespace, jobName, id, statusResp string) {
	outcome := h.waitForActionResult(r, namespace, jobName, id, actionResultWait)
	switch {
	case !outcome.executed:
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "queued", "actionId": id})
	case outcome.statusCode != http.StatusOK:
		writeError(w, outcome.statusCode, "ActionFailed", outcome.errorText)
	default:
		writeJSON(w, http.StatusOK, map[string]string{"status": statusResp, "actionId": id})
	}
}

// actionOutcome is the result of waiting for the controller to execute an action request: whether it
// was executed at all (executed false means it is still queued, so nothing may be reported as done),
// the HTTP status it maps to (200 on success, a 4xx on a recorded error), and the error text.
type actionOutcome struct {
	executed   bool
	statusCode int
	errorText  string
}

// actionErrorStatus maps a recorded action error to the HTTP status the action
// fails with. The worker's API error text carries a machine-readable code and a
// status, but some semantic conditions (such as an already-completed retry) read
// as a different status, so the mapping is intentionally word based for those.
func actionErrorStatus(errText string) int {
	status := http.StatusConflict
	errLower := strings.ToLower(errText)
	if strings.Contains(errLower, "not found") || strings.Contains(errLower, "status 404") {
		status = http.StatusNotFound
	} else if strings.Contains(errLower, "status 409") || strings.Contains(errLower, "already") || strings.Contains(errLower, "conflict") {
		status = http.StatusConflict
	} else if strings.Contains(errLower, "invalid") || strings.Contains(errLower, "validation") || strings.Contains(errLower, "bad request") || strings.Contains(errLower, "status 400") {
		status = http.StatusBadRequest
	}
	return status
}

// waitForActionResult polls status.actions until the action request's result is recorded, the request
// context is cancelled, or wait elapses (still queued). Zero wait answers executed at once.
func (h *JobActionHandler) waitForActionResult(r *http.Request, namespace, jobName, id string, wait time.Duration) actionOutcome {
	if wait <= 0 {
		return actionOutcome{executed: true, statusCode: http.StatusOK}
	}
	deadline := time.Now().Add(wait)
	for {
		var job kubeadpv1alpha1.Job
		if err := h.defaultClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err == nil {
			for _, a := range job.Status.Actions {
				if a.ID != id {
					continue
				}
				if a.Error == "" {
					return actionOutcome{executed: true, statusCode: http.StatusOK}
				}
				return actionOutcome{executed: true, statusCode: actionErrorStatus(a.Error), errorText: a.Error}
			}
		}
		if !time.Now().Before(deadline) {
			break
		}
		select {
		case <-r.Context().Done():
			return actionOutcome{}
		case <-time.After(200 * time.Millisecond):
		}
	}
	// Not executed yet (the controller is busy or the worker slow): the result appears in status.actions.
	return actionOutcome{}
}

const maxActionBodyBytes = 1 << 20

// decodeOptionalJSON decodes an optional JSON request body with a 1 MiB size limit.
// Empty bodies (io.EOF) are allowed; malformed or oversized bodies write 400 and return false.
// So does a field the route does not have: it would be dropped without a word otherwise.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxActionBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil && err != io.EOF {
		writeError(w, http.StatusBadRequest, "BadRequest", fmt.Sprintf("invalid JSON body: %v", err))
		return false
	}
	return true
}

// Retry handles POST .../jobs/{name}/retry
func (h *JobActionHandler) Retry(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Prompt         string `json:"prompt"`
		Model          string `json:"model"`
		Hindsight      string `json:"hindsight"`
		HindsightQuery string `json:"hindsight_query"`
		TurnSync       *bool  `json:"hindsight_turn_sync"`
		Compact        *bool  `json:"compact"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
		Type:              "retry",
		Prompt:            req.Prompt,
		Model:             req.Model,
		Hindsight:         req.Hindsight,
		HindsightQuery:    req.HindsightQuery,
		HindsightTurnSync: req.TurnSync,
		Compact:           req.Compact,
	}, "retried")
}

// Kill handles POST .../jobs/{name}/kill
func (h *JobActionHandler) Kill(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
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
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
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
	if !decodeOptionalJSON(w, r, &req) {
		return
	}
	if len(req.Files) == 0 {
		writeError(w, http.StatusBadRequest, "BadRequest", "files is required: the untracked files to delete")
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
		Type: "discard", Files: req.Files,
	}, "discarded")
}

// Clean handles POST .../jobs/{name}/clean
func (h *JobActionHandler) Clean(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Force    bool `json:"force"`
		PurgeLog bool `json:"purge_log"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
		Type: "clean", Force: req.Force, PurgeLog: req.PurgeLog,
	}, "cleaned")
}

// Review handles POST .../jobs/{name}/review
func (h *JobActionHandler) Review(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		ReviewerModel string `json:"reviewer_model"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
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
	if !decodeOptionalJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, "BadRequest", "text is required")
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
		Type: "message", Prompt: req.Text,
	}, "sent")
}

// Interrupt handles POST .../jobs/{name}/interrupt
func (h *JobActionHandler) Interrupt(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{Type: "interrupt"}, "interrupted")
}

// Pause handles POST .../jobs/{name}/pause
func (h *JobActionHandler) Pause(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Paused *bool `json:"paused"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	// The route is named pause: only an explicit false resumes.
	typ, resp := "pause", "paused"
	if req.Paused != nil && !*req.Paused {
		typ, resp = "resume", "resumed"
	}
	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{Type: typ}, resp)
}

// Compact handles POST .../jobs/{name}/compact
func (h *JobActionHandler) Compact(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{Type: "compact"}, "compacted")
}

// Fork handles POST .../jobs/{name}/fork. The controller creates the new Job; an
// empty prompt or model keeps the one of this Job.
func (h *JobActionHandler) Fork(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Prompt string `json:"prompt"`
		Model  string `json:"model"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
		Type: "fork", Prompt: req.Prompt, Model: req.Model,
	}, "fork requested")
}

// Revert handles POST .../jobs/{name}/revert
func (h *JobActionHandler) Revert(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Commit string `json:"commit"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
		Type: "revert", Commit: req.Commit,
	}, "reverted")
}

// Resume handles POST .../jobs/{name}/resume
func (h *JobActionHandler) Resume(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	var req struct {
		Prompt string `json:"prompt"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{Type: "resume", Prompt: req.Prompt}, "resumed")
}

// Unrevert handles POST .../jobs/{name}/unrevert
func (h *JobActionHandler) Unrevert(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	h.appendActionRequest(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{Type: "unrevert"}, "unreverted")
}

// QuotaOverride handles POST .../jobs/{name}/quota-override. A Job held by a
// quota check (label kubeadp.io/quota-warning) will not start on its own until
// it is re-applied; this route annotates the Job so the controller lets it
// start anyway in Warn mode (in Strict mode the annotation has no effect and
// the Job is refused). The annotation is written with the server's own client
// after the caller has been authorized for the jobs/quota-override subresource.
func (h *JobActionHandler) QuotaOverride(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	k8sClient := h.defaultClient
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var job kubeadpv1alpha1.Job
		if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err != nil {
			return err
		}
		if job.Annotations == nil {
			job.Annotations = make(map[string]string)
		}
		job.Annotations["kubeadp.io/quota-override"] = "true"
		return k8sClient.Update(r.Context(), &job)
	})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "NotFound", fmt.Sprintf("job not found: %v", err))
			return
		}
		writeError(w, http.StatusInternalServerError, "UpdateError", fmt.Sprintf("failed to override quota hold: %v", err))
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"overridden": true})
}

// QuotaOverrideRight handles GET .../jobs/{name}/quota-override/right. It
// reports whether the caller may start a quota-held Job anyway, i.e. whether
// the caller has the right the POST quota-override route and the annotation
// require (update on the jobs/quota-override subresource). The dashboard uses
// it to show or hide the "Start anyway" choice. The answer depends only on
// the caller's permissions in the namespace, so reading the Job is not
// required.
func (h *JobActionHandler) QuotaOverrideRight(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")

	userInfo := authmiddleware.GetUserInfo(r.Context())
	if userInfo == nil {
		// Auth disabled or anonymous allowed.
		writeJSON(w, http.StatusOK, map[string]bool{"allowed": true})
		return
	}
	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			UID:    userInfo.UID,
			Groups: userInfo.Groups,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace:   namespace,
				Verb:        "update",
				Group:       "kubeadp.io",
				Resource:    "jobs",
				Subresource: "quota-override",
			},
		},
	}
	res, err := h.defaultClientset.AuthorizationV1().SubjectAccessReviews().Create(r.Context(), sar, metav1.CreateOptions{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Authorization check failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"allowed": res.Status.Allowed})
}

// Export handles GET .../jobs/{name}/export. The default (and format=tar)
// export asks the worker for a tar stream and gzips it, served as
// "<jobName>-<jobID>.tar.gz" with Content-Type application/gzip; format=patch
// streams the worker's git patch through unchanged as "<jobName>-<jobID>.patch"
// with Content-Type text/x-patch; any other format value is rejected with 400.
// A non-empty `message` query parameter commits the job's uncommitted changes
// with that message before exporting, in both formats; because that is a write
// to the job's worktree, it requires the same permission as an explicit commit
// (update on jobs/commit). The commit is recorded as a JobActionRequest and
// executed by the controller -- not in the worker mid-export -- so the finished
// job's status.worker.commit and status.actions are mirrored exactly like an
// explicit commit. The operator waits (up to ~30s) for that recorded outcome
// before exporting the now-clean worktree; a commit request that is already
// pending is waited on instead of recording a second one, and if the controller
// has not executed the commit in time the operator answers 503 with Retry-After
// instead of a success status, because a download endpoint must never return
// anything but the archive.
func (h *JobActionHandler) Export(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	format := r.URL.Query().Get("format")
	if format == "" {
		format = "tar"
	}
	if format != "tar" && format != "patch" {
		writeError(w, http.StatusBadRequest, "invalid_export_format",
			fmt.Sprintf("unsupported export format %q: supported formats are \"tar\" and \"patch\"", format))
		return
	}

	message := r.URL.Query().Get("message")
	exportMessage := message
	if strings.TrimSpace(message) != "" {
		// Committing is a write that a cross-site request must not be able to
		// trigger; without an Authorization header the browser session cookie
		// backs the identity, so the CSRF header is required too.
		if !requireCommitCSRF(w, r) {
			return
		}
		// Always run SubjectAccessReview with the server's own clientset, never the
		// caller's impersonated clientset (non-admin users cannot create SARs).
		if !requireJobCommitAccess(w, r, h.defaultClientset, namespace) {
			return
		}
		// The commit must be executed by the controller (not in the worker, mid-
		// export) so the finished job's status.worker.commit and status.actions are
		// mirrored, exactly like an explicit commit. If a commit request is still
		// pending, wait for that one instead of appending a second: the worktree
		// will be clean once it runs, and committing again would fail and abort
		// the download.
		id := h.pendingCommitActionRequestID(r.Context(), namespace, jobName)
		if id == "" {
			var ok bool
			id, ok = h.appendActionRequestID(w, r, namespace, jobName, kubeadpv1alpha1.JobActionRequest{
				Type:   "commit",
				Prompt: message,
			})
			if !ok {
				return
			}
		}
		outcome := h.waitForActionResult(r, namespace, jobName, id, exportResultWait)
		if !outcome.executed {
			// The controller has not run the commit within the export wait, so the
			// worktree is still uncommitted and there is no archive to serve. A
			// download endpoint must not answer a success status without the file,
			// so answer 503 and tell the client to retry once the commit lands.
			w.Header().Set("Retry-After", strconv.Itoa(int(exportResultWait/time.Second)))
			writeError(w, http.StatusServiceUnavailable, "commit_queued",
				"The commit is queued and has not been executed yet; the work is not exported until it is. Try again shortly.")
			return
		}
		if outcome.statusCode != http.StatusOK {
			writeError(w, outcome.statusCode, "ActionFailed", outcome.errorText)
			return
		}
		// The controller committed the worktree; export the clean tree.
		exportMessage = ""
	}

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeResolveError(w, err)
		return
	}

	reader, err := adpClient.Export(r.Context(), jobID, format, exportMessage)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	defer reader.Close()

	if format == "patch" {
		w.Header().Set("Content-Type", "text/x-patch; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s-%s.patch\"", jobName, jobID))
		_, _ = io.Copy(w, reader)
		return
	}

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s-%s.tar.gz\"", jobName, jobID))
	gz := gzip.NewWriter(w)
	_, _ = io.Copy(gz, reader)
	_ = gz.Close()
}

// Diff handles GET .../jobs/{name}/diff
func (h *JobActionHandler) Diff(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	stat := r.URL.Query().Get("stat") == "true"

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeResolveError(w, err)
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
		d, err := strconv.ParseUint(dStr, 10, 32)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid depth parameter", "depth must be a non-negative integer")
			return
		}
		d32 := uint32(d)
		depth = &d32
	}

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeResolveError(w, err)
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
		mb, err := strconv.ParseUint(mbStr, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid max_bytes parameter", "max_bytes must be a non-negative integer")
			return
		}
		maxBytes = &mb
	}

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeResolveError(w, err)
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

// Report handles GET .../jobs/{name}/report: the final response of the engine
// in full (status.worker.result is cut).
func (h *JobActionHandler) Report(w http.ResponseWriter, r *http.Request) {
	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		writeResolveError(w, err)
		return
	}
	result, err := adpClient.Result(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"report": result.Response})
}

// Log handles GET .../jobs/{name}/job-log. With format=json it returns the
// typed entries of the engine session instead of the raw text. An optional
// `limit` bounds the returned portion (bytes, cut at a full line); the response
// carries `has_more`.
func (h *JobActionHandler) Log(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	offset := uint64(0)
	if offStr := r.URL.Query().Get("offset"); offStr != "" {
		off, err := strconv.ParseUint(offStr, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "Invalid offset parameter", "offset must be a non-negative integer")
			return
		}
		offset = off
	}
	limit := uint64(kubeadp.DefaultLogLimit)
	if limStr := r.URL.Query().Get("limit"); limStr != "" {
		lim, err := strconv.ParseUint(limStr, 10, 64)
		if err != nil || lim == 0 {
			writeError(w, http.StatusBadRequest, "Invalid limit parameter", "limit must be a positive integer of bytes")
			return
		}
		limit = lim
	}

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeResolveError(w, err)
		return
	}

	if r.URL.Query().Get("format") == "json" {
		entries, nextOffset, hasMore, err := adpClient.TranscriptPortion(r.Context(), jobID, offset, limit)
		if err != nil {
			writeWorkerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "next_offset": nextOffset, "has_more": hasMore})
		return
	}

	content, nextOffset, hasMore, err := adpClient.LogPortion(r.Context(), jobID, offset, limit)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"log":         content,
		"next_offset": nextOffset,
		"has_more":    hasMore,
	})
}

// Events handles GET .../jobs/{name}/events (SSE)
func (h *JobActionHandler) Events(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	adpClient, _, jobID, err := h.resolveJobWorker(r.Context(), namespace, jobName)
	if err != nil {
		writeResolveError(w, err)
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
		writeResolveError(w, err)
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
		writeResolveError(w, err)
		return
	}

	perms, err := adpClient.Permissions(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, perms)
}
