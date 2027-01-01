// Copyright Contributors to the kubeadp project
//
// Design B (Round 2) — THIN EDGES Go Operator REST Handlers & Stream Proxy
//
// Replaced files (script-counted lines):
//   internal/server/handlers/job_handler.go                 1,183
//   internal/server/handlers/job_actions.go                   995
//   internal/server/handlers/job_session_handler.go           194
//   internal/server/handlers/agent_handler.go                 695
//   internal/server/handlers/agent_worker.go                  777
//   internal/server/handlers/agent_context_handler.go         135
//   internal/server/handlers/agent_terminal_handler.go        351
//   internal/server/handlers/agentsession_handler.go          724
//   internal/server/handlers/agentsession_share_handler.go    172
//   internal/server/handlers/agentsession_terminal_handler.go 262
//   Handlers subtotal:                                      5,488
//   internal/kubeadp/*.go (excl. fake/worker.go 1,231)      2,789
//   Total replaced (excl. fake):                            8,277
//
// Core rule:
//   1. Pass-through worker requests (info, capabilities, models, quota,
//      projects, auth*, gc, init, repair, diff, files, cat, report, log,
//      events, todo, permissions, session/messages, export w/o commitMessage)
//      are STREAMED directly via httputil.ReverseProxy after SAR authz,
//      Agent URL validation, and server-identity Secret lookup. NO decode/encode!
//   2. Kubernetes CR CRUD (Job, Agent, AgentSession) uses ONE generic
//      ObjectHandler[T, L] with small per-kind hooks.
//   3. Where THIN EDGES does NOT hold (must stay explicit):
//      - Job action mutations append ActionRequest to Job.spec.actionRequests
//      - QuotaV2 reads Agent.status.quota; QuotaRefresh merges enforcement
//      - Export with commitMessage requires commit SAR + CSRF + controller wait
//      - WS terminal bridges & share links
//      - Agent.Suspend stays ALLOWED with queued jobs (decided!)

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
)

// ---------------------------------------------------------------------------
// 1. Streaming Reverse Proxy (replaces agent_worker.go + job inspections +
//    job_session_handler.go + most of internal/kubeadp 2,789L)
// ---------------------------------------------------------------------------

type WorkerProxy struct {
	defaultClient client.Client
	clusterDomain string
	transport     http.RoundTripper
}

func NewWorkerProxy(c client.Client, clusterDomain string) *WorkerProxy {
	return &WorkerProxy{defaultClient: c, clusterDomain: clusterDomain, transport: http.DefaultTransport}
}

// resolveAgent fetches Agent as caller, validates Status.URL inside clusterDomain,
// and reads the per-Agent api-token Secret using the server's own identity.
func (p *WorkerProxy) resolveAgent(ctx context.Context, ns, agentName string) (*url.URL, string, *kubeadpv1alpha1.Agent, error) {
	k8s := clientFromContext(ctx, p.defaultClient)
	var agent kubeadpv1alpha1.Agent
	if err := k8s.Get(ctx, client.ObjectKey{Namespace: ns, Name: agentName}, &agent); err != nil {
		return nil, "", nil, err
	}
	if agent.Status.URL == "" {
		return nil, "", nil, fmt.Errorf("agent %q has no server URL in status", agentName)
	}
	if err := validateServerURL(agent.Status.URL, p.clusterDomain); err != nil {
		return nil, "", nil, err
	}
	target, err := url.Parse(agent.Status.URL)
	if err != nil {
		return nil, "", nil, err
	}
	var token string
	var secret corev1.Secret
	if err := p.defaultClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: controller.KubeadpSecretNameFor(&agent)}, &secret); err == nil {
		token = strings.TrimSpace(string(secret.Data[controller.KubeadpAPITokenKey]))
	}
	return target, token, &agent, nil
}

// StreamAgent forwards any worker endpoint verbatim (status codes, Retry-After,
// SSE, binary tar streams, JSON errors) without decoding or re-encoding bodies.
func (p *WorkerProxy) StreamAgent(daemonPath func(*http.Request) string, timeout time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		target, token, _, err := p.resolveAgent(r.Context(), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		if err != nil {
			writeResolveError(w, err)
			return
		}
		p.stream(w, r, target, token, daemonPath(r), timeout)
	}
}

// StreamJob forwards any job inspection endpoint to the job's hosting Agent.
func (p *WorkerProxy) StreamJob(daemonPath func(jobID string, r *http.Request) string, timeout time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		k8s := clientFromContext(r.Context(), p.defaultClient)
		var job kubeadpv1alpha1.Job
		if err := k8s.Get(r.Context(), client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}, &job); err != nil {
			writeK8sError(w, "Failed to get Job", err)
			return
		}
		if job.Status.JobID == "" || job.Spec.AgentRef == nil {
			writeError(w, http.StatusConflict, "JobNotBound", "job has no worker job id yet")
			return
		}
		target, token, _, err := p.resolveAgent(r.Context(), job.Namespace, job.Spec.AgentRef.Name)
		if err != nil {
			writeResolveError(w, err)
			return
		}
		p.stream(w, r, target, token, daemonPath(job.Status.JobID, r), timeout)
	}
}

func (p *WorkerProxy) stream(w http.ResponseWriter, r *http.Request, target *url.URL, token, path string, timeout time.Duration) {
	ctx := r.Context()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	proxy := &httputil.ReverseProxy{
		Transport: p.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.URL.Path = path
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.Out.Host = target.Host
			pr.Out.Header.Del("Cookie")
			if token != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+token)
			}
		},
		FlushInterval: -1, // immediate flush for SSE streams
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, err error) {
			writeError(rw, http.StatusBadGateway, "WorkerUnreachable", err.Error())
		},
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

// WorkerRouteTable replaces 19 functions in agent_worker.go (777L),
// 9 inspection functions in job_actions.go, and job_session_handler.go (194L).
type ProxyRoute struct {
	Method, Pattern string
	Scope           string // "agent" | "job"
	DaemonPath      string // supports {job_id}, {provider}
	Timeout         time.Duration
}

const queryTimeout = 20 * time.Second

var WorkerProxyRoutes = []ProxyRoute{
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/info", "agent", "/api/v1/info", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities", "agent", "/api/v1/capabilities", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/models", "agent", "/api/v1/models", queryTimeout},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/quota", "agent", "/api/v1/quota", queryTimeout},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/projects", "agent", "/api/v1/projects", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs", "agent", "/api/v1/jobs", 0},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair", "agent", "/api/v1/jobs/repair", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status", "agent", "/api/v1/auth/status", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods", "agent", "/api/v1/auth/methods", 0},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start", "agent", "/api/v1/auth", 0},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code", "agent", "/api/v1/auth/code", 0},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel", "agent", "/api/v1/auth/cancel", 0},
	{http.MethodPut, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials", "agent", "/api/v1/auth/credentials", 0},
	{http.MethodDelete, "/api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}", "agent", "/api/v1/auth/credentials/{provider}", 0},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/gc", "agent", "/api/v1/gc", 0},
	{http.MethodPost, "/api/v1/namespaces/{namespace}/agents/{name}/worker/init", "agent", "/api/v1/init", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/diff", "job", "/api/v1/jobs/{job_id}/diff", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/files", "job", "/api/v1/jobs/{job_id}/files", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/cat", "job", "/api/v1/jobs/{job_id}/cat", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/report", "job", "/api/v1/jobs/{job_id}/result", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/job-log", "job", "/api/v1/jobs/{job_id}/log", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/events", "job", "/api/v1/jobs/{job_id}/events", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/todo", "job", "/api/v1/jobs/{job_id}/todo", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/permissions", "job", "/api/v1/jobs/{job_id}/permissions", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/session", "job", "/api/v1/jobs/{job_id}", 0},
	{http.MethodGet, "/api/v1/namespaces/{namespace}/jobs/{name}/session/messages", "job", "/api/v1/jobs/{job_id}/log", 0},
}

// ---------------------------------------------------------------------------
// 2. Generic Job Action Enqueuer (replaces 14 action methods in job_actions.go)
// ---------------------------------------------------------------------------

type ActionSpec struct {
	Kind            kubeadpv1alpha1.JobActionType
	RequireNonEmpty func(raw map[string]any) string // returns error msg if invalid
	WaitForResult   bool
	WaitTimeout     time.Duration
}

var JobActionTable = map[string]ActionSpec{
	"retry":    {Kind: kubeadpv1alpha1.JobActionRetry},
	"kill":     {Kind: kubeadpv1alpha1.JobActionKill},
	"commit":   {Kind: kubeadpv1alpha1.JobActionCommit, WaitForResult: true, WaitTimeout: 30 * time.Second},
	"discard":  {Kind: kubeadpv1alpha1.JobActionDiscard},
	"clean":    {Kind: kubeadpv1alpha1.JobActionClean},
	"review":   {Kind: kubeadpv1alpha1.JobActionReview},
	"message":  {Kind: kubeadpv1alpha1.JobActionMessage, RequireNonEmpty: requireField("text")},
	"interrupt":{Kind: kubeadpv1alpha1.JobActionInterrupt},
	"pause":    {Kind: kubeadpv1alpha1.JobActionPause},
	"resume":   {Kind: kubeadpv1alpha1.JobActionResume},
	"compact":  {Kind: kubeadpv1alpha1.JobActionCompact},
	"fork":     {Kind: kubeadpv1alpha1.JobActionFork, WaitForResult: true, WaitTimeout: 30 * time.Second},
	"revert":   {Kind: kubeadpv1alpha1.JobActionRevert},
	"unrevert": {Kind: kubeadpv1alpha1.JobActionUnrevert},
}

func requireField(k string) func(map[string]any) string {
	return func(m map[string]any) string {
		if v, _ := m[k].(string); strings.TrimSpace(v) == "" {
			return k + " is required"
		}
		return ""
	}
}

func (p *WorkerProxy) EnqueueJobAction(actionName string) http.HandlerFunc {
	spec := JobActionTable[actionName]
	return func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if r.ContentLength > 0 {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				writeError(w, http.StatusBadRequest, "InvalidJSON", err.Error())
				return
			}
		}
		if spec.RequireNonEmpty != nil {
			if msg := spec.RequireNonEmpty(body); msg != "" {
				writeError(w, http.StatusBadRequest, "InvalidRequest", msg)
				return
			}
		}
		ns, name := chi.URLParam(r, "namespace"), chi.URLParam(r, "name")
		k8s := clientFromContext(r.Context(), p.defaultClient)
		var job kubeadpv1alpha1.Job
		if err := k8s.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &job); err != nil {
			writeK8sError(w, "Failed to get Job", err)
			return
		}
		// Append ActionRequest using server's own client after caller SAR passed.
		reqID, err := appendJobActionRequest(r.Context(), p.defaultClient, &job, spec.Kind, body)
		if err != nil {
			writeK8sError(w, "Failed to record action", err)
			return
		}
		if spec.WaitForResult {
			res, err := waitJobActionResult(r.Context(), p.defaultClient, ns, name, reqID, spec.WaitTimeout)
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "ActionPending", err.Error())
				return
			}
			writeJSON(w, actionErrorStatus(res), res)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"actionId": reqID, "action": actionName})
	}
}

// ---------------------------------------------------------------------------
// 3. Explicit Non-Thin-Edge Handlers (kept because they are NOT pass-through)
// ---------------------------------------------------------------------------

// QuotaV2 reads cached Agent.status.quota (never calls worker).
func (p *WorkerProxy) QuotaV2(w http.ResponseWriter, r *http.Request) {
	k8s := clientFromContext(r.Context(), p.defaultClient)
	var agent kubeadpv1alpha1.Agent
	if err := k8s.Get(r.Context(), client.ObjectKey{Namespace: chi.URLParam(r, "namespace"), Name: chi.URLParam(r, "name")}, &agent); err != nil {
		writeK8sError(w, "Failed to get agent", err)
		return
	}
	writeJSON(w, http.StatusOK, buildQuotaV2Response(&agent, nil))
}

// Export keeps CSRF check, optional commit SAR check, pending-commit dedupe,
// and controller wait before streaming /api/v1/jobs/{job_id}/export.
func (p *WorkerProxy) Export(w http.ResponseWriter, r *http.Request) {
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "tar"
	}
	if format != "tar" && format != "patch" {
		writeError(w, http.StatusBadRequest, "InvalidFormat", "format must be tar or patch")
		return
	}
	commitMsg := r.URL.Query().Get("commitMessage")
	if commitMsg != "" {
		if !checkExportCSRFAndCommitSAR(w, r, p.defaultClient) {
			return
		}
		if err := ensureCommittedForExport(r.Context(), p.defaultClient, chi.URLParam(r, "namespace"), chi.URLParam(r, "name"), commitMsg); err != nil {
			if apierrors.IsNotFound(err) {
				writeK8sError(w, "Job not found", err)
				return
			}
			writeError(w, http.StatusServiceUnavailable, "CommitPending", err.Error())
			return
		}
	}
	p.StreamJob(func(jobID string, _ *http.Request) string { return "/api/v1/jobs/" + jobID + "/export" }, 0)(w, r)
}

// SuspendAgent keeps DECIDED behaviour: suspending an Agent with Queued jobs
// stays ALLOWED (only Running/Pending block suspend).
func (p *WorkerProxy) SetAgentSuspend(suspend bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		k8s := clientFromContext(r.Context(), p.defaultClient)
		ns, name := chi.URLParam(r, "namespace"), chi.URLParam(r, "name")
		if suspend {
			var jobs kubeadpv1alpha1.JobList
			if err := k8s.List(r.Context(), &jobs, client.InNamespace(ns)); err != nil {
				writeK8sError(w, "Failed to list jobs", err)
				return
			}
			for _, j := range jobs.Items {
				if j.Spec.AgentRef != nil && j.Spec.AgentRef.Name == name &&
					(j.Status.Phase == kubeadpv1alpha1.JobPhaseRunning || j.Status.Phase == kubeadpv1alpha1.JobPhasePending || j.Status.Phase == "") {
					writeError(w, http.StatusConflict, "AgentBusy", "agent has active jobs")
					return
				}
			}
		}
		var agent kubeadpv1alpha1.Agent
		if err := k8s.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &agent); err != nil {
			writeK8sError(w, "Failed to get agent", err)
			return
		}
		agent.Spec.Suspend = &suspend
		if err := k8s.Update(r.Context(), &agent); err != nil {
			writeK8sError(w, "Failed to update agent", err)
			return
		}
		writeJSON(w, http.StatusOK, agentToResponse(&agent))
	}
}

// Note: WebSocket terminal bridges (agent_terminal_handler.go 351L,
// agentsession_terminal_handler.go 262L), share links
// (agentsession_share_handler.go 172L), and CRUD Create/Access/Patch
// handlers for Job/Agent/AgentSession are NOT replaced by WorkerProxy
// because they are stateful K8s CR/Secret/WebSocket flows.
// They remain explicit alongside the shared ObjectHandler[T, L].
