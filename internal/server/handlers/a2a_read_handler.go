// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// maxA2AReadRequestBodyBytes bounds the raw body of a read request.
const maxA2AReadRequestBodyBytes = 16 * 1024

// kubeadpMaxFetchBytes bounds the fetched tar archive body read from the worker
// (the worker caps it lower; this only guards the server's own buffering).
const kubeadpMaxFetchBytes = 24 << 20

// A2AReadHandler serves POST /api/v1/a2a/v1/read: a session or job of one Agent
// reads a job worktree (list, cat or fetch) of the same or another Agent. The
// server is the central authority, exactly like the messages route: it
// authenticates the calling Agent from its own credential, checks that the
// sending run belongs to it, resolves the target job, evaluates the read-task
// policy (unless a run reads its own worktree, which needs no rule), records an
// audit row and forwards the read to the target Agent's worker with the same
// size caps as the worker's own HTTP routes.
//
// Like the directory and messages routes this handler is mounted outside the
// /api/v1 auth chain: agents present their own kubeadp-mesh ServiceAccount
// token, which the handler verifies itself.
type A2AReadHandler struct {
	*a2aMeshAuth

	store  *a2a.BundleStore
	agents *rateLimiter
	runs   *rateLimiter
}

// NewA2AReadHandler creates an A2AReadHandler sharing the policy store, the
// mesh authentication and the audit ring with the other A2A routes.
func NewA2AReadHandler(cache, apiReader client.Reader, clusterDomain string, store *a2a.BundleStore, audit *A2AAuditHandler) *A2AReadHandler {
	return &A2AReadHandler{
		a2aMeshAuth: newA2AMeshAuth(cache, apiReader, clusterDomain, audit),
		store:       store,
		agents:      newRateLimiter(a2aAgentRateLimit, a2aRateWindow),
		runs:        newRateLimiter(a2aRunRateLimit, a2aRateWindow),
	}
}

// PostRead handles POST /api/v1/a2a/v1/read.
func (h *A2AReadHandler) PostRead(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, http.StatusTooManyRequests, "rate_limited", "this agent reads too many worktrees; slow down")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxA2AReadRequestBodyBytes)
	var req types.A2AReadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "the read request exceeds the size limit")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "the read request is not valid JSON")
		return
	}
	if err := h.validateRequest(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	// Policy and both runs come from one snapshot, a single view of the mesh.
	bundle, index, _, err := h.store.Snapshot(ctx, h.cache, now)
	if err != nil {
		logging.RequestFail(r, logging.LevelError, "a2a policy snapshot", "failed to compile the a2a policy", err)
		writeK8sError(w, "Failed to resolve A2A targets", err)
		return
	}
	from, ok := index.ResolveRunOf(sender.Namespace, sender.Agent, req.From.Kind, req.From.Name)
	if !ok {
		a2a.RecordDenied("unknown_principal", sender.Namespace)
		writeError(w, http.StatusNotFound, "unknown_target", "the sending run does not belong to this agent")
		return
	}
	to, ok := index.Resolve(req.Target.Namespace, req.Target.Kind, req.Target.Name)
	if !ok || to.Agent != req.Target.Agent {
		writeError(w, http.StatusNotFound, "unknown_target", "the target job does not exist or is finished")
		return
	}

	// The per-run rate limit applies to every read, before the policy decision.
	if !h.runs.allow("from:"+runKey(from), now) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "this run reads too many worktrees; slow down")
		return
	}

	// A run may read its own worktree without a rule; any other read is
	// governed by the read-task policy.
	if runKey(from) != runKey(to) {
		decision := a2a.Decide(bundle.Rules, from, to, a2a.ActionReadTask, a2a.RequestContext{
			Time:  now,
			State: "running",
		})
		if !decision.Allow {
			h.recordAudit(ctx, from, to, &req, "rejected", "policy_denied", decision.DenyingRule, 0)
			writeError(w, http.StatusForbidden, "policy_denied", "the policy does not allow this read")
			return
		}
	}

	content, size, err := h.read(ctx, from, to, &req, now)
	if err != nil {
		status, code, message := readError(err)
		h.recordAudit(ctx, from, to, &req, "dropped", code, "", 0)
		writeError(w, status, code, message)
		return
	}
	h.recordAudit(ctx, from, to, &req, "delivered", "", "", size)
	writeJSON(w, http.StatusOK, types.A2AReadResponse{Content: content})
}

// authenticate verifies the token of the calling Agent; the shared
// implementation is in a2a_mesh_auth.go (used by both the messages and read
// handlers).

func (h *A2AReadHandler) validateRequest(req *types.A2AReadRequest) error {
	if req.From.Kind != "session" && req.From.Kind != "job" {
		return errors.New("from.kind must be session or job")
	}
	if req.From.Name == "" {
		return errors.New("from.name is required")
	}
	if req.Target.Namespace == "" {
		return errors.New("target.namespace is required")
	}
	if req.Target.Agent == "" {
		return errors.New("target.agent is required")
	}
	if req.Target.Kind != "job" {
		return errors.New("target.kind must be job")
	}
	if req.Target.Name == "" {
		return errors.New("target.name is required")
	}
	switch req.Operation {
	case "files":
	case "cat":
		if req.Path == nil || *req.Path == "" {
			return errors.New("cat requires a `path` argument")
		}
	case "fetch":
	default:
		return errors.New("operation must be files, cat or fetch")
	}
	return nil
}

// read performs the actual read against the target Agent's worker, returning
// the JSON content for the client and the size of the read for the audit.
func (h *A2AReadHandler) read(ctx context.Context, from, to a2a.Principal, req *types.A2AReadRequest, now time.Time) (any, int64, error) {
	ctx, cancel := context.WithTimeout(ctx, a2aDeliveryTimeout)
	defer cancel()
	var content any
	var size int64
	err := h.withWorker(ctx, to, now, func(worker *kubeadp.Client) error {
		var err error
		content, size, err = readWorktree(ctx, worker, workerName(to), req)
		return err
	})
	return content, size, err
}

func readWorktree(ctx context.Context, worker *kubeadp.Client, jobID string, req *types.A2AReadRequest) (any, int64, error) {
	switch req.Operation {
	case "files":
		path := ""
		if req.Path != nil {
			path = *req.Path
		}
		entries, err := worker.Files(ctx, jobID, path, nil)
		if err != nil {
			return nil, 0, err
		}
		content := map[string]any{"path": path, "entries": entries}
		b, _ := json.Marshal(content)
		return content, int64(len(b)), nil
	case "cat":
		content, err := worker.Cat(ctx, jobID, *req.Path, "", nil)
		if err != nil {
			return nil, 0, err
		}
		out := map[string]any{"path": *req.Path, "content": content}
		b, _ := json.Marshal(out)
		return out, int64(len(b)), nil
	case "fetch":
		body, masked, err := worker.Fetch(ctx, jobID, req.Paths)
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = body.Close() }()
		// Read cap+1 bytes so an over-cap archive fails loudly instead of
		// being silently cut by the reader.
		tar, err := io.ReadAll(io.LimitReader(body, kubeadpMaxFetchBytes+1))
		if err != nil {
			return nil, 0, err
		}
		if len(tar) > kubeadpMaxFetchBytes {
			return nil, 0, &kubeadp.APIError{
				Status:  http.StatusRequestEntityTooLarge,
				Code:    "too_large",
				Message: fmt.Sprintf("the archive exceeds the %d MiB limit", kubeadpMaxFetchBytes>>20),
			}
		}
		content := map[string]any{
			"archive":        base64.RawURLEncoding.EncodeToString(tar),
			"omitted_masked": masked,
			"total_bytes":    len(tar),
		}
		return content, int64(len(tar)), nil
	default:
		return nil, 0, errors.New("operation must be files, cat or fetch")
	}
}

// recordAudit writes one metadata-only audit row per read, never the content.
func (h *A2AReadHandler) recordAudit(ctx context.Context, from, to a2a.Principal, req *types.A2AReadRequest, outcome, reason, rule string, size int64) {
	ref := func(p a2a.Principal) types.A2ARunRef {
		return types.A2ARunRef{Kind: string(p.Kind), Name: p.Name, Agent: p.Agent, Namespace: p.Namespace}
	}
	h.audit.appendAudit(ctx, types.A2AAuditEntry{
		Timestamp:   h.now().Unix(),
		FromAgentID: from.Agent,
		ToAgentID:   to.Agent,
		FromRun:     ref(from),
		ToRun:       ref(to),
		MessageID:   "read:" + req.Operation,
		MessageSize: size,
		Channel:     "server",
		Outcome:     outcome,
		Reason:      reason,
		Rule:        rule,
		Namespace:   from.Namespace,
	}, from.Team, to.Team)
}

// readError maps a failed read to the HTTP status, code and message the caller
// receives. A worker error about the request (a 404 for a missing path or
// worktree, a 400 for a path escape or an over-cap file) is passed through so
// its code reaches the caller; anything about the target agent or its auth (401,
// 403, a 5xx) is target_unreachable; an unknown job stays unknown_target.
func readError(err error) (int, string, string) {
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusServiceUnavailable, "target_unreachable", "the target agent did not answer in time"
	}
	var apiErr *kubeadp.APIError
	if errors.As(err, &apiErr) {
		code := strings.TrimSpace(apiErr.Code)
		msg := strings.TrimSpace(apiErr.Message)
		if apiErr.Status == http.StatusNotFound && (code == "" || code == "not_found" || code == "job_not_found") {
			return http.StatusNotFound, "unknown_target", "the target job does not exist on the receiving agent"
		}
		if apiErr.Status >= 400 && apiErr.Status < 500 && apiErr.Status != http.StatusUnauthorized && apiErr.Status != http.StatusForbidden {
			if msg == "" {
				msg = "the worker refused the read"
			}
			if code == "" {
				code = "invalid_request"
			}
			return apiErr.Status, code, msg
		}
	}
	switch {
	case errors.As(err, &apiErr):
		return http.StatusServiceUnavailable, "target_unreachable", "the target agent refused the read"
	default:
		return http.StatusServiceUnavailable, "target_unreachable", "the target agent cannot be reached"
	}
}
