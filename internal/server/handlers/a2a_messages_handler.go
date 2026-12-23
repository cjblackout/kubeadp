// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// A2A message limits (SPEC §7): the ingress text cap leaves headroom for the
// framing fields, and a message may traverse at most MaxA2AHop hops.
const (
	// MaxA2AMessageTextBytes is the maximum size of the message text (the
	// 8192-byte message cap minus the framing the receiver adds).
	MaxA2AMessageTextBytes = 7536
	// MaxA2AHop is the hop count at which a message is no longer relayed.
	MaxA2AHop = 4
	// maxA2ARequestBodyBytes bounds the raw request body; the text may be
	// JSON-escaped, so it allows headroom over the text cap.
	maxA2ARequestBodyBytes = MaxA2AMessageTextBytes + 4096

	// Messages per minute of one sending run, of one receiving run, and of one
	// Agent as a whole (checked before the body is read).
	a2aRunRateLimit   = 30
	a2aAgentRateLimit = 300
	a2aRateWindow     = time.Minute

	// a2aDeliveryTimeout bounds one delivery to the receiving Agent.
	a2aDeliveryTimeout = 10 * time.Second
	// a2aLookupTTL bounds how long a verified sender token and the connection
	// data of a receiving Agent are reused.
	a2aLookupTTL = time.Minute
	// a2aLookupMax bounds the number of entries of each lookup cache.
	a2aLookupMax = 10000
	// a2aMessageIDTTL is how long a handled message id is refused.
	a2aMessageIDTTL = 10 * time.Minute
)

// ttlCache is a bounded in-memory map whose entries expire. When it is full
// and nothing has expired, the entry with the earliest expiry is evicted to
// make room, so a stored key is always findable again.
type ttlCache[V any] struct {
	mu      sync.Mutex
	max     int
	entries map[string]ttlEntry[V]
	sweepAt time.Time
}

type ttlEntry[V any] struct {
	value   V
	expires time.Time
}

func newTTLCache[V any](max int) *ttlCache[V] {
	return &ttlCache[V]{max: max, entries: map[string]ttlEntry[V]{}}
}

func (c *ttlCache[V]) get(key string, now time.Time) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || !now.Before(e.expires) {
		var zero V
		return zero, false
	}
	return e.value, true
}

func (c *ttlCache[V]) put(key string, value V, now, expires time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(key, value, now, expires)
}

// add stores the entry unless a live one exists, and reports whether it did.
func (c *ttlCache[V]) add(key string, value V, now, expires time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && now.Before(e.expires) {
		return false
	}
	c.putLocked(key, value, now, expires)
	return true
}

func (c *ttlCache[V]) putLocked(key string, value V, now, expires time.Time) {
	if c.max <= 0 {
		return
	}
	if now.After(c.sweepAt) || len(c.entries) >= c.max {
		for k, e := range c.entries {
			if !now.Before(e.expires) {
				delete(c.entries, k)
			}
		}
		c.sweepAt = now.Add(time.Minute)
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= c.max {
		oldest := ""
		var oldestExpiry time.Time
		for k, e := range c.entries {
			if oldest == "" || e.expires.Before(oldestExpiry) {
				oldest, oldestExpiry = k, e.expires
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = ttlEntry[V]{value: value, expires: expires}
}

func (c *ttlCache[V]) drop(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

// A2AMessagesHandler serves POST /api/v1/a2a/v1/messages: a session or job of
// one Agent sends a message to a session or job of another Agent. The server is
// the central authority. It authenticates the calling Agent from its own
// credential, checks that the sending run belongs to it, resolves the receiving
// run, evaluates the policy, records an audit row and delivers the message to
// the receiving Agent.
//
// Like the directory and policy routes this handler is mounted outside the
// /api/v1 auth chain: agents present their own kubeadp-mesh ServiceAccount
// token, which the handler verifies itself.
type A2AMessagesHandler struct {
	cache         client.Reader // informer cache: Agents and the mesh inputs
	apiReader     client.Reader // point reads of Secrets, never cached as objects
	clusterDomain string
	now           func() time.Time

	store   *a2a.BundleStore
	audit   *A2AAuditHandler
	agents  *rateLimiter
	runs    *rateLimiter
	handled *ttlCache[struct{}]
	senders *ttlCache[auditSender]
	workers *ttlCache[*kubeadp.Client]
}

// NewA2AMessagesHandler creates an A2AMessagesHandler. store and audit are the
// instances shared with the policy and audit routes, so there is one policy
// compilation and one audit ring.
func NewA2AMessagesHandler(cache, apiReader client.Reader, clusterDomain string, store *a2a.BundleStore, audit *A2AAuditHandler) *A2AMessagesHandler {
	return &A2AMessagesHandler{
		cache:         cache,
		apiReader:     apiReader,
		clusterDomain: clusterDomain,
		now:           time.Now,
		store:         store,
		audit:         audit,
		agents:        newRateLimiter(a2aAgentRateLimit, a2aRateWindow),
		runs:          newRateLimiter(a2aRunRateLimit, a2aRateWindow),
		handled:       newTTLCache[struct{}](1 << 17),
		senders:       newTTLCache[auditSender](a2aLookupMax),
		workers:       newTTLCache[*kubeadp.Client](a2aLookupMax),
	}
}

// PostMessage handles POST /api/v1/a2a/v1/messages.
func (h *A2AMessagesHandler) PostMessage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := h.now()
	sender, status, err := h.authenticate(r, now)
	if err != nil {
		writeK8sError(w, "Failed to authenticate mesh token", err)
		return
	}
	switch status {
	case http.StatusOK:
	case http.StatusForbidden: // already counted as unknown_principal
		writeError(w, http.StatusForbidden, "forbidden", "the token does not belong to an agent")
		return
	default:
		a2a.RecordDenied("unauthenticated", bestEffortNamespace(sender))
		writeError(w, http.StatusUnauthorized, "unauthorized", "a valid agent token is required")
		return
	}
	if !h.agents.allow(sender.Namespace+"/"+sender.Agent, now) {
		h.refuse(w, sender, http.StatusTooManyRequests, "rate_limited", "this agent sends too many messages; slow down")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxA2ARequestBodyBytes)
	var req types.A2APostMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "the message exceeds the size limit")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "the message is not valid JSON")
		return
	}
	if err := h.validateRequest(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if len(req.Text) > MaxA2AMessageTextBytes {
		h.refuse(w, sender, http.StatusRequestEntityTooLarge, "too_large", "the message text exceeds the size limit")
		return
	}
	if req.Hop >= MaxA2AHop {
		h.refuse(w, sender, http.StatusForbidden, "hop_limit", "the message has reached the hop limit")
		return
	}

	// Policy and both runs come from one snapshot, a single view of the mesh.
	bundle, index, _, err := h.store.Snapshot(ctx, h.cache, now)
	if err != nil {
		if isCallerAbort(err) {
			slog.Debug("a2a message request aborted", "error", err)
			return
		}
		slog.Error("failed to compile the a2a policy", "error", err)
		writeK8sError(w, "Failed to resolve A2A targets", err)
		return
	}
	from, ok := index.ResolveRunOf(sender.Namespace, sender.Agent, req.From.Kind, req.From.Name)
	if !ok {
		a2a.RecordDenied("unknown_principal", sender.Namespace)
		writeError(w, http.StatusNotFound, "unknown_target", "the sending run does not belong to this agent")
		return
	}
	if !h.runs.allow("from:"+runKey(from), now) {
		h.refuse(w, sender, http.StatusTooManyRequests, "rate_limited", "this run sends too many messages; slow down")
		return
	}
	to, ok := index.Resolve(req.To.Namespace, req.To.Kind, req.To.Name)
	if !ok || to.Agent != req.To.Agent {
		writeError(w, http.StatusNotFound, "unknown_target", "the receiving run does not exist or is finished")
		return
	}

	decision := a2a.Decide(bundle.Rules, from, to, a2a.ActionSend, a2a.RequestContext{
		Hop:   req.Hop,
		Size:  int64(len(req.Text)),
		Time:  now,
		State: "running",
	})
	if !decision.Allow {
		h.recordAudit(ctx, from, to, &req, "rejected", "policy_denied", decision.DenyingRule)
		writeError(w, http.StatusForbidden, "policy_denied", "the policy does not allow this message")
		return
	}
	// Counted after the policy: a run that may not write to the receiver cannot
	// use up its share.
	if !h.runs.allow("to:"+runKey(to), now) {
		h.recordAudit(ctx, from, to, &req, "rejected", "rate_limited", "")
		writeError(w, http.StatusTooManyRequests, "rate_limited", "the receiving run gets too many messages; slow down")
		return
	}

	// The id is taken until the delivery settles, so a parallel request with
	// the same id is refused; a failed delivery frees it for a retry. The
	// receiving inbox refuses a known id too, so an entry per replica is enough.
	id := sender.Namespace + "/" + sender.Agent + "/" + req.MessageID
	if !h.handled.add(id, struct{}{}, now, now.Add(a2aMessageIDTTL)) {
		writeError(w, http.StatusConflict, "duplicate", "a message with this id was already handled")
		return
	}
	delivery, err := h.deliver(ctx, from, to, &req, now)
	if err != nil {
		if kubeadp.IsConflict(err) {
			// The receiver has the message from an earlier attempt.
			writeError(w, http.StatusConflict, "duplicate", "a message with this id was already handled")
			return
		}
		h.handled.drop(id)
		slog.Warn("a2a message not delivered", "from", runKey(from), "to", runKey(to), "messageId", req.MessageID, "error", err)
		h.recordAudit(ctx, from, to, &req, "dropped", "target_unreachable", "")
		if kubeadp.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "unknown_target", "the receiving agent does not run this session or job")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "target_unreachable", deliveryFailure(err))
		return
	}
	h.recordAudit(ctx, from, to, &req, delivery, "", decision.AllowingRule)
	writeJSON(w, http.StatusOK, types.A2APostMessageResponse{Delivered: true, Delivery: delivery})
}

// refuse counts and answers a refusal that has no resolved runs to audit.
func (h *A2AMessagesHandler) refuse(w http.ResponseWriter, sender auditSender, status int, code, message string) {
	reason := code
	if code == "too_large" {
		reason = "budget_exhausted"
	}
	a2a.RecordDenied(reason, sender.Namespace)
	writeError(w, status, code, message)
}

// authenticate verifies the token of the calling Agent. A verified token is
// remembered by its hash for at most a2aLookupTTL and never beyond its own
// expiry; that the Agent still exists is checked on every message.
func (h *A2AMessagesHandler) authenticate(r *http.Request, now time.Time) (auditSender, int, error) {
	token := extractBearerToken(r.Header.Get("Authorization"))
	if token == "" {
		return auditSender{}, 0, nil
	}
	sum := sha256.Sum256([]byte(token))
	key := string(sum[:])
	sender, ok := h.senders.get(key, now)
	if !ok {
		var status int
		var err error
		if sender, status, err = h.audit.meshAuthenticate(r); err != nil || status != http.StatusOK {
			return sender, status, err
		}
		expires := now.Add(a2aLookupTTL)
		if exp, ok := tokenExpiry(token); ok && exp.Before(expires) {
			expires = exp
		}
		h.senders.put(key, sender, now, expires)
	}
	var agent kubeadpv1alpha1.Agent
	err := h.cache.Get(r.Context(), client.ObjectKey{Namespace: sender.Namespace, Name: sender.Agent}, &agent)
	switch {
	case client.IgnoreNotFound(err) != nil:
		return sender, 0, err
	case err != nil || !agent.DeletionTimestamp.IsZero():
		a2a.RecordDenied("unknown_principal", sender.Namespace)
		return sender, http.StatusForbidden, nil
	}
	return sender, http.StatusOK, nil
}

// tokenExpiry reads the exp claim of a token that the API server has already
// verified.
func tokenExpiry(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp == 0 {
		return time.Time{}, false
	}
	return time.Unix(claims.Exp, 0), true
}

func (h *A2AMessagesHandler) validateRequest(req *types.A2APostMessageRequest) error {
	if req.MessageID == "" {
		return errors.New("messageId is required")
	}
	if len(req.MessageID) > 128 {
		return errors.New("messageId is too long")
	}
	if req.From.Kind != "session" && req.From.Kind != "job" {
		return errors.New("from.kind must be session or job")
	}
	if req.From.Name == "" {
		return errors.New("from.name is required")
	}
	if req.To.Namespace == "" {
		return errors.New("to.namespace is required")
	}
	if req.To.Agent == "" {
		return errors.New("to.agent is required")
	}
	if req.To.Kind != "session" && req.To.Kind != "job" {
		return errors.New("to.kind must be session or job")
	}
	if req.To.Name == "" {
		return errors.New("to.name is required")
	}
	return nil
}

// runKey names a run in rate limits and logs.
func runKey(p a2a.Principal) string {
	return p.Namespace + "/" + p.Agent + "/" + string(p.Kind) + "/" + p.Name
}

// recordAudit writes one metadata-only audit row per message, never the text.
func (h *A2AMessagesHandler) recordAudit(ctx context.Context, from, to a2a.Principal, req *types.A2APostMessageRequest, outcome, reason, rule string) {
	ref := func(p a2a.Principal) types.A2ARunRef {
		return types.A2ARunRef{Kind: string(p.Kind), Name: p.Name, Agent: p.Agent, Namespace: p.Namespace}
	}
	h.audit.appendAudit(ctx, types.A2AAuditEntry{
		Timestamp:   h.now().Unix(),
		FromAgentID: from.Agent,
		ToAgentID:   to.Agent,
		FromRun:     ref(from),
		ToRun:       ref(to),
		MessageID:   req.MessageID,
		MessageSize: int64(len(req.Text)),
		Channel:     "server",
		Outcome:     outcome,
		Reason:      reason,
		Rule:        rule,
		Namespace:   from.Namespace,
	}, from.Team, to.Team)
}

// errDeliveryUnsupported means the receiving Agent cannot take messages.
var errDeliveryUnsupported = errors.New("the receiving agent does not support messages")

// deliveryFailure tells the sender why a delivery failed, without internals.
func deliveryFailure(err error) string {
	var apiErr *kubeadp.APIError
	switch {
	case errors.Is(err, errDeliveryUnsupported):
		return errDeliveryUnsupported.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "the receiving agent did not answer in time"
	case errors.As(err, &apiErr):
		return "the receiving agent refused the message"
	default:
		return "the receiving agent cannot be reached"
	}
}

// deliver hands the message to the receiving Agent. The body is built here from
// the verified runs, so the receiver can trust and address the sender; jobs are
// named by worker job id, the only name an Agent knows.
func (h *A2AMessagesHandler) deliver(ctx context.Context, from, to a2a.Principal, req *types.A2APostMessageRequest, now time.Time) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, a2aDeliveryTimeout)
	defer cancel()
	body := types.A2ADelivery{
		MessageID: req.MessageID,
		From:      types.A2ATarget{Namespace: from.Namespace, Agent: from.Agent, Kind: string(from.Kind), Name: workerName(from)},
		To:        types.A2ATarget{Namespace: to.Namespace, Agent: to.Agent, Kind: string(to.Kind), Name: workerName(to)},
		ContextID: req.ContextID,
		Text:      req.Text,
		Hop:       req.Hop,
	}
	key := to.Namespace + "/" + to.Agent
	for attempt := 0; ; attempt++ {
		worker, err := h.workerOf(ctx, to, now)
		if err != nil {
			return "", err
		}
		var resp types.A2APostMessageResponse
		_, err = worker.DeliverA2AMessage(ctx, &body, &resp)
		if err == nil && !resp.Delivered {
			return "", &kubeadp.APIError{Status: http.StatusOK, Message: "not delivered"}
		}
		if err == nil {
			return resp.Delivery, nil
		}
		// The address or token may have changed since it was looked up.
		h.workers.drop(key)
		if attempt > 0 || !kubeadp.IsUnauthorized(err) {
			return "", err
		}
	}
}

func workerName(p a2a.Principal) string {
	if p.JobID != "" {
		return p.JobID
	}
	return p.Name
}

// workerOf returns the client of an Agent that accepts messages.
func (h *A2AMessagesHandler) workerOf(ctx context.Context, to a2a.Principal, now time.Time) (*kubeadp.Client, error) {
	var agent kubeadpv1alpha1.Agent
	if err := h.cache.Get(ctx, client.ObjectKey{Namespace: to.Namespace, Name: to.Agent}, &agent); err != nil {
		return nil, fmt.Errorf("read agent: %w", err)
	}
	key := to.Namespace + "/" + to.Agent
	if worker, ok := h.workers.get(key, now); ok && worker.BaseURL == strings.TrimSuffix(agent.Status.URL, "/") {
		return worker, nil
	}
	if agent.Status.URL == "" {
		return nil, errors.New("the agent has no address yet")
	}
	if err := validateServerURL(agent.Status.URL, h.clusterDomain); err != nil {
		return nil, fmt.Errorf("invalid agent address: %w", err)
	}
	var secret corev1.Secret
	if err := h.apiReader.Get(ctx, client.ObjectKey{Namespace: to.Namespace, Name: controller.KubeadpSecretNameFor(&agent)}, &secret); err != nil {
		return nil, fmt.Errorf("read the agent's API token: %w", err)
	}
	worker, err := kubeadp.New(agent.Status.URL, string(secret.Data[controller.KubeadpAPITokenKey]), kubeadp.WithTimeout(a2aDeliveryTimeout))
	if err != nil {
		return nil, err
	}
	caps, err := worker.Capabilities(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the agent's capabilities: %w", err)
	}
	if !caps.Has(kubeadp.FeatureA2ADeliver) {
		return nil, errDeliveryUnsupported
	}
	h.workers.put(key, worker, now, now.Add(a2aLookupTTL))
	return worker, nil
}
