// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/logging"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// A2ACanMessageHandler serves GET /api/v1/namespaces/{namespace}/a2a/can-message:
// it answers the console question "Can A message B?" with the decision, the
// rule that decides and the reason. The answer is produced by the same policy
// bundle and the same a2a.Decide call that decides a real message
// (A2AMessagesHandler.PostMessage); it is never re-implemented in the caller.
//
// Both sides are resolved from one bundle snapshot, like the messages path: an
// agent by name, a session or job (of any agent) by its object name, a job
// also by its worker job id. A suspended, deleting or finished run resolves as
// unknown, mirroring what the messages path would refuse.
type A2ACanMessageHandler struct {
	cache client.Reader // informer cache: the mesh inputs
	store *a2a.BundleStore
	now   func() time.Time
}

// NewA2ACanMessageHandler creates a new A2ACanMessageHandler.
func NewA2ACanMessageHandler(cache client.Reader, store *a2a.BundleStore) *A2ACanMessageHandler {
	return &A2ACanMessageHandler{cache: cache, store: store, now: time.Now}
}

// canMessageKinds are the principal kinds a side of the question may have.
var canMessageKinds = map[string]bool{
	string(a2a.PrincipalKindAgent):   true,
	string(a2a.PrincipalKindSession): true,
	string(a2a.PrincipalKindJob):     true,
}

// canMessageActions are the policy actions the question may be asked about.
var canMessageActions = map[a2a.PolicyAction]bool{
	a2a.ActionSend:        true,
	a2a.ActionReply:       true,
	a2a.ActionReadTask:    true,
	a2a.ActionList:        true,
	a2a.ActionInterrupt:   true,
	a2a.ActionJobsStart:   true,
	a2a.ActionJobsControl: true,
}

// Get answers one "Can A message B?" question. Query parameters: from and to
// (names, required), fromKind and toKind (agent|session|job, default agent),
// toNamespace (default the namespace of the route, which is the sender's) and
// action (default send). Unknown senders or receivers are answered with allowed=false
// and the matching decision, not with an error, so the console can render the
// answer in place.
func (h *A2ACanMessageHandler) Get(w http.ResponseWriter, r *http.Request) {
	namespace := chi.URLParam(r, "namespace")
	q := r.URL.Query()

	fromName := q.Get("from")
	toName := q.Get("to")
	if fromName == "" || toName == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "the query parameters from and to are required")
		return
	}

	fromKind := q.Get("fromKind")
	if fromKind == "" {
		fromKind = string(a2a.PrincipalKindAgent)
	}
	toKind := q.Get("toKind")
	if toKind == "" {
		toKind = string(a2a.PrincipalKindAgent)
	}
	if !canMessageKinds[fromKind] || !canMessageKinds[toKind] {
		writeError(w, http.StatusBadRequest, "invalid_request", "fromKind and toKind must be one of agent, session, job")
		return
	}

	toNamespace := q.Get("toNamespace")
	if toNamespace == "" {
		toNamespace = namespace
	}

	action := a2a.ActionSend
	if raw := q.Get("action"); raw != "" {
		action = a2a.PolicyAction(raw)
		if !canMessageActions[action] {
			writeError(w, http.StatusBadRequest, "invalid_request", "unknown action "+raw)
			return
		}
	}

	// Policy and both sides come from one snapshot, a single view of the mesh.
	now := h.now()
	bundle, index, _, err := h.store.Snapshot(r.Context(), h.cache, now)
	if err != nil {
		if isCallerAbort(err) {
			logging.RequestLog(r, logging.LevelDebug, "a2a can-message request aborted", err)
			return
		}
		writeK8sError(w, "Failed to evaluate the messaging rules", err)
		return
	}

	from, fromOK := index.Resolve(namespace, fromKind, fromName)
	to, toOK := index.Resolve(toNamespace, toKind, toName)

	resp := types.A2ACanMessageResponse{
		From:   canMessageRef(namespace, fromKind, fromName, from, fromOK),
		To:     canMessageRef(toNamespace, toKind, toName, to, toOK),
		Action: string(action),
	}
	switch {
	case !fromOK:
		resp.Decision = "unknown_sender"
		resp.Reason = "The sender does not exist or is not running."
	case !toOK:
		resp.Decision = "unknown_receiver"
		resp.Reason = "The receiver does not exist or is not running."
	default:
		// The same evaluation the messages path performs for a real message:
		// hop 0, empty body, a running run.
		decision := a2a.Decide(bundle.Rules, from, to, action, a2a.RequestContext{
			Hop:   0,
			Size:  0,
			Time:  now,
			State: "running",
		})
		resp.Allowed = decision.Allow
		switch {
		case decision.Allow:
			resp.Decision = "allowed"
			resp.Rule = decision.MatchedRule
			resp.Reason = "Allowed by rule " + decision.MatchedRule + "."
		case decision.DenyingRule != "":
			resp.Decision = "denied_by_rule"
			resp.Rule = decision.DenyingRule
			resp.Reason = "Refused by rule " + decision.DenyingRule + "."
		default:
			resp.Decision = "denied_by_default"
			resp.Reason = "No rule allows this; everything that no rule allows is refused."
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// canMessageRef builds the run reference for one side of the answer, filling
// the hosting agent when the side resolved.
func canMessageRef(namespace, kind, name string, p a2a.Principal, ok bool) types.A2ARunRef {
	ref := types.A2ARunRef{Kind: kind, Name: name, Namespace: namespace}
	if ok {
		ref.Agent = p.Agent
	}
	return ref
}
