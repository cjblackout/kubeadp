// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// WorkerProxy streams pass-through HTTP requests to an Agent's kubeadp-agent
// daemon via httputil.ReverseProxy after caller RBAC, Agent URL validation,
// server-identity api-token lookup, and strict request/response sanitization.
type WorkerProxy struct {
	defaultClient client.Client
	clusterDomain string
	transport     http.RoundTripper
}

// NewWorkerProxy creates a WorkerProxy using the default HTTP transport.
func NewWorkerProxy(c client.Client, clusterDomain string) *WorkerProxy {
	return &WorkerProxy{
		defaultClient: c,
		clusterDomain: clusterDomain,
		transport:     http.DefaultTransport,
	}
}

type streamOptions struct {
	Path               string
	AllowedQuery       []string
	Surface            string
	Timeout            time.Duration
	Normalize2xxTo200  bool
	StaticSuccessBody  []byte
	RawUnreachableCode string
	ForceContentType   string
	LogObjectKind      string
}

type proxyUpstreamError struct {
	status     int
	body       []byte
	retryAfter string
}

func (e *proxyUpstreamError) Error() string {
	return fmt.Sprintf("worker returned status %d", e.status)
}

// resolveAgent fetches the Agent as the caller, validates Status.URL against
// clusterDomain, and reads the per-Agent api-token Secret using the server's
// own identity.
func (p *WorkerProxy) resolveAgent(ctx context.Context, namespace, agentName string) (*url.URL, string, *kubeadpv1alpha1.Agent, error) {
	k8sClient := clientFromContext(ctx, p.defaultClient)

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: agentName}, &agent); err != nil {
		return nil, "", nil, fmt.Errorf("agent not found (%q): %w", agentName, err)
	}
	if agent.Status.URL == "" {
		return nil, "", nil, fmt.Errorf("agent %q has no server URL in status", agentName)
	}
	if err := validateServerURL(agent.Status.URL, p.clusterDomain); err != nil {
		return nil, "", nil, fmt.Errorf("agent %q has invalid server URL: %w", agentName, err)
	}
	target, err := url.Parse(agent.Status.URL)
	if err != nil {
		return nil, "", nil, fmt.Errorf("agent %q has invalid server URL: %w", agentName, err)
	}

	var token string
	var secret corev1.Secret
	// The worker token is read with the server's own identity: the caller was already
	// authorized for this route, and read-only roles must not need access to Secrets.
	if err := p.defaultClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: controller.KubeadpSecretNameFor(&agent)}, &secret); err == nil {
		if tok, ok := secret.Data[controller.KubeadpAPITokenKey]; ok {
			token = strings.TrimSpace(string(tok))
		}
	}
	return target, token, &agent, nil
}

// resolveJob fetches the Job as the caller, extracts its worker job ID and
// hosting Agent, and resolves the Agent target URL and api-token.
// This skips the suspended check because job inspection/session data is
// read-only and should be accessible even when the Agent is in standby.
func (p *WorkerProxy) resolveJob(ctx context.Context, namespace, jobName string) (*url.URL, string, string, error) {
	k8sClient := clientFromContext(ctx, p.defaultClient)

	var job kubeadpv1alpha1.Job
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err != nil {
		return nil, "", "", fmt.Errorf("job not found: %w", err)
	}

	// The Job's worker job is its session: status.jobId (older Jobs recorded it in status.session.id).
	jobID := job.Status.JobID
	if jobID == "" && job.Status.Session != nil {
		jobID = job.Status.Session.ID
	}
	if jobID == "" {
		return nil, "", "", fmt.Errorf("job %q has no worker job yet: %w", jobName, errJobNotRun)
	}

	agentName := ""
	if job.Spec.AgentRef != nil {
		agentName = job.Spec.AgentRef.Name
	} else if job.Status.AgentRef != nil {
		agentName = job.Status.AgentRef.Name
	}
	if agentName == "" {
		return nil, "", "", fmt.Errorf("job %q has no agent reference", jobName)
	}

	target, token, _, err := p.resolveAgent(ctx, namespace, agentName)
	if err != nil {
		return nil, "", "", err
	}
	return target, token, jobID, nil
}

// streamAgent resolves the Agent from route params and streams the request to
// opts.Path. If opts.Surface is non-empty, engineSurfaceSupported is checked first.
func (p *WorkerProxy) streamAgent(w http.ResponseWriter, r *http.Request, opts streamOptions) {
	target, token, agent, err := p.resolveAgent(r.Context(), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		writeResolveError(w, err)
		return
	}
	if opts.Surface != "" && !engineSurfaceSupported(agent, opts.Surface) {
		writeEngineUnsupported(w, opts.Surface, engineName(agent))
		return
	}
	p.stream(w, r, target, token, opts)
}

// streamAgentWithBody decodes and validates an optional JSON body into T using
// decodeOptionalJSON (enforcing maxActionBodyBytes and DisallowUnknownFields),
// re-encodes the checked payload, and streams it to the Agent.
func streamAgentWithBody[T any](p *WorkerProxy, w http.ResponseWriter, r *http.Request, opts streamOptions, validate func(*T) string) {
	var req T
	if !decodeOptionalJSON(w, r, &req) {
		return
	}
	if validate != nil {
		if msg := validate(&req); msg != "" {
			writeError(w, http.StatusBadRequest, "Invalid request body", msg)
			return
		}
	}
	encoded, err := json.Marshal(&req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "InternalError", err.Error())
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(encoded))
	r.ContentLength = int64(len(encoded))
	r.Header.Set("Content-Type", "application/json")
	p.streamAgent(w, r, opts)
}

// streamJob resolves the Job's hosting Agent and streams the request to
// pathFn(jobID).
func (p *WorkerProxy) streamJob(w http.ResponseWriter, r *http.Request, pathFn func(jobID string) string, opts streamOptions) {
	ns, name := chi.URLParam(r, "namespace"), chi.URLParam(r, "name")
	target, token, jobID, err := p.resolveJob(r.Context(), ns, name)
	if err != nil {
		if opts.LogObjectKind != "" {
			logging.RequestFail(r, logging.LevelError, "resolve the session of the job:"+ns+"/"+name,
				"resolve the session", err, logging.Object(opts.LogObjectKind, ns, name), logging.Action("gave-up"))
		}
		writeResolveError(w, err)
		return
	}
	opts.Path = pathFn(jobID)
	p.stream(w, r, target, token, opts)
}

func filterAllowedQuery(rawQuery string, allowed []string) string {
	if rawQuery == "" || len(allowed) == 0 {
		return ""
	}
	in, err := url.ParseQuery(rawQuery)
	if err != nil {
		return ""
	}
	out := url.Values{}
	for _, k := range allowed {
		if vals, ok := in[k]; ok {
			out[k] = vals
		}
	}
	return out.Encode()
}

func sanitizeWorkerContentType(raw string) string {
	mt, _, err := mime.ParseMediaType(raw)
	if err == nil {
		switch mt {
		case "application/json", "text/plain", "text/event-stream":
			return raw
		}
	}
	return "text/plain; charset=utf-8"
}

func parseWorkerAPIError(status int, body []byte) *kubeadp.APIError {
	apiErr := &kubeadp.APIError{Status: status}
	var parsed struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		apiErr.Code = parsed.Code
		apiErr.Message = parsed.Message
		if apiErr.Message == "" {
			apiErr.Message = parsed.Error
		}
	}
	if apiErr.Message == "" {
		apiErr.Message = strings.TrimSpace(string(body))
	}
	if apiErr.Message == "" {
		apiErr.Message = http.StatusText(status)
	}
	return apiErr
}

// stream forwards the HTTP request to target+opts.Path with an explicit request
// header allowlist, response header sanitization, and writeWorkerError mapping.
func (p *WorkerProxy) stream(w http.ResponseWriter, r *http.Request, target *url.URL, token string, opts streamOptions) {
	ctx := r.Context()
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	proxy := &httputil.ReverseProxy{
		Transport: p.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			pr.Out.URL.Path = opts.Path
			pr.Out.URL.RawPath = ""
			pr.Out.URL.RawQuery = filterAllowedQuery(pr.In.URL.RawQuery, opts.AllowedQuery)
			pr.Out.Host = target.Host

			// Build outbound headers from an explicit allowlist so caller
			// credentials (Authorization, Cookie, X-Kubeadp-Caller, X-CSRF,
			// Impersonate-*, Upgrade) can never leak to the less-trusted Agent.
			outHdr := make(http.Header)
			for _, k := range []string{"Accept", "Content-Type", "Last-Event-ID", "Content-Length"} {
				if vals := pr.In.Header.Values(k); len(vals) > 0 {
					outHdr[k] = append([]string(nil), vals...)
				}
			}
			if token != "" {
				outHdr.Set("Authorization", "Bearer "+token)
			}
			pr.Out.Header = outHdr
		},
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
				_ = resp.Body.Close()
				return &proxyUpstreamError{
					status:     resp.StatusCode,
					body:       body,
					retryAfter: resp.Header.Get("Retry-After"),
				}
			}

			// The Agent is less trusted than the dashboard: allow only safe
			// response headers (never Set-Cookie, Location, or security headers).
			ct := sanitizeWorkerContentType(resp.Header.Get("Content-Type"))
			if opts.ForceContentType != "" {
				ct = opts.ForceContentType
			}
			retryAfter := resp.Header.Get("Retry-After")
			cacheControl := resp.Header.Get("Cache-Control")
			for k := range resp.Header {
				delete(resp.Header, k)
			}
			resp.Header.Set("Content-Type", ct)
			if retryAfter != "" {
				resp.Header.Set("Retry-After", retryAfter)
			}
			if cacheControl != "" {
				resp.Header.Set("Cache-Control", cacheControl)
			}

			if opts.Normalize2xxTo200 && resp.StatusCode != http.StatusOK {
				resp.StatusCode = http.StatusOK
			}
			if opts.StaticSuccessBody != nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
				_ = resp.Body.Close()
				resp.Body = io.NopCloser(bytes.NewReader(opts.StaticSuccessBody))
				resp.ContentLength = int64(len(opts.StaticSuccessBody))
				resp.Header.Set("Content-Type", "application/json")
				resp.Header.Set("Content-Length", strconv.Itoa(len(opts.StaticSuccessBody)))
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, err error) {
			var upErr *proxyUpstreamError
			if errors.As(err, &upErr) {
				if upErr.retryAfter != "" {
					rw.Header().Set("Retry-After", upErr.retryAfter)
				}
				apiErr := parseWorkerAPIError(upErr.status, upErr.body)
				logging.RequestFail(req, logging.LevelError, "proxy request to worker:"+opts.Path,
					"worker returned error", apiErr, logging.Action("gave-up"))
				writeWorkerError(rw, apiErr)
				return
			}
			logging.RequestFail(req, logging.LevelError, "proxy request to worker:"+opts.Path,
				"worker unreachable", err, logging.Action("gave-up"))
			if opts.RawUnreachableCode != "" {
				writeError(rw, http.StatusBadGateway, opts.RawUnreachableCode, err.Error())
				return
			}
			writeWorkerError(rw, err)
		},
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

// agentProxyRoutes declares all pure pass-through Agent worker routes.
var agentProxyRoutes = map[string]streamOptions{
	"GET /api/v1/namespaces/{namespace}/agents/{name}/worker/info":         {Path: "/api/v1/info", Normalize2xxTo200: true},
	"GET /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities": {Path: "/api/v1/capabilities", Normalize2xxTo200: true},
	"GET /api/v1/namespaces/{namespace}/agents/{name}/worker/models":       {Path: "/api/v1/models", Timeout: antigravityQueryTimeout, Normalize2xxTo200: true},
	"GET /api/v1/namespaces/{namespace}/agents/{name}/worker/quota":        {Path: "/api/v1/quota", AllowedQuery: []string{"fresh"}, Timeout: antigravityQueryTimeout, Normalize2xxTo200: true},
	"GET /api/v1/namespaces/{namespace}/agents/{name}/worker/projects":     {Path: "/api/v1/projects", Normalize2xxTo200: true},
	"GET /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs":         {Path: "/api/v1/jobs", AllowedQuery: []string{"project", "engine", "status"}, Normalize2xxTo200: true},
	"GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status":  {Path: "/api/v1/auth/status", Surface: "auth", Normalize2xxTo200: true},
	"GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods": {Path: "/api/v1/auth/methods", Surface: "auth", Normalize2xxTo200: true},
	"POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel": {Path: "/api/v1/auth/cancel", Surface: "auth", Normalize2xxTo200: true, StaticSuccessBody: []byte(`{"status":"cancelled"}`)},
	"POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair": {Path: "/api/v1/jobs/repair", Normalize2xxTo200: true, StaticSuccessBody: []byte(`{"status":"repaired"}`)},
}

// ProxyHandler returns the streaming http.HandlerFunc for a route key
// ("METHOD /api/v1/...") in agentProxyRoutes.
func (p *WorkerProxy) ProxyHandler(key string) http.HandlerFunc {
	opts, ok := agentProxyRoutes[key]
	if !ok {
		panic("handlers: unknown worker proxy route: " + key)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		p.streamAgent(w, r, opts)
	}
}

// RegisterAgentProxyRoutes populates routeHandlers with all declarative
// pass-through agent worker routes.
func (p *WorkerProxy) RegisterAgentProxyRoutes(routeHandlers map[string]http.HandlerFunc) {
	for key := range agentProxyRoutes {
		routeHandlers[key] = p.ProxyHandler(key)
	}
}
