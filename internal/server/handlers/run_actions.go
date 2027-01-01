// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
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

// actionDef describes one job action: its JobActionRequest type, the status
// string answered on success, and an optional decoder that reads and validates
// the request body and builds the action request. A nil decoder accepts no body.
type actionDef struct {
	typ   string
	resp  string
	build func(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool)
}

// statResp returns the response status string for an action, using the
// definition's default unless the build function overrode it.
func (d actionDef) statResp(over string) string {
	if over != "" {
		return over
	}
	return d.resp
}

// jobActions is the single table of run actions: name -> definition. Every
// action appends a JobActionRequest through appendActionRequest and answers
// with its status string; the handful that read a body get a build closure.
var jobActions = map[string]actionDef{
	"retry":     {typ: "retry", resp: "retried", build: buildRetry},
	"kill":      {typ: "kill", resp: "killed"},
	"commit":    {typ: "commit", resp: "committed", build: buildCommit},
	"discard":   {typ: "discard", resp: "discarded", build: buildDiscard},
	"clean":     {typ: "clean", resp: "cleaned", build: buildClean},
	"review":    {typ: "review", resp: "reviewed", build: buildReview},
	"message":   {typ: "message", resp: "sent", build: buildMessage},
	"interrupt": {typ: "interrupt", resp: "interrupted"},
	"pause":     {typ: "pause", resp: "paused", build: buildPause},
	"compact":   {typ: "compact", resp: "compacted"},
	"fork":      {typ: "fork", resp: "fork requested", build: buildFork},
	"revert":    {typ: "revert", resp: "reverted", build: buildRevert},
	"resume":    {typ: "resume", resp: "resumed", build: buildResume},
	"unrevert":  {typ: "unrevert", resp: "unreverted"},
}

// runAction executes the named job action: decode the body (if any), append the
// action request to the Job, and answer with the controller's result.
func (h *JobActionHandler) runAction(w http.ResponseWriter, r *http.Request, name string) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	def := jobActions[name]
	var req kubeadpv1alpha1.JobActionRequest
	var over string
	if def.build != nil {
		var ok bool
		req, over, ok = def.build(w, r)
		if !ok {
			return
		}
	}
	if req.Type == "" {
		req.Type = def.typ
	}
	h.appendActionRequest(w, r, namespace, jobName, req, def.statResp(over))
}

// Each retry handles POST .../jobs/{name}/<action> by decoding its optional body
// and wrapping it in the corresponding JobActionRequest.

func (h *JobActionHandler) Retry(w http.ResponseWriter, r *http.Request) { h.runAction(w, r, "retry") }
func (h *JobActionHandler) Kill(w http.ResponseWriter, r *http.Request)  { h.runAction(w, r, "kill") }
func (h *JobActionHandler) Commit(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "commit")
}
func (h *JobActionHandler) Discard(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "discard")
}
func (h *JobActionHandler) Clean(w http.ResponseWriter, r *http.Request) { h.runAction(w, r, "clean") }
func (h *JobActionHandler) Review(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "review")
}
func (h *JobActionHandler) Message(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "message")
}
func (h *JobActionHandler) Interrupt(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "interrupt")
}
func (h *JobActionHandler) Pause(w http.ResponseWriter, r *http.Request) { h.runAction(w, r, "pause") }
func (h *JobActionHandler) Compact(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "compact")
}
func (h *JobActionHandler) Fork(w http.ResponseWriter, r *http.Request) { h.runAction(w, r, "fork") }
func (h *JobActionHandler) Revert(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "revert")
}
func (h *JobActionHandler) Resume(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "resume")
}
func (h *JobActionHandler) Unrevert(w http.ResponseWriter, r *http.Request) {
	h.runAction(w, r, "unrevert")
}

func buildRetry(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Prompt         string `json:"prompt"`
		Model          string `json:"model"`
		Hindsight      string `json:"hindsight"`
		HindsightQuery string `json:"hindsight_query"`
		TurnSync       *bool  `json:"hindsight_turn_sync"`
		Compact        *bool  `json:"compact"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{
		Prompt: req.Prompt, Model: req.Model, Hindsight: req.Hindsight,
		HindsightQuery: req.HindsightQuery, HindsightTurnSync: req.TurnSync, Compact: req.Compact,
	}, "", true
}

func buildCommit(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Message string   `json:"message"`
		Only    []string `json:"only"`
		Exclude []string `json:"exclude"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Prompt: req.Message, Only: req.Only, Exclude: req.Exclude}, "", true
}

func buildDiscard(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Files []string `json:"files"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	if len(req.Files) == 0 {
		writeError(w, http.StatusBadRequest, "BadRequest", "files is required: the untracked files to delete")
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Files: req.Files}, "", true
}

func buildClean(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Force    bool `json:"force"`
		PurgeLog bool `json:"purge_log"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Force: req.Force, PurgeLog: req.PurgeLog}, "", true
}

func buildReview(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		ReviewerModel string `json:"reviewer_model"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Model: req.ReviewerModel}, "", true
}

func buildMessage(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Text string `json:"text"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	if strings.TrimSpace(req.Text) == "" {
		writeError(w, http.StatusBadRequest, "BadRequest", "text is required")
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Prompt: req.Text}, "", true
}

func buildPause(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Paused *bool `json:"paused"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	// The route is named pause: only an explicit false resumes.
	var reqType, over string
	if req.Paused != nil && !*req.Paused {
		reqType, over = "resume", "resumed"
	} else {
		reqType = "pause"
	}
	return kubeadpv1alpha1.JobActionRequest{Type: reqType}, over, true
}

func buildFork(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Prompt string `json:"prompt"`
		Model  string `json:"model"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Prompt: req.Prompt, Model: req.Model}, "", true
}

func buildRevert(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Commit string `json:"commit"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Commit: req.Commit}, "", true
}

func buildResume(w http.ResponseWriter, r *http.Request) (kubeadpv1alpha1.JobActionRequest, string, bool) {
	var req struct {
		Prompt string `json:"prompt"`
	}
	if !decodeOptionalJSON(w, r, &req) {
		return kubeadpv1alpha1.JobActionRequest{}, "", false
	}
	return kubeadpv1alpha1.JobActionRequest{Prompt: req.Prompt}, "", true
}
