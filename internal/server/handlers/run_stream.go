// Copyright Contributors to the kubeadp project

package handlers

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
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
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// rawJobWorker resolves the worker client and job ID behind a Job for a read/stream
// endpoint, answering 4xx/5xx on failure.
func (h *JobActionHandler) rawJobWorker(w http.ResponseWriter, r *http.Request) (*kubeadp.Client, string, bool) {
	c, _, jobID, err := h.resolveJobWorker(r.Context(), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		writeResolveError(w, err)
		return nil, "", false
	}
	return c, jobID, true
}

// diffServeLimit is the largest diff the operator serves over the REST API.
// A larger diff is not a failure of the job or the worker; the 413 answer
// names the limit and the way to see the changes (kubeadp-cli, file list).
const diffServeLimit = 16 << 20 // 16 MiB

// Diff handles GET .../jobs/{name}/diff
func (h *JobActionHandler) Diff(w http.ResponseWriter, r *http.Request) {
	stat := r.URL.Query().Get("stat") == "true"

	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}

	diffStr, err := c.DiffLimited(r.Context(), jobID, stat, diffServeLimit)
	if err != nil {
		var tooLarge *kubeadp.DiffTooLargeError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "DiffTooLarge",
				fmt.Sprintf("the diff of this job is larger than the %d MiB limit served by the operator; inspect the changes in the job's file list, or read the full patch on the Agent with kubeadp-cli job diff <job-id>", diffServeLimit>>20))
			return
		}
		writeWorkerError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(diffStr))
}

// Files handles GET .../jobs/{name}/files
func (h *JobActionHandler) Files(w http.ResponseWriter, r *http.Request) {
	serveFiles(w, r, func(ctx context.Context, path string, depth *uint32) ([]kubeadp.FileEntry, error) {
		c, _, jobID, err := h.resolveJobWorker(ctx, chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		if err != nil {
			return nil, resolveError{err}
		}
		return c.Files(ctx, jobID, path, depth)
	})
}

// Cat handles GET .../jobs/{name}/cat
func (h *JobActionHandler) Cat(w http.ResponseWriter, r *http.Request) {
	serveFile(w, r, func(ctx context.Context, path, lines string, maxBytes *uint64) (string, error) {
		c, _, jobID, err := h.resolveJobWorker(ctx, chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		if err != nil {
			return "", resolveError{err}
		}
		return c.Cat(ctx, jobID, path, lines, maxBytes)
	})
}

// Report handles GET .../jobs/{name}/report: the final response of the engine
// in full (status.worker.result is cut), plus the job's terminal state and
// the recorded cause of a non-done outcome (status/error/reason) so the
// client can say why the job failed.
func (h *JobActionHandler) Report(w http.ResponseWriter, r *http.Request) {
	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}
	result, err := c.Result(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	body := map[string]string{"report": result.Response, "status": result.Status}
	if result.Error != "" {
		body["error"] = result.Error
	}
	if result.Reason != "" {
		body["reason"] = result.Reason
	}
	writeJSON(w, http.StatusOK, body)
}

// Log handles GET .../jobs/{name}/job-log. With format=json it returns the
// typed entries of the engine session instead of the raw text. An optional
// `limit` bounds the returned portion (bytes, cut at a full line); the response
// carries `has_more`.
func (h *JobActionHandler) Log(w http.ResponseWriter, r *http.Request) {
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

	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}

	if r.URL.Query().Get("format") == "json" {
		entries, nextOffset, hasMore, err := c.TranscriptPortion(r.Context(), jobID, offset, limit)
		if err != nil {
			writeWorkerError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries, "next_offset": nextOffset, "has_more": hasMore})
		return
	}

	content, nextOffset, hasMore, err := c.LogPortion(r.Context(), jobID, offset, limit)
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
	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}

	eventChan, err := c.Events(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	flusher, ok2 := w.(http.Flusher)
	if !ok2 {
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
	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}
	items, err := c.Todo(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// Permissions handles GET .../jobs/{name}/permissions
func (h *JobActionHandler) Permissions(w http.ResponseWriter, r *http.Request) {
	c, jobID, ok := h.rawJobWorker(w, r)
	if !ok {
		return
	}
	perms, err := c.Permissions(r.Context(), jobID)
	if err != nil {
		writeWorkerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, perms)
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
