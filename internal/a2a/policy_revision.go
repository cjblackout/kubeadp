// Copyright Contributors to the kubeadp project

package a2a

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"sort"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// policyItem is the projected shape of one object used for the revision hash:
// name/namespace (to disambiguate) plus the raw spec (the only policy-relevant
// payload).
type policyItem struct {
	Metadata struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	Spec json.RawMessage `json:"spec,omitempty"`
}

func specRaw(spec any) json.RawMessage {
	b, err := json.Marshal(spec)
	if err != nil {
		return nil
	}
	return b
}

func itemFor(name, namespace string, spec any) policyItem {
	var it policyItem
	it.Metadata.Name = name
	it.Metadata.Namespace = namespace
	it.Spec = specRaw(spec)
	return it
}

// marshaledItems projects a typed list into a stable, name/namespace-sorted
// JSON array of policyItems. The order of a Kubernetes list result is not
// guaranteed, so objects are sorted by namespace then name before hashing to
// make the revision order-independent.
func marshaledItems[T any](items []T, project func(*T) policyItem) []byte {
	out := make([]policyItem, 0, len(items))
	for i := range items {
		out = append(out, project(&items[i]))
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Metadata.Namespace != out[b].Metadata.Namespace {
			return out[a].Metadata.Namespace < out[b].Metadata.Namespace
		}
		return out[a].Metadata.Name < out[b].Metadata.Name
	})
	b, _ := json.Marshal(out)
	return b
}

// BundleInputsRevision returns a deterministic revision that changes whenever
// any policy-relevant input changes. It is a hash over the specs of every
// Agent, AgentSession, Job, Team and A2APolicy: two compiles over identical
// state produce the same revision, so a daemon can cache with ?since=<rev> and
// expect 304 until state changes. The issuedAt clock is deliberately excluded
// (it would change on every compile and defeat caching); staleness is tracked
// separately via the maxStale window.
func BundleInputsRevision(
	agents []kubeadpv1alpha1.Agent,
	sessions []kubeadpv1alpha1.AgentSession,
	jobs []kubeadpv1alpha1.Job,
	teams []kubeadpv1alpha1.Team,
	policies []kubeadpv1alpha1.A2APolicy,
) int64 {
	h := sha256.New()
	for _, b := range [][]byte{
		marshaledItems(agents, func(a *kubeadpv1alpha1.Agent) policyItem {
			return itemFor(a.Name, a.Namespace, struct {
				Spec     *kubeadpv1alpha1.AgentSpec `json:"spec"`
				Labels   map[string]string          `json:"labels,omitempty"`
				Deleting bool                       `json:"deleting,omitempty"`
			}{Spec: &a.Spec, Labels: a.Labels, Deleting: !a.DeletionTimestamp.IsZero()})
		}),
		marshaledItems(sessions, func(s *kubeadpv1alpha1.AgentSession) policyItem {
			return itemFor(s.Name, s.Namespace, struct {
				Spec     *kubeadpv1alpha1.AgentSessionSpec `json:"spec"`
				Labels   map[string]string                 `json:"labels,omitempty"`
				Deleting bool                              `json:"deleting,omitempty"`
			}{Spec: &s.Spec, Labels: s.Labels, Deleting: !s.DeletionTimestamp.IsZero()})
		}),
		marshaledItems(jobs, func(j *kubeadpv1alpha1.Job) policyItem {
			return itemFor(j.Name, j.Namespace, struct {
				Spec     *kubeadpv1alpha1.JobSpec `json:"spec"`
				Labels   map[string]string        `json:"labels,omitempty"`
				Phase    kubeadpv1alpha1.JobPhase `json:"phase,omitempty"`
				JobID    string                   `json:"jobId,omitempty"`
				Deleting bool                     `json:"deleting,omitempty"`
			}{Spec: &j.Spec, Labels: j.Labels, Phase: j.Status.Phase, JobID: j.Status.JobID, Deleting: !j.DeletionTimestamp.IsZero()})
		}),
		marshaledItems(teams, func(t *kubeadpv1alpha1.Team) policyItem {
			return itemFor(t.Name, t.Namespace, &t.Spec)
		}),
		marshaledItems(policies, func(p *kubeadpv1alpha1.A2APolicy) policyItem {
			return itemFor(p.Name, p.Namespace, &p.Spec)
		}),
	} {
		h.Write(b)
	}
	sum := h.Sum(nil)
	return int64(binary.BigEndian.Uint64(sum[:8]))
}
