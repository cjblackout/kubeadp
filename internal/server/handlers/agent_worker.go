// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

var agentWorkerLog = ctrl.Log.WithName("agent-worker")

// AgentWorkerHandler handles proxying agent worker queries and maintenance operations.
type AgentWorkerHandler struct {
	defaultClient client.Client
	clusterDomain string
	proxy         *WorkerProxy
}

// NewAgentWorkerHandler creates a new AgentWorkerHandler.
func NewAgentWorkerHandler(c client.Client, clusterDomain string) *AgentWorkerHandler {
	return &AgentWorkerHandler{
		defaultClient: c,
		clusterDomain: clusterDomain,
		proxy:         NewWorkerProxy(c, clusterDomain),
	}
}

func (h *AgentWorkerHandler) resolveAgentClient(ctx context.Context, namespace, agentName string) (*kubeadp.Client, *kubeadpv1alpha1.Agent, error) {
	k8sClient := clientFromContext(ctx, h.defaultClient)

	var agent kubeadpv1alpha1.Agent
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: agentName}, &agent); err != nil {
		return nil, nil, fmt.Errorf("agent %q not found: %w", agentName, err)
	}

	if agent.Status.URL == "" {
		return nil, nil, fmt.Errorf("agent %q has no server URL in status", agentName)
	}

	if err := validateServerURL(agent.Status.URL, h.clusterDomain); err != nil {
		return nil, nil, fmt.Errorf("agent %q has invalid server URL: %w", agentName, err)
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
		return nil, nil, fmt.Errorf("failed to create worker client: %w", err)
	}

	return adpClient, &agent, nil
}

// antigravityQueryTimeout bounds the worker calls that shell out to the Antigravity CLI.
const antigravityQueryTimeout = 20 * time.Second

// engineName returns the Agent's engine id as a string (empty when unset).
func engineName(agent *kubeadpv1alpha1.Agent) string {
	if agent == nil || agent.Spec.Engine == nil {
		return ""
	}
	return string(*agent.Spec.Engine)
}

// usesAntigravity reports whether the Agent's engine is antigravity.
func usesAntigravity(agent *kubeadpv1alpha1.Agent) bool {
	return agent != nil && agent.Spec.Engine != nil && *agent.Spec.Engine == kubeadpv1alpha1.AgentEngineAntigravity
}

// writeEngineUnsupported answers 501 with the standard error shape when the
// agent's engine does not support an antigravity-only surface (auth).
func writeEngineUnsupported(w http.ResponseWriter, surface, engine string) {
	writeError(w, http.StatusNotImplemented, "WorkerError",
		fmt.Sprintf("%s is not supported by engine %s", surface, kubeadpv1alpha1.EngineDisplayName(engine)))
}

// engineSurfaceSupported reports whether the Agent's engine supports the
// surface identified by `surface`. The auth surface (NATIVE login) is served
// by antigravity (its own OAuth flow), opencode (`opencode auth login` device-code
// flow) and claude (`claude auth login` PTY flow): the worker proxies it and
// the engine's own login facility answers.
func engineSurfaceSupported(agent *kubeadpv1alpha1.Agent, surface string) bool {
	if agent == nil || agent.Spec.Engine == nil {
		return true
	}
	switch surface {
	case "auth":
		switch *agent.Spec.Engine {
		case kubeadpv1alpha1.AgentEngineAntigravity,
			kubeadpv1alpha1.AgentEngineOpenCode,
			kubeadpv1alpha1.AgentEngineClaudeCode:
			return true
		default:
			return false
		}
	default:
		return true
	}
}

// Info handles GET .../agents/{name}/worker/info
// ProxyHandler returns the streaming handler for a pass-through worker route key.
func (h *AgentWorkerHandler) ProxyHandler(key string) http.HandlerFunc {
	return h.proxy.ProxyHandler(key)
}

// RegisterProxyRoutes registers all declarative pass-through worker routes.
func (h *AgentWorkerHandler) RegisterProxyRoutes(routeHandlers map[string]http.HandlerFunc) {
	h.proxy.RegisterAgentProxyRoutes(routeHandlers)
}

// QuotaV2 handles GET .../agents/{name}/quota — the provider-backed quota view.
// It returns the cached snapshot mirrored by the controller into the Agent's
// status plus the current enforcement mode; it never triggers a provider call.
func (h *AgentWorkerHandler) QuotaV2(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")

	k8sClient := clientFromContext(r.Context(), h.defaultClient)
	agent := &kubeadpv1alpha1.Agent{}
	if err := k8sClient.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, agent); err != nil {
		writeK8sError(w, "Failed to get agent", err)
		return
	}

	resp := quotaV2Response{Enforcement: kubeadpv1alpha1.QuotaEnforcementOff}
	if agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil {
		resp.Enforcement = agent.Spec.Quota.Provider.Enforcement
		if resp.Enforcement == "" {
			resp.Enforcement = kubeadpv1alpha1.QuotaEnforcementWarn
		}
	}
	if agent.Status.Quota != nil {
		resp.Status = agent.Status.Quota
		resp.Snapshots = quotaSnapshotsFromStatus(agent.Status.Quota)
		resp.Decision = quotaDecisionFromStatus(agent.Status.Quota, resp.Enforcement)
		if resp.Decision != nil {
			var provider *kubeadpv1alpha1.QuotaProvider
			if agent.Spec.Quota != nil {
				provider = agent.Spec.Quota.Provider
			}
			resp.Decision.Stale = snapshotsAreStale(resp.Snapshots, provider, time.Now())
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// QuotaRefresh handles POST .../agents/{name}/quota/refresh — the explicit probe
// through the worker client. A rate-limit answer (429, Retry-After) is passed
// through unchanged.
func (h *AgentWorkerHandler) QuotaRefresh(w http.ResponseWriter, r *http.Request) {
	ns := chi.URLParam(r, "namespace")
	name := chi.URLParam(r, "name")

	client, agent, err := h.resolveAgentClient(r.Context(), ns, name)
	if err != nil {
		writeResolveError(w, err)
		return
	}

	var req kubeadp.RefreshQuotaRequest
	if !decodeOptionalJSON(w, r, &req) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), antigravityQueryTimeout)
	defer cancel()
	refreshed, err := client.RefreshQuota(ctx, req)
	if err != nil {
		writeWorkerError(w, err)
		return
	}

	resp := quotaV2Response{Enforcement: kubeadpv1alpha1.QuotaEnforcementOff}
	if agent.Spec.Quota != nil && agent.Spec.Quota.Provider != nil {
		resp.Enforcement = agent.Spec.Quota.Provider.Enforcement
		if resp.Enforcement == "" {
			resp.Enforcement = kubeadpv1alpha1.QuotaEnforcementWarn
		}
	}
	if refreshed != nil {
		resp.Status = quotaStatusFromRefresh(refreshed)
		resp.Snapshots = refreshed.Snapshots
		resp.Decision = refreshed.Decision
		if resp.Decision == nil && resp.Status != nil {
			resp.Decision = quotaDecisionFromStatus(resp.Status, resp.Enforcement)
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// quotaV2Response is the shape of the provider-backed quota REST endpoints.
type quotaV2Response struct {
	Enforcement kubeadpv1alpha1.QuotaEnforcement `json:"enforcement,omitempty"`
	Snapshots   []kubeadp.QuotaSnapshot          `json:"snapshots,omitempty"`
	Decision    *kubeadp.QuotaDecision           `json:"decision,omitempty"`
	Status      *kubeadpv1alpha1.QuotaStatus     `json:"status,omitempty"`
}

func quotaSnapshotsFromStatus(s *kubeadpv1alpha1.QuotaStatus) []kubeadp.QuotaSnapshot {
	if s == nil || len(s.Snapshots) == 0 {
		return nil
	}
	now := time.Now()
	out := make([]kubeadp.QuotaSnapshot, 0, len(s.Snapshots))
	for i := range s.Snapshots {
		ss := &s.Snapshots[i]
		snap := kubeadp.QuotaSnapshot{
			Engine:     ss.Engine,
			AccountKey: ss.AccountKey,
			Provider:   ss.Provider,
			Source:     ss.Source,
			Via:        ss.Via,
			Note:       ss.Note,
			// Keep the stored marker and re-derive it for a window whose reset
			// time passed after the status was mirrored, so the REST answer
			// never presents a finished period as current.
			Stale: ss.Stale,
		}
		if !ss.FetchedAt.IsZero() {
			snap.FetchedAt = ss.FetchedAt.UTC().Format(time.RFC3339)
		}
		for j := range ss.Windows {
			ws := &ss.Windows[j]
			w := kubeadp.QuotaWindow{
				Name:             string(ws.Name),
				Group:            ws.Group,
				UsedPercent:      float64(ws.UsedPercent),
				RemainingPercent: float64(ws.RemainingPercent),
				ProviderStatus:   kubeadp.QuotaProviderStatus(ws.ProviderStatus),
				Stale:            ws.Stale,
			}
			if ws.ResetsAt != nil && !ws.ResetsAt.IsZero() {
				w.ResetsAt = ws.ResetsAt.UTC().Format(time.RFC3339)
				if now.After(ws.ResetsAt.Time) {
					w.Stale = true
					snap.Stale = true
				}
			}
			snap.Windows = append(snap.Windows, w)
		}
		out = append(out, snap)
	}
	return out
}

func quotaDecisionFromStatus(s *kubeadpv1alpha1.QuotaStatus, enforcement kubeadpv1alpha1.QuotaEnforcement) *kubeadp.QuotaDecision {
	if s == nil {
		return nil
	}
	dec := &kubeadp.QuotaDecision{
		Mode:          string(enforcement),
		Allowed:       true,
		CanUsePercent: float64(s.CanUsePercent),
	}
	if s.LastDecision != nil {
		dec.Allowed = s.LastDecision.Allowed
		dec.WouldDeny = s.LastDecision.WouldDeny
		if s.LastDecision.Reason != "" {
			dec.Reasons = strings.Split(s.LastDecision.Reason, "; ")
		}
	}
	return dec
}

func snapshotsAreStale(snaps []kubeadp.QuotaSnapshot, provider *kubeadpv1alpha1.QuotaProvider, now time.Time) bool {
	if len(snaps) == 0 {
		return false
	}
	staleAfter := 6 * time.Hour
	if provider != nil && provider.StaleAfter.Duration > 0 {
		staleAfter = provider.StaleAfter.Duration
	} else if provider != nil && provider.MinRefreshInterval.Duration > 0 {
		if three := 3 * provider.MinRefreshInterval.Duration; three < staleAfter {
			staleAfter = three
		}
	}
	for i := range snaps {
		s := &snaps[i]
		if s.FetchedAt == "" {
			return true
		}
		ft, err := time.Parse(time.RFC3339, s.FetchedAt)
		if err != nil || now.Sub(ft) > staleAfter {
			return true
		}
		for j := range s.Windows {
			if s.Windows[j].ResetsAt == "" {
				continue
			}
			if rt, err := time.Parse(time.RFC3339, s.Windows[j].ResetsAt); err == nil && now.After(rt) {
				return true
			}
		}
	}
	return false
}

// errJobNotRun: the job waits for its start or ended before it.
var errJobNotRun = errors.New("the job has not run on its agent")

func writeResolveError(w http.ResponseWriter, err error) {
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		writeK8sError(w, "Failed to resolve resource", err)
		return
	}
	if errors.Is(err, errJobNotRun) {
		writeError(w, http.StatusConflict, "NotRun", err.Error())
		return
	}
	writeError(w, http.StatusBadGateway, "ResolveError", err.Error())
}

// quotaStatusFromRefresh converts a refresh response into the status shape so
// the caller sees the fresh snapshot and decision.
func quotaStatusFromRefresh(ref *kubeadp.QuotaRefreshResponse) *kubeadpv1alpha1.QuotaStatus {
	if ref == nil {
		return nil
	}
	now := metav1.Now()
	status := &kubeadpv1alpha1.QuotaStatus{FetchedAt: &now}
	if ref.Decision != nil {
		status.CanUsePercent = int32(math.Round(ref.Decision.CanUsePercent))
		status.LastDecision = &kubeadpv1alpha1.QuotaDecisionStatus{
			Time:      now,
			Allowed:   ref.Decision.Allowed,
			WouldDeny: ref.Decision.WouldDeny,
			Reason:    strings.Join(ref.Decision.Reasons, "; "),
		}
	}
	for i := range ref.Snapshots {
		snap := &ref.Snapshots[i]
		ss := kubeadpv1alpha1.QuotaSnapshotStatus{
			Engine:     snap.Engine,
			AccountKey: snap.AccountKey,
			Provider:   snap.Provider,
			Source:     snap.Source,
			Via:        snap.Via,
			Note:       snap.Note,
			// A fresh snapshot is normally not stale, but the provider may
			// still report a window whose reset time has already passed; the
			// worker marks such snapshots and windows stale.
			Stale: snap.Stale,
		}
		ft, err := time.Parse(time.RFC3339, snap.FetchedAt)
		if err != nil {
			ft = now.Time
		}
		ss.FetchedAt = metav1.Time{Time: ft}
		for j := range snap.Windows {
			win := &snap.Windows[j]
			ws := kubeadpv1alpha1.QuotaWindowStatus{
				Name:             kubeadpv1alpha1.QuotaWindowName(win.Name),
				Group:            win.Group,
				UsedPercent:      int32(math.Round(win.UsedPercent)),
				RemainingPercent: int32(math.Round(win.RemainingPercent)),
				ProviderStatus:   kubeadpv1alpha1.QuotaProviderStatus(win.ProviderStatus),
				Stale:            win.Stale,
			}
			if rt, err := time.Parse(time.RFC3339, win.ResetsAt); err == nil {
				ws.ResetsAt = &metav1.Time{Time: rt}
				if now.Time.After(rt) {
					ws.Stale = true
				}
			}
			ss.Windows = append(ss.Windows, ws)
		}
		status.Snapshots = append(status.Snapshots, ss)
	}
	return status
}

// StartWorkerJob proxies a worker job start request to the Agent's worker daemon.
func (h *AgentWorkerHandler) StartWorkerJob(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "failed to read request body")
		return
	}
	if len(body) == 0 {
		body = []byte("{}")
	}
	if !json.Valid(body) {
		writeError(w, http.StatusBadRequest, "invalid_json", "request body must be valid JSON")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	h.proxy.streamAgent(w, r, streamOptions{Path: "/api/v1/jobs", RawUnreachableCode: "worker_unreachable"})
}

// AuthStart handles POST .../agents/{name}/worker/auth/start
func (h *AgentWorkerHandler) AuthStart(w http.ResponseWriter, r *http.Request) {
	streamAgentWithBody[kubeadp.AuthStartRequest](h.proxy, w, r, streamOptions{Path: "/api/v1/auth", Surface: "auth", Normalize2xxTo200: true}, nil)
}

// AuthCode handles POST .../agents/{name}/worker/auth/code
func (h *AgentWorkerHandler) AuthCode(w http.ResponseWriter, r *http.Request) {
	type authCodeReq struct {
		Code string `json:"code"`
	}
	streamAgentWithBody[authCodeReq](h.proxy, w, r, streamOptions{
		Path: "/api/v1/auth/code", Surface: "auth", Normalize2xxTo200: true,
		StaticSuccessBody: []byte(`{"status":"ok"}`),
	}, func(req *authCodeReq) string {
		if strings.TrimSpace(req.Code) == "" {
			return "code is required"
		}
		return ""
	})
}

// AuthSetCredentials handles PUT .../agents/{name}/worker/auth/credentials
func (h *AgentWorkerHandler) AuthSetCredentials(w http.ResponseWriter, r *http.Request) {
	streamAgentWithBody[kubeadp.AuthCredentialsRequest](h.proxy, w, r, streamOptions{
		Path: "/api/v1/auth/credentials", Surface: "auth", Normalize2xxTo200: true,
	}, func(req *kubeadp.AuthCredentialsRequest) string {
		if strings.TrimSpace(req.Provider) == "" || strings.TrimSpace(req.APIKey) == "" {
			return "provider and api_key are required"
		}
		return ""
	})
}

// AuthDeleteCredentials handles DELETE .../agents/{name}/worker/auth/credentials/{provider}
func (h *AgentWorkerHandler) AuthDeleteCredentials(w http.ResponseWriter, r *http.Request) {
	provider := strings.TrimSpace(chi.URLParam(r, "provider"))
	if provider == "" {
		writeError(w, http.StatusBadRequest, "Invalid request", "provider is required")
		return
	}
	h.proxy.streamAgent(w, r, streamOptions{Path: "/api/v1/auth/credentials/" + provider, Surface: "auth", Normalize2xxTo200: true})
}

// GC handles POST .../agents/{name}/worker/gc
func (h *AgentWorkerHandler) GC(w http.ResponseWriter, r *http.Request) {
	streamAgentWithBody[kubeadp.GCRequest](h.proxy, w, r, streamOptions{Path: "/api/v1/gc", Normalize2xxTo200: true}, nil)
}

// Init handles POST .../agents/{name}/worker/init
func (h *AgentWorkerHandler) Init(w http.ResponseWriter, r *http.Request) {
	streamAgentWithBody[kubeadp.InitRequest](h.proxy, w, r, streamOptions{
		Path: "/api/v1/init", Normalize2xxTo200: true,
		StaticSuccessBody: []byte(`{"status":"initialized"}`),
	}, nil)
}
