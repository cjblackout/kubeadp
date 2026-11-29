// Copyright Contributors to the KubeOpenCode project

package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
	"github.com/kubeopencode/kubeopencode/internal/controller"
	"github.com/kubeopencode/kubeopencode/internal/kubeadp"
)

var sessionLog = ctrl.Log.WithName("job-session")

// sessionProxyTimeout is the timeout for proxying session requests to the Agent's OpenCode server.
const sessionProxyTimeout = 30 * time.Second

// JobSessionHandler handles proxying session-related requests from a Job
// to the corresponding Agent's kubeadp-agent worker (the Job session ID is the job ID).
// This enables the KubeOpenCode UI to display conversation history without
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
	var job kubeopenv1alpha1.Job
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
	var agent kubeopenv1alpha1.Agent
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
	if err := h.defaultClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: controller.KubeadpSecretName(agentName)}, &secret); err == nil {
		if tok, ok := secret.Data[controller.KubeadpAPITokenKey]; ok {
			token = string(tok)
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
		sessionLog.Error(err, "Failed to resolve session", "namespace", namespace, "job", jobName)
		writeError(w, http.StatusBadGateway, "Cannot resolve job session", err.Error())
		return
	}

	client, err := kubeadp.New(serverURL, token)
	if err != nil {
		sessionLog.Error(err, "Failed to create worker client", "jobID", sessionID)
		writeError(w, http.StatusBadGateway, "Worker client initialization failed", err.Error())
		return
	}
	wjob, err := client.Get(ctx, sessionID)
	if err != nil {
		sessionLog.Error(err, "Failed to get job from worker", "jobID", sessionID)
		writeError(w, http.StatusBadGateway, "Worker error getting job", err.Error())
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
		sessionLog.Error(err, "Failed to resolve session", "namespace", namespace, "job", jobName)
		writeError(w, http.StatusBadGateway, "Cannot resolve job session", err.Error())
		return
	}

	client, err := kubeadp.New(serverURL, token)
	if err != nil {
		sessionLog.Error(err, "Failed to create worker client", "jobID", sessionID)
		writeError(w, http.StatusBadGateway, "Worker client initialization failed", err.Error())
		return
	}
	logText, _, err := client.Log(ctx, sessionID, 0)
	if err != nil {
		sessionLog.Error(err, "Failed to get job log from worker", "jobID", sessionID)
		writeError(w, http.StatusBadGateway, "Worker error getting job log", err.Error())
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(logText))
}

// proxyToSession creates a reverse proxy to the Agent's OpenCode server
// targeting the given path and query string.
func (h *JobSessionHandler) proxyToSession(w http.ResponseWriter, r *http.Request, serverURL, targetPath, queryString, token string) {
	target, err := url.Parse(serverURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Invalid server URL", err.Error())
		return
	}

	// Use a bounded timeout instead of detaching completely from chi's context.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), sessionProxyTimeout)
	defer cancel()

	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.URL.Path = targetPath
			req.URL.RawQuery = queryString
			req.Host = target.Host
			// Never forward the caller's credentials; authenticate to the worker instead.
			setUpstreamAuth(req.Header, token)
		},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			sessionLog.Error(err, "Session proxy error", "path", targetPath)
			writeError(w, http.StatusBadGateway, "Session proxy error", err.Error())
		},
	}

	sessionLog.V(1).Info("Proxying session request", "serverURL", serverURL, "path", targetPath)
	proxy.ServeHTTP(w, r.WithContext(ctx))
}
