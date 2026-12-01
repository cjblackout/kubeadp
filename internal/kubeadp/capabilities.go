// Copyright Contributors to the kubeadp project

package kubeadp

import "context"

// FeatureSessionsApply is the daemon feature flag for declarative live session apply.
const FeatureSessionsApply = "sessions.apply"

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
