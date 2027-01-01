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
