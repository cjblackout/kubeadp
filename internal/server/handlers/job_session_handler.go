// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// JobSessionHandler handles proxying session-related requests from a Job
// to the corresponding Agent's kubeadp-agent worker (the Job session ID is the job ID).
type JobSessionHandler struct {
	proxy *WorkerProxy
}

// NewJobSessionHandler creates a new JobSessionHandler.
func NewJobSessionHandler(c client.Client, clusterDomain string) *JobSessionHandler {
	return &JobSessionHandler{proxy: NewWorkerProxy(c, clusterDomain)}
}

func (h *JobSessionHandler) resolveJobSessionURL(ctx context.Context, namespace, jobName string) (string, string, string, error) {
	target, token, jobID, err := h.proxy.resolveJob(ctx, namespace, jobName)
	if err != nil {
		return "", "", "", err
	}
	return target.String(), jobID, token, nil
}

// GetSession proxies GET /api/v1/jobs/:id (the job record: status, timing) of the
// Agent's kubeadp-agent worker. The Job session ID is the job ID.
// Route: GET /api/v1/namespaces/{namespace}/jobs/{name}/session
func (h *JobSessionHandler) GetSession(w http.ResponseWriter, r *http.Request) {
	h.proxy.streamJob(w, r, func(jobID string) string { return "/api/v1/jobs/" + jobID }, streamOptions{
		Normalize2xxTo200: true,
		LogObjectKind:     "Job",
	})
}

// GetSessionMessages proxies GET /api/v1/jobs/:id/log (the job log as text) of the
// Agent's kubeadp-agent worker. The Job session ID is the job ID.
// Route: GET /api/v1/namespaces/{namespace}/jobs/{name}/session/messages
func (h *JobSessionHandler) GetSessionMessages(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")
	ctx := r.Context()

	target, token, sessionID, err := h.proxy.resolveJob(ctx, namespace, jobName)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "resolve the session of the job:"+namespace+"/"+jobName,
			"resolve the session", err, logging.Object("Job", namespace, jobName), logging.Action("gave-up"))
		writeResolveError(w, err)
		return
	}

	adpClient, err := kubeadp.New(target.String(), token)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "build the worker client of the job session:"+sessionID,
			"create the worker client", err, logging.Object("Job", namespace, jobName), logging.Action("gave-up"))
		writeError(w, http.StatusBadGateway, "Worker client initialization failed", err.Error())
		return
	}

	// Do the first read before writing the status so a worker error (for
	// example a missing session) is relayed as its proper status, not a 200
	// with the error text in the body.
	offset := uint64(0)
	chunk, nextOffset, hasMore, err := adpClient.LogPortion(ctx, sessionID, offset, kubeadp.DefaultLogLimit)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "read the job log from the worker:"+sessionID,
			"read the job log from the worker", err, logging.Object("Job", namespace, jobName), logging.Action("gave-up"))
		writeWorkerError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)

	// Read the log in byte portions (default 256 KiB) so a very long log never
	// needs to be buffered whole in memory. Each read resumes at the returned
	// offset until the worker reports no more.
	for {
		if chunk != "" {
			if _, werr := w.Write([]byte(chunk)); werr != nil {
				return
			}
		}
		if !hasMore || nextOffset <= offset {
			return
		}
		offset = nextOffset
		chunk, nextOffset, hasMore, err = adpClient.LogPortion(ctx, sessionID, offset, kubeadp.DefaultLogLimit)
		if err != nil {
			logging.RequestFail(r, logging.LevelError, "read the job log from the worker:"+sessionID,
				"read the job log from the worker", err, logging.Object("Job", namespace, jobName), logging.Action("gave-up"))
			return
		}
	}
}
