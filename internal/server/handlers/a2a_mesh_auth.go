// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// a2aMeshAuth holds the shared state of the A2A mesh control-plane handlers
// (messages and job worktree reads): the informer cache and point reads used to
// verify the calling Agent and to reach a receiving Agent's worker, together
// with the caches that make those lookups cheap. authenticate and workerOf are
// shared by both handlers so there is exactly one copy of their logic.
type a2aMeshAuth struct {
	cache         client.Reader // informer cache: Agents and the mesh inputs
	apiReader     client.Reader // point reads of Secrets, never cached as objects
	clusterDomain string
	now           func() time.Time

	audit   *A2AAuditHandler
	senders *ttlCache[auditSender]
	workers *ttlCache[*kubeadp.Client]
}

// newA2AMeshAuth creates the shared mesh state.
func newA2AMeshAuth(cache, apiReader client.Reader, clusterDomain string, audit *A2AAuditHandler) *a2aMeshAuth {
	return &a2aMeshAuth{
		cache:         cache,
		apiReader:     apiReader,
		clusterDomain: clusterDomain,
		now:           time.Now,
		audit:         audit,
		senders:       newTTLCache[auditSender](a2aLookupMax),
		workers:       newTTLCache[*kubeadp.Client](a2aLookupMax),
	}
}

// authenticate verifies the token of the calling Agent. A verified token is
// remembered by its hash for at most a2aLookupTTL and never beyond its own
// expiry; that the Agent still exists is checked on every request.
func (h *a2aMeshAuth) authenticate(r *http.Request, now time.Time) (auditSender, int, error) {
	token := ExtractBearerToken(r.Header.Get("Authorization"))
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

// withWorker calls the worker of an Agent. The address or token may have changed since it was
// cached: any failure drops the cached client, and a refused token is read again once.
func (h *a2aMeshAuth) withWorker(ctx context.Context, to a2a.Principal, now time.Time, call func(*kubeadp.Client) error) error {
	for attempt := 0; ; attempt++ {
		worker, err := h.workerOf(ctx, to, now)
		if err != nil {
			return err
		}
		if err = call(worker); err == nil {
			return nil
		}
		if kubeadp.IsUnauthorized(err) || !isRequestError(err) {
			h.workers.drop(to.Namespace + "/" + to.Agent)
		}
		if attempt > 0 || !kubeadp.IsUnauthorized(err) {
			return err
		}
	}
}

// isRequestError reports whether the worker answered and refused this one request.
func isRequestError(err error) bool {
	apiErr := &kubeadp.APIError{}
	return errors.As(err, &apiErr) && apiErr.Status < http.StatusInternalServerError
}

// workerOf returns the client of an Agent that runs the target principal,
// caching the connection for a2aLookupTTL.
func (h *a2aMeshAuth) workerOf(ctx context.Context, to a2a.Principal, now time.Time) (*kubeadp.Client, error) {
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
	h.workers.put(key, worker, now, now.Add(a2aLookupTTL))
	return worker, nil
}
