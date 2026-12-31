// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"

	"github.com/cjblackout/kubeadp/internal/logging"
)

var sessionLog = ctrl.Log.WithName("job-session")

// JobSessionHandler handles proxying session-related requests from a Job
// to the corresponding Agent's kubeadp-agent worker (the Job session ID is the job ID).
// This enables the kubeadp UI to display conversation history without
// requiring direct access to the Agent's worker API.
type JobSessionHandler struct {
	defaultClient client.Client
	clusterDomain string
}

// NewJobSessionHandler creates a new JobSessionHandler.
func NewJobSessionHandler(c client.Client, clusterDomain string) *JobSessionHandler {
	return &JobSessionHandler{defaultClient: c, clusterDomain: clusterDomain}
}

// resolveJobSessionURL looks up a Job, finds its session info and Agent server URL,
// and returns the base session URL on the Agent's OpenCode server.
// This skips the suspended check because session data is read-only and should be
// accessible even when the Agent is in standby.
func (h *JobSessionHandler) resolveJobSessionURL(ctx context.Context, namespace, jobName string) (string, string, string, error) {
	k8sClient := clientFromContext(ctx, h.defaultClient)

	// Get the Job
	var job kubeadpv1alpha1.Job
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err != nil {
		return "", "", "", fmt.Errorf("job not found: %w", err)
	}

	// The Job's worker job is its session: status.jobId (older Jobs recorded it in status.session.id).
	sessionID := job.Status.JobID
	if sessionID == "" && job.Status.Session != nil {
		sessionID = job.Status.Session.ID
	}
	if sessionID == "" {
		return "", "", "", fmt.Errorf("job %q has no worker job yet", jobName)
	}

	// Get the Agent's server URL directly from Agent status.
	// We intentionally skip the suspended check because session data is
	// immutable/read-only — users should be able to view conversation history
	// even when the Agent is suspended or in standby.
	agentName := ""
	if job.Spec.AgentRef != nil {
		agentName = job.Spec.AgentRef.Name
	} else if job.Status.AgentRef != nil {
		agentName = job.Status.AgentRef.Name
	}
	if agentName == "" {
		return "", "", "", fmt.Errorf("job %q has no agent reference", jobName)
	}
	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: agentName}, &agent); err != nil {
		return "", "", "", fmt.Errorf("agent not found: %w", err)
	}

	if agent.Status.URL == "" {
		return "", "", "", fmt.Errorf("agent %q has no server URL in status", agentName)
	}

	if err := validateServerURL(agent.Status.URL, h.clusterDomain); err != nil {
		return "", "", "", fmt.Errorf("agent %q has invalid server URL: %w", agentName, err)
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

	return agent.Status.URL, sessionID, token, nil
}

// GetSession proxies GET /api/v1/jobs/:id (the job record: status, timing) of the
// Agent's kubeadp-agent worker. The Job session ID is the job ID.
// Route: GET /api/v1/namespaces/{namespace}/jobs/{name}/session
func (h *JobSessionHandler) GetSession(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	ctx := r.Context()
	serverURL, sessionID, token, err := h.resolveJobSessionURL(ctx, namespace, jobName)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "resolve the session of the job:"+namespace+"/"+jobName,
			"resolve the session", err, logging.Object("Job", namespace, jobName), logging.Action("gave-up"))
		writeResolveError(w, err)
		return
	}

	client, err := kubeadp.New(serverURL, token)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "build the worker client of the job session:"+sessionID,
			"create the worker client", err, logging.Object("Job", namespace, jobName), logging.Action("gave-up"))
		writeError(w, http.StatusBadGateway, "Worker client initialization failed", err.Error())
		return
	}
	wjob, err := client.Get(ctx, sessionID)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "read the job session from the worker:"+sessionID,
			"read the session from the worker", err, logging.Object("Job", namespace, jobName), logging.Action("gave-up"))
		writeWorkerError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, wjob)
}

// GetSessionMessages proxies GET /api/v1/jobs/:id/log (the job log as text) of the
// Agent's kubeadp-agent worker. The Job session ID is the job ID.
// Route: GET /api/v1/namespaces/{namespace}/jobs/{name}/session/messages
func (h *JobSessionHandler) GetSessionMessages(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	jobName := chi.URLParam(r, "name")

	ctx := r.Context()
	serverURL, sessionID, token, err := h.resolveJobSessionURL(ctx, namespace, jobName)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "resolve the session of the job:"+namespace+"/"+jobName,
			"resolve the session", err, logging.Object("Job", namespace, jobName), logging.Action("gave-up"))
		writeResolveError(w, err)
		return
	}

	client, err := kubeadp.New(serverURL, token)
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
	chunk, nextOffset, hasMore, err := client.LogPortion(ctx, sessionID, offset, kubeadp.DefaultLogLimit)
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
		chunk, nextOffset, hasMore, err = client.LogPortion(ctx, sessionID, offset, kubeadp.DefaultLogLimit)
		if err != nil {
			logging.RequestFail(r, logging.LevelError, "read the job log from the worker:"+sessionID,
				"read the job log from the worker", err, logging.Object("Job", namespace, jobName), logging.Action("gave-up"))
			return
		}
	}
}
