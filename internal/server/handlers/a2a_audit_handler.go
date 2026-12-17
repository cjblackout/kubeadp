// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"slices"
	"strings"
	"sync"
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

// A2A audit sink bounds (SPEC §7.15, M5). The operator keeps a bounded
// in-memory ring of metadata-only rows, bounds every request body and rate
// limits each sender, so a misbehaving daemon can neither exhaust the
// operator's memory nor flood the API.
const (
	// maxAuditBodyBytes caps the audit batch request body (500 rows of
	// metadata fit well below 1 MiB).
	maxAuditBodyBytes = 1 << 20
	// maxAuditBatchRows caps how many rows one batch may carry.
	maxAuditBatchRows = 500
	// auditRingCapacity is the operator's in-memory audit ring size
	// (drop-oldest when full).
	auditRingCapacity = 10000
	// auditTeamCacheTTL is how long the peer-group cache used for the
	// from_team/to_team metric labels is reused before re-listing Agents.
	auditTeamCacheTTL = 30 * time.Second
	// maxAuditEventsPerBatch caps the Kubernetes Events created per accepted
	// batch (denials and revocations are deduplicated per recipient+reason).
	maxAuditEventsPerBatch = 20
	// auditRateLimitBatches / auditRateLimitWindow bound each sender to 20
	// batches per minute (the daemons batch every 15 s, so steady state is
	// well below the limit; bursts and stuck retries are rejected).
	auditRateLimitBatches = 20
	auditRateLimitWindow  = time.Minute
	// auditQueryDefaultLimit / auditQueryMaxLimit bound GET results.
	auditQueryDefaultLimit = 100
	auditQueryMaxLimit     = 1000
)

// auditSender is the identity derived from the caller's mesh credential: the
// operator derives it from the token (TokenReview + pod -> Agent), never from
// the request body.
type auditSender struct {
	Namespace string
	Agent     string
	PeerGroup string
}

// rateLimiter is a per-key sliding-window counter (bounded memory: keys with
// no recent hits are pruned).
type rateLimiter struct {
	max    int
	window time.Duration
	mu     sync.Mutex
	hits   map[string][]time.Time
}

func newRateLimiter(max int, window time.Duration) *rateLimiter {
	return &rateLimiter{max: max, window: window, hits: make(map[string][]time.Time)}
}

func (l *rateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	recent := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	if len(l.hits) > 10000 {
		for k, v := range l.hits {
			if len(v) == 0 || !v[len(v)-1].After(cutoff) {
				delete(l.hits, k)
			}
		}
	}
	if len(recent) >= l.max {
		l.hits[key] = recent
		return false
	}
	l.hits[key] = append(recent, now)
	return true
}

// A2AAuditHandler serves the operator A2A audit sink (SPEC §7.15, M5):
//
//   - POST /api/v1/a2a/v1/audit — daemons stream batches of metadata-only
//     audit rows. Authenticated with a kubeadp-mesh ServiceAccount token
//     exactly like the directory: the sender is derived from the token
//     (TokenReview + pod -> Agent mapping), never from the body. The
//     operator bounds body size, row count and per-sender rate, keeps a
//     bounded in-memory ring, exports the A2A metrics and records Kubernetes
//     Events for denials and token revocations.
//   - GET /api/v1/a2a/v1/audit — users (dashboard/CLI) read the ring, scoped
//     with RBAC (agents "get" on the "a2a/audit" subresource, cluster-wide or
//     per namespace). A mesh caller sees the rows reported by its own
//     namespace.
//
// Like the directory this route is mounted OUTSIDE the /api/v1 authz
// middleware chain and authenticates itself; the RouteAuthzTable documents
// the user RBAC contract for the GET route.
type A2AAuditHandler struct {
	k8sClient  client.Client
	clientset  kubernetes.Interface
	authConfig authmiddleware.AuthConfig

	mu      sync.Mutex
	ring    []types.A2AAuditEntry
	ringPos int
	ringLen int

	limiter *rateLimiter

	teamsMu sync.Mutex
	teams   map[string]string // "namespace/name" -> peer group
	teamsAt time.Time
}

// NewA2AAuditHandler creates an A2AAuditHandler with the server's
// authentication configuration (used only for the user GET path; mesh tokens
// are always authenticated with a mesh-audience TokenReview).
func NewA2AAuditHandler(k8sClient client.Client, clientset kubernetes.Interface, authConfig authmiddleware.AuthConfig) *A2AAuditHandler {
	return &A2AAuditHandler{
		k8sClient:  k8sClient,
		clientset:  clientset,
		authConfig: authConfig,
		ring:       make([]types.A2AAuditEntry, auditRingCapacity),
		limiter:    newRateLimiter(auditRateLimitBatches, auditRateLimitWindow),
		teams:      map[string]string{},
	}
}

// isAuditEnabled returns true when KubeadpConfig "cluster" has
// spec.a2a.audit.enabled set to true. Default is false.
func (h *A2AAuditHandler) isAuditEnabled(ctx context.Context) bool {
	if h.k8sClient == nil {
		return false
	}
	var cfg kubeadpv1alpha1.KubeadpConfig
	if err := h.k8sClient.Get(ctx, client.ObjectKey{Name: "cluster"}, &cfg); err != nil {
		return false
	}
	return cfg.Spec.A2A != nil && cfg.Spec.A2A.Audit != nil && cfg.Spec.A2A.Audit.Enabled
}

// PostAudit ingests one audit batch from a mesh daemon.
func (h *A2AAuditHandler) PostAudit(w http.ResponseWriter, r *http.Request) {
	sender, status, err := h.meshAuthenticate(r)
	if err != nil {
		// API failure; no response was written yet.
		writeK8sError(w, "Failed to authenticate mesh token", err)
		a2a.RecordDenied("unauthenticated", bestEffortNamespace(sender))
		return
	}
	if status != http.StatusOK {
		if status == http.StatusForbidden {
			writeJSONError(w, http.StatusForbidden, "forbidden")
		} else {
			a2a.RecordDenied("unauthenticated", bestEffortNamespace(sender))
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		}
		return
	}

	if !h.limiter.allow(sender.Namespace+"/"+sender.Agent, time.Now()) {
		a2a.RecordDenied("rate_limited", sender.Namespace)
		writeError(w, http.StatusTooManyRequests, "Rate limited", "too many audit batches; slow down")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxAuditBodyBytes)
	var req types.A2AAuditIngestRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "Batch too large", fmt.Sprintf("audit batch body exceeds %d bytes", maxAuditBodyBytes))
			return
		}
		writeError(w, http.StatusBadRequest, "Invalid batch", err.Error())
		return
	}
	if len(req.Rows) > maxAuditBatchRows {
		writeError(w, http.StatusBadRequest, "Batch too large", fmt.Sprintf("audit batch carries %d rows, at most %d are accepted", len(req.Rows), maxAuditBatchRows))
		return
	}

	if !h.isAuditEnabled(r.Context()) {
		writeJSON(w, http.StatusAccepted, types.A2AAuditIngestResponse{Accepted: 0})
		return
	}

	accepted := h.ingest(r, sender, req.Rows)
	writeJSON(w, http.StatusAccepted, types.A2AAuditIngestResponse{Accepted: accepted})
}

// GetAudit returns the bounded audit ring, newest first, scoped to what the
// caller may read.
func (h *A2AAuditHandler) GetAudit(w http.ResponseWriter, r *http.Request) {
	scope, err := h.authorizeRead(w, r)
	if err != nil {
		// authorizeRead already wrote the error response.
		return
	}

	namespaceFilter := r.URL.Query().Get("namespace")
	limit := auditQueryDefaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		var parsed int
		if _, err := fmt.Sscanf(raw, "%d", &parsed); err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, "Invalid limit", "limit must be a non-negative integer")
			return
		}
		limit = parsed
	}
	if limit > auditQueryMaxLimit {
		limit = auditQueryMaxLimit
	}

	if !h.isAuditEnabled(r.Context()) {
		writeJSON(w, http.StatusOK, types.A2AAuditQueryResponse{
			Rows:    []types.A2AAuditEntry{},
			Enabled: false,
		})
		return
	}

	rows, total := h.query(scope, namespaceFilter, limit)
	writeJSON(w, http.StatusOK, types.A2AAuditQueryResponse{Rows: rows, Total: total, Truncated: total > len(rows), Enabled: true})
}

// ingest appends a batch to the ring (drop-oldest), exports the per-message
// metrics and records Kubernetes Events for denial/revocation rows. It
// returns how many rows were accepted.
func (h *A2AAuditHandler) ingest(r *http.Request, sender auditSender, rows []types.A2AAuditEntry) int {
	now := time.Now()
	fromTeam := sender.PeerGroup
	if fromTeam == "" {
		fromTeam = "unknown"
	}
	teams := h.peerGroups(r)

	accepted := 0
	h.mu.Lock()
	for i := range rows {
		row := &rows[i]
		if row.Timestamp <= 0 {
			row.Timestamp = now.Unix()
		}
		row.Namespace = sender.Namespace
		row.Reason = a2a.BoundedReason(row.Reason)
		if row.Reason == "none" {
			row.Reason = ""
		}
		toTeam := teams[h.teamKey(sender.Namespace, row.ToAgentID)]
		h.ring[h.ringPos] = *row
		h.ringPos = (h.ringPos + 1) % auditRingCapacity
		if h.ringLen < auditRingCapacity {
			h.ringLen++
		}
		a2a.RecordMessage(fromTeam, toTeam, row.Outcome, row.Reason)
		if denialReason(*row) != "" {
			a2a.RecordDenied(denialReason(*row), sender.Namespace)
		}
		accepted++
	}
	h.mu.Unlock()

	h.recordDenialEvents(r, sender, rows)
	return accepted
}

// denialReason names the enforcement refusal behind a row: an explicit reason
// from the daemon, or the outcome vocabulary's "rejected" ("refused after
// authorization", SPEC §7.15), which is a denial with an unspecified reason.
func denialReason(row types.A2AAuditEntry) string {
	if row.Reason != "" {
		return row.Reason
	}
	if row.Outcome == "rejected" {
		return "policy_denied"
	}
	return ""
}

// query returns the matching ring entries newest first, bounded by limit, plus
// the total number of matching entries.
func (h *A2AAuditHandler) query(scope *readScope, namespaceFilter string, limit int) ([]types.A2AAuditEntry, int) {
	h.mu.Lock()
	defer h.mu.Unlock()

	rows := make([]types.A2AAuditEntry, 0, min(limit, h.ringLen))
	total := 0
	// Walk the ring from the newest slot backwards.
	for i := 0; i < h.ringLen; i++ {
		pos := (h.ringPos - 1 - i + auditRingCapacity) % auditRingCapacity
		row := h.ring[pos]
		if !scope.allows(row.Namespace) {
			continue
		}
		if namespaceFilter != "" && row.Namespace != namespaceFilter {
			continue
		}
		total++
		if len(rows) < limit {
			rows = append(rows, row)
		}
	}
	return rows, total
}

// peerGroups returns the "namespace/name" -> peer group map used for the
// to_team metric label, cached for auditTeamCacheTTL.
func (h *A2AAuditHandler) peerGroups(r *http.Request) map[string]string {
	h.teamsMu.Lock()
	defer h.teamsMu.Unlock()
	if time.Since(h.teamsAt) < auditTeamCacheTTL {
		return h.teams
	}
	var agentList kubeadpv1alpha1.AgentList
	if err := h.k8sClient.List(r.Context(), &agentList); err != nil {
		return h.teams
	}
	teams := make(map[string]string, len(agentList.Items))
	for i := range agentList.Items {
		agent := &agentList.Items[i]
		teams[h.teamKey(agent.Namespace, agent.Name)] = agentTeamName(agent)
	}
	h.teams = teams
	h.teamsAt = time.Now()
	return h.teams
}

// teamKey builds the peer-group cache key for an agent reference. Recipients
// are usually plain agent names (resolved in the sender's namespace first).
func (h *A2AAuditHandler) teamKey(namespace, agentID string) string {
	if strings.Contains(agentID, "/") {
		return agentID
	}
	return namespace + "/" + agentID
}

// recordDenialEvents creates Kubernetes Events on the sender Agent for
// denial/revocation rows of the batch, deduplicated per (event reason,
// recipient) and capped per batch so a flood of denials cannot flood the API.
func (h *A2AAuditHandler) recordDenialEvents(r *http.Request, sender auditSender, rows []types.A2AAuditEntry) {
	seen := make(map[string]bool, len(rows))
	created := 0
	for _, row := range rows {
		reason := denialReason(row)
		if reason == "" {
			continue
		}
		eventReason := "A2ADenied"
		if reason == "token_revoked" {
			eventReason = "A2ARevoked"
		}
		key := eventReason + "/" + row.ToAgentID + "/" + reason
		if seen[key] || created >= maxAuditEventsPerBatch {
			continue
		}
		seen[key] = true
		created++
		event := &corev1.Event{
			ObjectMeta: metav1.ObjectMeta{
				Name:      fmt.Sprintf("a2a-audit.%x.%s", row.Timestamp, shortEventHash(key)),
				Namespace: sender.Namespace,
			},
			InvolvedObject: corev1.ObjectReference{
				Kind:      "Agent",
				Namespace: sender.Namespace,
				Name:      sender.Agent,
			},
			Reason:         eventReason,
			Message:        fmt.Sprintf("A2A message %s from agent %s: %s (%s)", row.Outcome, sender.Agent, reason, row.ToAgentID),
			Type:           corev1.EventTypeWarning,
			Count:          1,
			Source:         corev1.EventSource{Component: "kubeadp-operator"},
			FirstTimestamp: metav1.Time{Time: time.Unix(row.Timestamp, 0)},
			LastTimestamp:  metav1.Time{Time: time.Unix(row.Timestamp, 0)},
		}
		if _, err := h.clientset.CoreV1().Events(sender.Namespace).Create(r.Context(), event, metav1.CreateOptions{}); err != nil {
			// Events are best-effort (the audit row is already recorded);
			// a duplicate name or API hiccup must not fail the batch.
			continue
		}
	}
}

// readScope is what a GET caller may see: either the whole ring or a set of
// namespaces.
type readScope struct {
	clusterWide bool
	namespaces  map[string]bool
}

func (s *readScope) allows(namespace string) bool {
	if s == nil || s.clusterWide {
		return true
	}
	return s.namespaces[namespace]
}

// authorizeRead authenticates a GET caller and computes its read scope. A
// mesh token sees its own namespace; a user token needs agents "get" on the
// "a2a/audit" subresource (cluster-wide, or per namespace: only the
// namespaces the caller may read are returned).
func (h *A2AAuditHandler) authorizeRead(w http.ResponseWriter, r *http.Request) (*readScope, error) {
	token := extractBearerToken(r.Header.Get("Authorization"))

	if token != "" {
		sender, status, err := h.meshAuthenticate(r)
		if err != nil {
			writeK8sError(w, "Failed to authenticate mesh token", err)
			return nil, err
		}
		if status == http.StatusOK {
			return &readScope{namespaces: map[string]bool{sender.Namespace: true}}, nil
		}
		// Not a usable mesh credential (including a mesh-audience token
		// outside an Agent pod): fall through to the user path.
	}

	if !h.authConfig.Enabled {
		return &readScope{clusterWide: true}, nil
	}

	if token == "" && h.authConfig.OIDC != nil {
		if raw, ok := h.authConfig.OIDC.CookieToken(r); ok {
			token = raw
		}
	}

	if token == "" {
		if !h.authConfig.AllowAnonymous {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return nil, errors.New("missing token")
		}
		return &readScope{clusterWide: true}, nil
	}

	userInfo, err := h.tokenReviewUser(r, token)
	if err != nil {
		if errors.Is(err, oidc.ErrNotAllowed) {
			writeError(w, http.StatusForbidden, "Forbidden", "This account is not allowed to use the dashboard")
			return nil, err
		}
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return nil, errors.New("invalid user token")
	}
	if userInfo == nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return nil, errors.New("invalid user token")
	}

	if h.userMayReadAudit(r, userInfo, "") {
		return &readScope{clusterWide: true}, nil
	}

	// Not cluster-wide: scope to the namespaces that host Agents (the audit
	// senders are Agents, so the sender-namespace universe is the Agent
	// namespace universe) that the caller may read. This stays independent of
	// the ring's current content: a namespace-scoped reader sees a stable
	// empty result, not a 403, when nothing has streamed yet.
	namespaces := h.namespaceUniverse(r)
	scope := &readScope{namespaces: map[string]bool{}}
	for _, namespace := range namespaces {
		if h.userMayReadAudit(r, userInfo, namespace) {
			scope.namespaces[namespace] = true
		}
	}
	if len(scope.namespaces) == 0 {
		writeError(w, http.StatusForbidden, "Forbidden", "missing permission get on agents/a2a/audit (kubeadp.io)")
		return nil, errors.New("forbidden")
	}
	return scope, nil
}

// namespaceUniverse returns the distinct namespaces that host Agents (the
// audit senders), falling back to the ring's namespaces when the Agent list
// fails. Bounded by the cluster's Agent namespaces.
func (h *A2AAuditHandler) namespaceUniverse(r *http.Request) []string {
	var agentList kubeadpv1alpha1.AgentList
	if err := h.k8sClient.List(r.Context(), &agentList); err == nil {
		seen := map[string]bool{}
		namespaces := make([]string, 0, len(seen))
		for i := range agentList.Items {
			if ns := agentList.Items[i].Namespace; ns != "" && !seen[ns] {
				seen[ns] = true
				namespaces = append(namespaces, ns)
			}
		}
		if len(namespaces) > 0 {
			return namespaces
		}
	}
	return h.ringNamespaces()
}

// ringNamespaces returns the distinct namespaces present in the audit ring.
func (h *A2AAuditHandler) ringNamespaces() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	seen := map[string]bool{}
	namespaces := make([]string, 0, len(seen))
	for i := 0; i < h.ringLen; i++ {
		pos := (h.ringPos - 1 - i + auditRingCapacity) % auditRingCapacity
		if ns := h.ring[pos].Namespace; ns != "" && !seen[ns] {
			seen[ns] = true
			namespaces = append(namespaces, ns)
		}
	}
	return namespaces
}

// userMayReadAudit authorizes a user caller with a SubjectAccessReview on
// kubeadp.io agents "get" on the "a2a/audit" subresource, cluster-wide (empty
// namespace) or in one namespace.
func (h *A2AAuditHandler) userMayReadAudit(r *http.Request, userInfo *authmiddleware.UserInfo, namespace string) bool {
	sar := &authzv1.SubjectAccessReview{
		Spec: authzv1.SubjectAccessReviewSpec{
			User:   userInfo.Username,
			UID:    userInfo.UID,
			Groups: userInfo.Groups,
			ResourceAttributes: &authzv1.ResourceAttributes{
				Verb:        "get",
				Group:       "kubeadp.io",
				Resource:    "agents",
				Subresource: "a2a/audit",
				Namespace:   namespace,
			},
		},
	}
	res, err := h.clientset.AuthorizationV1().SubjectAccessReviews().Create(r.Context(), sar, metav1.CreateOptions{})
	if err != nil {
		return false
	}
	return res.Status.Allowed
}

// meshAuthenticate verifies a kubeadp-mesh audience token and resolves it to
// the Agent that sent the request (TokenReview + pod -> Agent via the same
// labels the directory uses). It returns the sender, the HTTP status the
// caller should answer with, and an error for API failures:
//
//   - (sender, http.StatusOK, nil) — a valid mesh credential bound to an
//     Agent pod;
//   - (sender, http.StatusForbidden, nil) — a mesh-audience token that does
//     not resolve to an Agent pod (denial metric recorded, NO response
//     written yet);
//   - (sender, 0, nil) — not a usable mesh credential (no/wrong token); the
//     caller decides (401 for POST, user fallback for GET);
//   - (sender, 0, err) — a Kubernetes API failure; the caller writes the
//     error response.
//
// The sender is always derived from the token, never from the request body.
func (h *A2AAuditHandler) meshAuthenticate(r *http.Request) (sender auditSender, status int, err error) {
	token := extractBearerToken(r.Header.Get("Authorization"))
	if token == "" {
		return auditSender{}, 0, nil
	}

	tr := &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{
			Token:     token,
			Audiences: []string{a2a.DefaultMeshAudience},
		},
	}
	res, err := h.clientset.AuthenticationV1().TokenReviews().Create(r.Context(), tr, metav1.CreateOptions{})
	if err != nil {
		return auditSender{}, 0, err
	}
	if !res.Status.Authenticated || !slices.Contains(res.Status.Audiences, a2a.DefaultMeshAudience) {
		return auditSender{}, 0, nil
	}

	saNS, saName, ok := parseServiceAccountUsername(res.Status.User.Username)
	if !ok || saNS == "" || saName == "" {
		return auditSender{}, 0, nil
	}
	sender = auditSender{Namespace: saNS}

	podName := firstExtra(res.Status.User.Extra, meshTokenPodNameKey)
	if podName == "" {
		// Not pod-bound: no Agent identity can be derived.
		a2a.RecordDenied("unknown_principal", saNS)
		return sender, http.StatusForbidden, nil
	}
	podUID := firstExtra(res.Status.User.Extra, meshTokenPodUIDKey)

	var pod corev1.Pod
	if err := h.k8sClient.Get(r.Context(), client.ObjectKey{Namespace: saNS, Name: podName}, &pod); err != nil {
		if client.IgnoreNotFound(err) == nil {
			a2a.RecordDenied("unknown_principal", saNS)
			return sender, http.StatusForbidden, nil
		}
		return sender, 0, err
	}
	if podUID != "" && string(pod.UID) != podUID {
		a2a.RecordDenied("unknown_principal", saNS)
		return sender, http.StatusForbidden, nil
	}

	agentName := pod.Labels[agentLabelKey]
	if agentName == "" {
		// Job pods stream on behalf of their Agent; resolve through the Job
		// (kubeadp.io/job -> spec.agentRef).
		if jobName := pod.Labels[jobLabelKey]; jobName != "" {
			var job kubeadpv1alpha1.Job
			if err := h.k8sClient.Get(r.Context(), client.ObjectKey{Namespace: saNS, Name: jobName}, &job); err == nil && job.Spec.AgentRef != nil {
				agentName = job.Spec.AgentRef.Name
			}
		}
	}
	if agentName == "" {
		a2a.RecordDenied("unknown_principal", saNS)
		return sender, http.StatusForbidden, nil
	}

	var agent kubeadpv1alpha1.Agent
	if err := h.k8sClient.Get(r.Context(), client.ObjectKey{Namespace: saNS, Name: agentName}, &agent); err != nil {
		if client.IgnoreNotFound(err) == nil {
			a2a.RecordDenied("unknown_principal", saNS)
			return sender, http.StatusForbidden, nil
		}
		return sender, 0, err
	}
	sender.Agent = agent.Name
	sender.PeerGroup = agentTeamName(&agent)
	return sender, http.StatusOK, nil
}

// bestEffortNamespace returns the sender's namespace when one was derived,
// for denial metrics recorded before the token resolved to an Agent.
func bestEffortNamespace(sender auditSender) string {
	if sender.Namespace == "" {
		return "unknown"
	}
	return sender.Namespace
}

// tokenReviewUser authenticates a user bearer token (OIDC ID token when
// configured and handled by the OIDC authenticator, otherwise a Kubernetes
// TokenReview) and returns the user info, or nil if the token is invalid.
func (h *A2AAuditHandler) tokenReviewUser(r *http.Request, token string) (*authmiddleware.UserInfo, error) {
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

// shortEventHash derives a short hex digest of an event dedupe key so event
// names stay DNS-like and unique per (reason, recipient, denial reason).
func shortEventHash(key string) string {
	sum := fnv.New32a()
	_, _ = sum.Write([]byte(key))
	return fmt.Sprintf("%08x", sum.Sum32())
}
