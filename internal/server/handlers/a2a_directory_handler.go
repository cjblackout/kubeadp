// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	authv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/oidc"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// directoryWatchInterval is how often the operator directory watch re-lists the
// cluster and pushes a snapshot event to SSE subscribers.
const directoryWatchInterval = 10 * time.Second

// meshTokenPodNameKey and meshTokenPodUIDKey are the keys the Kubernetes API
// server populates in authv1.UserInfo.Extra when a projected ServiceAccount
// token is bound to a Pod (a TokenRequest/projected-volume token, SPEC §7.3).
const (
	meshTokenPodNameKey = "authentication.kubernetes.io/pod-name"
	meshTokenPodUIDKey  = "authentication.kubernetes.io/pod-uid"
)

// agentLabelKey and jobLabelKey are the labels the controller puts on pods so
// a pod can be resolved to the Agent (or Job) it belongs to
// (internal/controller: job_controller.go AgentLabelKey/JobLabelKey,
// server_builder.go getServerLabels). Agent server pods carry
// kubeadp.io/agent=<agent name>; job pods carry kubeadp.io/job=<job name>.
// They must stay in lockstep with the controller constants.
const (
	agentLabelKey = "kubeadp.io/agent"
	jobLabelKey   = "kubeadp.io/job"
)

// directoryScope describes how much of the directory the caller may see.
// A mesh caller (a daemon presenting a kubeadp-mesh ServiceAccount token that
// belongs to an Agent) sees that Agent's namespace plus every entry sharing its
// peer group — the same visibility the Service-label scan used to give it. A
// user caller (dashboard/CLI, authorized with RBAC) sees the whole cluster.
type directoryScope struct {
	// ClusterWide grants access to every entry of the cluster.
	ClusterWide bool
	// Namespace is the caller's own namespace. The caller may always see
	// entries in it.
	Namespace string
	// Team is the caller's team. The caller may see entries (of
	// any namespace) whose hosting Agent shares this team.
	Team string
}

// allows reports whether an entry (with its optional hosting-agent team)
// is visible to this scope.
func (s *directoryScope) allows(namespace, team string) bool {
	if s == nil || s.ClusterWide {
		return true
	}
	if s.Namespace != "" && namespace == s.Namespace {
		return true
	}
	if s.Team != "" && team != "" && team == s.Team {
		return true
	}
	return false
}

func agentTeamName(agent *kubeadpv1alpha1.Agent) string {
	if agent == nil || agent.Spec.TeamRef == nil {
		return ""
	}
	return agent.Spec.TeamRef.Name
}

// A2ADirectoryHandler serves the operator A2A mesh directory: an index over the
// Agents, AgentSessions and Jobs the operator knows, exposed to the daemons as
// the authoritative peer index (SPEC §7.7/§7.9, M2).
//
// Unlike the other /api/v1 routes the directory is not mounted behind the
// regular user-auth middleware chain. Instead it authenticates in two ways:
//   - a kubeadp-mesh ServiceAccount token (TokenReview with the mesh audience)
//     whose ServiceAccount maps to an existing Agent, AgentSession or Job, in
//     which case the answer is scoped to that principal's namespace/peer group
//     and no RBAC is required (daemons have no agents-list permission); or
//   - a normal user token (or anonymous, when the server allows it), which is
//     authorized with a cluster-scoped SubjectAccessReview on kubeadp.io
//     "agents list" (the dashboard/CLI path).
type A2ADirectoryHandler struct {
	k8sClient     client.Client
	clientset     kubernetes.Interface
	clusterDomain string
	authConfig    authmiddleware.AuthConfig
}

// NewA2ADirectoryHandler creates an A2ADirectoryHandler with the server's
// authentication configuration (used only for the user/CLI access path; mesh
// tokens are always authenticated with a mesh-audience TokenReview).
func NewA2ADirectoryHandler(k8sClient client.Client, clientset kubernetes.Interface, clusterDomain string, authConfig authmiddleware.AuthConfig) *A2ADirectoryHandler {
	return &A2ADirectoryHandler{k8sClient: k8sClient, clientset: clientset, clusterDomain: clusterDomain, authConfig: authConfig}
}

// GetDirectory serves the peer index. With ?watch=1 it streams change events
// over Server-Sent Events; otherwise it returns the current snapshot as JSON.
// It authenticates the caller (mesh token or user token) and scopes the
// response accordingly.
func (h *A2ADirectoryHandler) GetDirectory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	scope, err := h.authenticate(w, r)
	if err != nil {
		// authenticate already wrote the error response.
		return
	}

	if r.URL.Query().Get("watch") == "1" {
		h.watch(ctx, w, r, scope)
		return
	}

	entries, err := h.buildIndex(ctx, r, scope)
	if err != nil {
		writeK8sError(w, "Failed to build A2A directory", err)
		return
	}
	writeJSON(w, http.StatusOK, types.A2ADirectoryResponse{Entries: entries, Total: len(entries)})
}

// authenticate determines who is calling and what they may see. It returns a
// directoryScope, or writes an error response and returns a non-nil error.
func (h *A2ADirectoryHandler) authenticate(w http.ResponseWriter, r *http.Request) (*directoryScope, error) {
	token := extractBearerToken(r.Header.Get("Authorization"))

	// First try the mesh credential: a kubeadp-mesh audience ServiceAccount
	// token bound to an Agent pod.
	if token != "" {
		scope, authed, err := h.meshAuthenticate(w, r, token)
		if err != nil {
			writeK8sError(w, "Failed to authenticate mesh token", err)
			return nil, err
		}
		if authed {
			return scope, nil
		}
	}

	// Not a (usable) mesh token: fall back to the user path. When the server
	// runs without enforced auth, mirror the regular routes: allow the request
	// (authorization then succeeds for everyone).
	if !h.authConfig.Enabled {
		return &directoryScope{ClusterWide: true}, nil
	}

	if token == "" && h.authConfig.OIDC != nil {
		if raw, ok := h.authConfig.OIDC.CookieToken(r); ok {
			token = raw
		}
	}

	if token == "" {
		if !h.authConfig.AllowAnonymous {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return nil, fmt.Errorf("missing token")
		}
		return &directoryScope{ClusterWide: true}, nil
	}

	userInfo, err := h.tokenReviewUser(r, token)
	if err != nil {
		if errors.Is(err, oidc.ErrNotAllowed) {
			writeError(w, http.StatusForbidden, "Forbidden", "This account is not allowed to use the dashboard")
			return nil, err
		}
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return nil, fmt.Errorf("invalid user token")
	}
	if userInfo == nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return nil, fmt.Errorf("invalid user token")
	}

	ns := r.URL.Query().Get("namespace")
	if !h.userCanListAgents(w, r, userInfo, ns) {
		return nil, fmt.Errorf("forbidden")
	}
	if ns != "" {
		return &directoryScope{Namespace: ns}, nil
	}
	return &directoryScope{ClusterWide: true}, nil
}

// meshAuthenticate verifies a kubeadp-mesh audience token and, when it is
// bound to a pod that belongs to an Agent (an Agent server pod via the
// kubeadp.io/agent label, or a job pod via kubeadp.io/job resolved through the
// Job's spec.agentRef), returns the scope that principal may see.
// authed=false means the token is not a usable mesh credential and the caller
// should fall through to the user path.
//
// The principal is identified by the pod the projected token is bound to: the
// Kubernetes API server fills authentication.kubernetes.io/pod-name and
// .../pod-uid in the TokenReview user extra for a projected ServiceAccount
// token (SPEC §7.3). Agents run with agent.Spec.ServiceAccountName, which is
// empty for most Agents, so the pod uses the namespace default ServiceAccount
// — matching on the ServiceAccount name alone would miss them. The operator
// reads the pod and resolves it to its Agent through the labels the
// controller actually puts on pods (server_builder.go getServerLabels). Tokens
// that are not pod-bound, or whose pod does not belong to an Agent, are
// rejected: the operator must not hand out directory data to arbitrary
// ServiceAccounts or workloads.
func (h *A2ADirectoryHandler) meshAuthenticate(w http.ResponseWriter, r *http.Request, token string) (*directoryScope, bool, error) {
	tr := &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{
			Token:     token,
			Audiences: []string{a2a.DefaultMeshAudience},
		},
	}
	res, err := h.clientset.AuthenticationV1().TokenReviews().Create(r.Context(), tr, metav1.CreateOptions{})
	if err != nil {
		return nil, false, err
	}
	if !res.Status.Authenticated {
		return nil, false, nil
	}
	if !slices.Contains(res.Status.Audiences, a2a.DefaultMeshAudience) {
		return nil, false, nil
	}

	saNS, saName, ok := parseServiceAccountUsername(res.Status.User.Username)
	if !ok || saNS == "" || saName == "" {
		return nil, false, nil
	}

	user := res.Status.User
	scope := &directoryScope{Namespace: saNS}

	// The token must be bound to a pod that belongs to an Agent.
	podName := firstExtra(user.Extra, meshTokenPodNameKey)
	if podName == "" {
		// Not pod-bound: no Agent identity can be derived.
		writeJSONError(w, http.StatusForbidden, "forbidden")
		return nil, false, fmt.Errorf("mesh token is not bound to a pod")
	}
	podUID := firstExtra(user.Extra, meshTokenPodUIDKey)
	owned, team, err := h.agentFromPod(r, saNS, podName, podUID)
	if err != nil {
		return nil, false, err
	}
	if !owned {
		writeJSONError(w, http.StatusForbidden, "forbidden")
		return nil, false, fmt.Errorf("mesh token is not bound to an agent pod")
	}

	scope.Namespace = saNS
	scope.Team = team
	return scope, true, nil
}

// firstExtra returns the first value of the named user extra key.
func firstExtra(extra map[string]authv1.ExtraValue, key string) string {
	values := extra[key]
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// agentFromPod resolves podName (in the token's ServiceAccount namespace, with
// the pod-uid the token was bound to) to the Agent it belongs to. An Agent
// server pod carries the kubeadp.io/agent label (server_builder.go
// getServerLabels); a job pod carries kubeadp.io/job and its job's
// spec.agentRef names the Agent. It returns (true, team, nil) when the
// pod belongs to an Agent, (false, "", nil) when it is some other workload,
// and an error for lookup failures. A UID mismatch is treated as not-owned.
func (h *A2ADirectoryHandler) agentFromPod(r *http.Request, namespace, podName, expectedUID string) (bool, string, error) {
	var pod corev1.Pod
	if err := h.k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: podName}, &pod); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return false, "", nil
		}
		return false, "", err
	}
	if expectedUID != "" && string(pod.UID) != expectedUID {
		return false, "", nil
	}

	// Agent server pod: kubeadp.io/agent=<agent name>.
	if agentName := pod.Labels[agentLabelKey]; agentName != "" {
		var agent kubeadpv1alpha1.Agent
		if err := h.k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: agentName}, &agent); err != nil {
			if client.IgnoreNotFound(err) == nil {
				return false, "", nil
			}
			return false, "", err
		}
		return true, agentTeamName(&agent), nil
	}

	// Job pod: kubeadp.io/job=<job name>; the job names its Agent.
	if jobName := pod.Labels[jobLabelKey]; jobName != "" {
		var job kubeadpv1alpha1.Job
		if err := h.k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: jobName}, &job); err != nil {
			if client.IgnoreNotFound(err) == nil {
				return false, "", nil
			}
			return false, "", err
		}
		if job.Spec.AgentRef == nil {
			return false, "", nil
		}
		var agent kubeadpv1alpha1.Agent
		if err := h.k8sClient.Get(r.Context(), client.ObjectKey{Namespace: namespace, Name: job.Spec.AgentRef.Name}, &agent); err != nil {
			if client.IgnoreNotFound(err) == nil {
				return false, "", nil
			}
			return false, "", err
		}
		return true, agentTeamName(&agent), nil
	}

	return false, "", nil
}

// tokenReviewUser authenticates a user bearer token (OIDC ID token when
// configured and handled by the OIDC authenticator, otherwise a Kubernetes
// TokenReview) and returns the user info, or nil if the token is invalid.
func (h *A2ADirectoryHandler) tokenReviewUser(r *http.Request, token string) (*authmiddleware.UserInfo, error) {
	if h.authConfig.OIDC != nil && h.authConfig.OIDC.Handles(token) {
		id, err := h.authConfig.OIDC.Authenticate(r.Context(), token)
		if err != nil {
			return nil, err
		}
		return &authmiddleware.UserInfo{
			Username: id.Username,
			Groups:   id.Groups,
		}, nil
	}
	tr := &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{Token: token},
	}
	res, err := h.clientset.AuthenticationV1().TokenReviews().Create(r.Context(), tr, metav1.CreateOptions{})
	if err != nil {
		return nil, err
	}
	if !res.Status.Authenticated {
		return nil, nil
	}
	return &authmiddleware.UserInfo{
		Username: res.Status.User.Username,
		UID:      res.Status.User.UID,
		Groups:   res.Status.User.Groups,
	}, nil
}

// userCanListAgents authorizes a user caller with a SubjectAccessReview on
// kubeadp.io agents list (namespaced when namespace is non-empty, otherwise
// cluster-wide). It writes the error response and returns false when the user
// may not list agents in that scope.
func (h *A2ADirectoryHandler) userCanListAgents(w http.ResponseWriter, r *http.Request, userInfo *authmiddleware.UserInfo, namespace string) bool {
	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			UID:    userInfo.UID,
			Groups: userInfo.Groups,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Namespace: namespace,
				Verb:      "list",
				Group:     "kubeadp.io",
				Resource:  "agents",
			},
		},
	}
	res, err := h.clientset.AuthorizationV1().SubjectAccessReviews().Create(r.Context(), sar, metav1.CreateOptions{})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Authorization check failed", err.Error())
		return false
	}
	if !res.Status.Allowed {
		writeError(w, http.StatusForbidden, "Forbidden", "missing permission list on agents (kubeadp.io)")
		return false
	}
	return true
}

// buildIndex lists the Agents, AgentSessions and Jobs of the cluster, applies
// the caller's scope and the optional role/kind/state/namespace query filters,
// and maps them to directory entries. Session and Job entries carry the URL of
// the Agent that hosts them; addressable at a per-task id through the mesh.
func (h *A2ADirectoryHandler) buildIndex(ctx context.Context, r *http.Request, scope *directoryScope) ([]types.DirectoryEntry, error) {
	roleFilter := strings.ToLower(r.URL.Query().Get("role"))
	kindFilter := strings.ToLower(r.URL.Query().Get("kind"))
	stateFilter := strings.ToLower(r.URL.Query().Get("state"))
	namespaceFilter := r.URL.Query().Get("namespace")

	var agentList kubeadpv1alpha1.AgentList
	if err := h.k8sClient.List(ctx, &agentList); err != nil {
		return nil, err
	}
	var sessionList kubeadpv1alpha1.AgentSessionList
	if err := h.k8sClient.List(ctx, &sessionList); err != nil {
		return nil, err
	}
	var jobList kubeadpv1alpha1.JobList
	if err := h.k8sClient.List(ctx, &jobList); err != nil {
		return nil, err
	}

	// Hosting URL, role and peer group per Agent (sessions and jobs derive
	// them from their hosting Agent).
	agentURL := make(map[string]string, len(agentList.Items))
	agentRole := make(map[string]string, len(agentList.Items))
	agentTeam := make(map[string]string, len(agentList.Items))
	for i := range agentList.Items {
		agent := &agentList.Items[i]
		key := agent.Namespace + "/" + agent.Name
		if agent.Status.URL != "" {
			agentURL[key] = agent.Status.URL
		} else {
			agentURL[key] = h.serverURL(agent.Namespace, agent.Name, agent.Status.ServiceName, h.serverPort(agent))
		}
		agentRole[key] = string(agent.Spec.Role)
		team := agentTeamName(agent)
		agentTeam[key] = team
	}

	entries := make([]types.DirectoryEntry, 0, len(agentList.Items)+len(sessionList.Items)+len(jobList.Items))

	for i := range agentList.Items {
		agent := &agentList.Items[i]
		team := agentTeamName(agent)
		if !scope.allows(agent.Namespace, team) {
			continue
		}
		state := "unknown"
		switch {
		case agent.Status.Suspended:
			state = "suspended"
		case agent.Status.Ready:
			state = "ready"
		default:
			state = "notready"
		}
		entry := types.DirectoryEntry{
			Name:               agent.Name,
			Namespace:          agent.Namespace,
			URL:                agentURL[agent.Namespace+"/"+agent.Name],
			Kind:               "agent",
			Role:               string(agent.Spec.Role),
			State:              state,
			Team:               team,
			ServiceAccountName: agent.Spec.ServiceAccountName,
		}
		if h.matches(entry, roleFilter, kindFilter, stateFilter, namespaceFilter) {
			entries = append(entries, entry)
		}
	}

	for i := range sessionList.Items {
		session := &sessionList.Items[i]
		hostKey := session.Namespace + "/" + session.Spec.AgentRef.Name
		team := agentTeam[hostKey]
		if !scope.allows(session.Namespace, team) {
			continue
		}
		entry := types.DirectoryEntry{
			Name:               session.Name,
			Namespace:          session.Namespace,
			URL:                agentURL[hostKey],
			Kind:               "session",
			Role:               agentRole[hostKey],
			State:              strings.ToLower(string(session.Status.Phase)),
			Team:               team,
			ServiceAccountName: "kubeadp-session-" + session.Name,
		}
		if h.matches(entry, roleFilter, kindFilter, stateFilter, namespaceFilter) {
			entries = append(entries, entry)
		}
	}

	for i := range jobList.Items {
		job := &jobList.Items[i]
		if job.Spec.AgentRef == nil {
			continue
		}
		hostKey := job.Namespace + "/" + job.Spec.AgentRef.Name
		team := agentTeam[hostKey]
		if !scope.allows(job.Namespace, team) {
			continue
		}
		entry := types.DirectoryEntry{
			Name:               job.Name,
			Namespace:          job.Namespace,
			URL:                agentURL[hostKey],
			Kind:               "job",
			Role:               agentRole[hostKey],
			State:              strings.ToLower(string(job.Status.Phase)),
			Team:               team,
			ServiceAccountName: "kubeadp-job-" + job.Name,
		}
		if h.matches(entry, roleFilter, kindFilter, stateFilter, namespaceFilter) {
			entries = append(entries, entry)
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Namespace != entries[j].Namespace {
			return entries[i].Namespace < entries[j].Namespace
		}
		return entries[i].Name < entries[j].Name
	})

	return entries, nil
}

// matches applies the optional role/kind/state/namespace query filters.
func (h *A2ADirectoryHandler) matches(entry types.DirectoryEntry, roleFilter, kindFilter, stateFilter, namespaceFilter string) bool {
	if roleFilter != "" && !strings.EqualFold(roleFilter, entry.Role) {
		return false
	}
	if kindFilter != "" && !strings.EqualFold(kindFilter, entry.Kind) {
		return false
	}
	if stateFilter != "" && !strings.EqualFold(stateFilter, entry.State) {
		return false
	}
	if namespaceFilter != "" && entry.Namespace != namespaceFilter {
		return false
	}
	return true
}

// serverPort returns the agent's port: spec.port when set, otherwise the
// default 4096 (matching the controller's GetServerPort semantics).
func (h *A2ADirectoryHandler) serverPort(agent *kubeadpv1alpha1.Agent) int32 {
	if agent.Spec.Port > 0 {
		return agent.Spec.Port
	}
	return 4096
}

// serverURL builds the in-cluster URL for the Agent's service.
func (h *A2ADirectoryHandler) serverURL(namespace, name, serviceName string, port int32) string {
	if serviceName == "" {
		serviceName = name
	}
	domain := h.clusterDomain
	if domain == "" {
		domain = "cluster.local"
	}
	return fmt.Sprintf("http://%s.%s.svc.%s:%d", serviceName, namespace, domain, port)
}

// watch streams the directory snapshot as Server-Sent Events. It sends the
// current snapshot as the FIRST event (never an empty placeholder), then a new
// snapshot whenever the directory changes and a heartbeat comment at least
// once per interval, until the request context is done.
func (h *A2ADirectoryHandler) watch(ctx context.Context, w http.ResponseWriter, r *http.Request, scope *directoryScope) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming unsupported", "response writer does not support flushing")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// The first event is the real current snapshot, so a client connecting sees
	// the actual peer index immediately (SPEC §7.7: the directory is the
	// authoritative peer index).
	lastRaw := h.sendSnapshot(ctx, w, flusher, r, scope)
	if lastRaw == "" {
		// buildIndex failed on the first attempt; emit an empty-but-valid
		// snapshot so the stream is well-formed, then retry every interval.
		writeSSEDirectory(w, flusher, types.A2ADirectoryResponse{Entries: []types.DirectoryEntry{}, Total: 0})
	}

	ticker := time.NewTicker(directoryWatchInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			raw := h.sendSnapshot(ctx, w, flusher, r, scope)
			if raw == "" {
				writeSSEComment(w, flusher, "directory error")
				continue
			}
			if raw == lastRaw {
				// No change; still emit a heartbeat so idle proxies / clients
				// know the stream is alive.
				writeSSEComment(w, flusher, "heartbeat")
				continue
			}
			lastRaw = raw
		}
	}
}

// sendSnapshot builds the current directory snapshot and writes it as an SSE
// data event. It returns the serialized snapshot (for change detection), or ""
// when building failed (in which case an error comment is written).
func (h *A2ADirectoryHandler) sendSnapshot(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, r *http.Request, scope *directoryScope) string {
	entries, err := h.buildIndex(ctx, r, scope)
	if err != nil {
		writeSSEComment(w, flusher, "directory error: "+err.Error())
		return ""
	}
	resp := types.A2ADirectoryResponse{Entries: entries, Total: len(entries)}
	raw, err := json.Marshal(resp)
	if err != nil {
		writeSSEComment(w, flusher, "directory marshal error: "+err.Error())
		return ""
	}
	writeSSEDirectory(w, flusher, resp)
	return string(raw)
}

// writeSSEDirectory marshals a directory snapshot and writes it as an SSE
// data event.
func writeSSEDirectory(w http.ResponseWriter, flusher http.Flusher, resp types.A2ADirectoryResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

// writeSSEComment writes a non-data SSE comment line (ignored by clients).
func writeSSEComment(w http.ResponseWriter, flusher http.Flusher, text string) {
	_, _ = fmt.Fprintf(w, ": %s\n\n", text)
	flusher.Flush()
}
