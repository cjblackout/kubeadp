// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"net/http"
)

// FeatureSessionsApply is the daemon feature flag for declarative live session apply.
const FeatureSessionsApply = "sessions.apply"

// FeatureA2ADeliver is the daemon feature flag for receiving A2A messages delivered by
// the server over POST /api/v1/a2a/deliver.
const FeatureA2ADeliver = "a2a.deliver"

// Has reports whether the capability response advertises the named feature.
func (r *CapabilitiesResponse) Has(feature string) bool {
	if r == nil {
		return false
	}
	for _, f := range r.Features {
		if f == feature {
			return true
		}
	}
	return false
}

// Features fetches the daemon's advertised feature flags from GET /api/v1/capabilities.
// Returns nil, nil when the daemon is an older version that omits "features".
func (c *Client) Features(ctx context.Context) ([]string, error) {
	caps, err := c.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	return caps.Features, nil
}

// DeliverA2AMessage delivers an A2A message to this agent's worker over
// POST /api/v1/a2a/deliver. The receiving agent must advertise the a2a.deliver
// feature. out, when non-nil, receives the response body (the delivery outcome,
// "queued" or "injected").
//
// The message body is passed opaquely: the kubeadp package is a lower layer
// than the server and does not depend on the server's message types.
func (c *Client) DeliverA2AMessage(ctx context.Context, body any, out any) (*http.Response, error) {
	return c.do(ctx, http.MethodPost, "/api/v1/a2a/deliver", nil, body, out)
}
