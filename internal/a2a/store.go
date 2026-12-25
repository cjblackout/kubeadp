// Copyright Contributors to the kubeadp project

package a2a

import (
	"context"
	"maps"
	"sync"
	"time"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// bundleRebuildInterval bounds how often the store recompiles: a burst of
	// changes (a large rollout) coalesces into one rebuild at this cadence.
	bundleRebuildInterval = time.Second
	// bundleMaxAge bounds the age of a compiled bundle. An agent that still
	// polls the policy measures staleness from IssuedAt and refuses messages
	// after 15 minutes, so an unchanged mesh is recompiled well before that.
	bundleMaxAge = 5 * time.Minute
)

// BundleStore keeps the compiled policy bundle and the principal index and
// recompiles them only when an input that matters changed, a time-boxed rule
// expired or the bundle reached bundleMaxAge. Informer event handlers mark it
// dirty; the next request rebuilds from the reader (the informer cache), so a
// request without a change costs neither an API call nor a compilation. Safe
// for concurrent use. The returned bundle and index are shared: never modify
// them.
type BundleStore struct {
	mu          sync.Mutex
	bundle      *PolicyBundle
	index       *PrincipalIndex
	problems    []string
	body        []byte
	dirty       bool
	lastRebuild time.Time
	validUntil  time.Time

	// buildMu lets one request rebuild at a time.
	buildMu sync.Mutex
}

// NewBundleStore returns an empty store; the first request populates it.
func NewBundleStore() *BundleStore {
	return &BundleStore{dirty: true}
}

// MarkDirty records that an input of the bundle changed.
func (s *BundleStore) MarkDirty() {
	s.mu.Lock()
	s.dirty = true
	s.mu.Unlock()
}

// InputChanged reports whether an update of a mesh object can change the
// bundle: its spec, labels, deletion, or the phase or worker job id of a Job.
// Other status updates, by far the most frequent, are irrelevant.
func InputChanged(before, after any) bool {
	a, okA := before.(client.Object)
	b, okB := after.(client.Object)
	if !okA || !okB {
		return true
	}
	if a.GetUID() != b.GetUID() || a.GetGeneration() != b.GetGeneration() ||
		a.GetDeletionTimestamp().IsZero() != b.GetDeletionTimestamp().IsZero() ||
		!maps.Equal(a.GetLabels(), b.GetLabels()) {
		return true
	}
	ja, okA := before.(*kubeadpv1alpha1.Job)
	jb, okB := after.(*kubeadpv1alpha1.Job)
	return okA && okB && (ja.Status.Phase != jb.Status.Phase || ja.Status.JobID != jb.Status.JobID)
}

// Snapshot returns the bundle, the principal index and the compile problems of
// one compilation, so a caller evaluates policy and resolves principals against
// one consistent view of the mesh.
func (s *BundleStore) Snapshot(ctx context.Context, reader client.Reader, now time.Time) (*PolicyBundle, *PrincipalIndex, []string, error) {
	if s.needsRebuild(now) {
		if err := s.rebuild(ctx, reader, now); err != nil {
			return nil, nil, nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bundle, s.index, s.problems, nil
}

// Served returns the compiled bundle, its compile problems and the exact JSON
// body the policy endpoint serves for it. The body is computed once per rebuild
// and shared by every request, so serving an unchanged bundle costs neither a
// recompile nor a re-marshal of the whole bundle. The returned bundle and body
// are shared: never modify them.
func (s *BundleStore) Served(ctx context.Context, reader client.Reader, now time.Time) (*PolicyBundle, []string, []byte, error) {
	if s.needsRebuild(now) {
		if err := s.rebuild(ctx, reader, now); err != nil {
			return nil, nil, nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bundle, s.problems, s.body, nil
}

func (s *BundleStore) needsRebuild(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bundle == nil || !now.Before(s.validUntil) {
		return true
	}
	return s.dirty && now.Sub(s.lastRebuild) >= bundleRebuildInterval
}

func (s *BundleStore) rebuild(ctx context.Context, reader client.Reader, now time.Time) (err error) {
	s.buildMu.Lock()
	defer s.buildMu.Unlock()
	if !s.needsRebuild(now) {
		return nil // another request rebuilt it meanwhile
	}

	// The mark is cleared before listing: a change that arrives while the
	// inputs are read marks the store again instead of being erased.
	s.mu.Lock()
	s.dirty = false
	revision := now.UnixMilli()
	if s.bundle != nil && revision <= s.bundle.Revision {
		revision = s.bundle.Revision + 1
	}
	s.mu.Unlock()
	defer func() {
		if err != nil {
			s.MarkDirty()
		}
	}()

	var (
		agents   kubeadpv1alpha1.AgentList
		sessions kubeadpv1alpha1.AgentSessionList
		jobs     kubeadpv1alpha1.JobList
		teams    kubeadpv1alpha1.TeamList
		policies kubeadpv1alpha1.A2APolicyList
	)
	for _, list := range []client.ObjectList{&agents, &sessions, &jobs, &teams, &policies} {
		if err := reader.List(ctx, list); err != nil {
			return err
		}
	}

	// The revision is the time of the compilation, so it also grows across
	// restarts of the server: an agent refuses a bundle that goes backwards.
	bundle, problems := CompileBundle(agents.Items, sessions.Items, jobs.Items, teams.Items, policies.Items, BundleCompileOptions{
		Revision: revision,
		IssuedAt: now,
	})
	index := BuildPrincipalIndex(agents.Items, sessions.Items, jobs.Items)
	// The served body is stamped once here and reused by every request until the
	// next rebuild, so a polled, unchanged bundle is served without re-marshalling.
	servedBody, encErr := EncodeServedBundle(bundle)
	if encErr != nil {
		return encErr
	}
	validUntil := now.Add(bundleMaxAge)
	for i := range policies.Items {
		p := &policies.Items[i]
		for _, r := range p.Spec.Rules {
			if r.TTL == nil || p.CreationTimestamp.IsZero() {
				continue
			}
			if expiry := p.CreationTimestamp.Add(r.TTL.Duration); expiry.After(now) && expiry.Before(validUntil) {
				validUntil = expiry
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.bundle, s.index, s.problems, s.body = bundle, index, problems, servedBody
	s.lastRebuild, s.validUntil = now, validUntil
	return nil
}

// principalKey addresses a principal by namespace, kind and name regardless of
// its ServiceAccount subject.
type principalKey struct {
	namespace, kind, name string
}

// PrincipalIndex resolves a run or Agent by namespace, kind and name for the
// messages path, complementing the subject-keyed Principals of PolicyBundle.
type PrincipalIndex struct {
	byName  map[principalKey]Principal
	byJobID map[principalKey]Principal
}

// Resolve returns the live principal with the given namespace, kind and name.
// A job is also found by its worker job id; the name of a Job object wins.
func (idx *PrincipalIndex) Resolve(namespace, kind, name string) (Principal, bool) {
	key := principalKey{namespace, kind, name}
	if p, ok := idx.byName[key]; ok {
		return p, true
	}
	p, ok := idx.byJobID[key]
	return p, ok
}

// ResolveRunOf returns the live run of one Agent. The Agent names its jobs by
// worker job id, so here the id wins over the name of a Job object.
func (idx *PrincipalIndex) ResolveRunOf(namespace, agent, kind, name string) (Principal, bool) {
	key := principalKey{namespace, kind, name}
	for _, m := range []map[principalKey]Principal{idx.byJobID, idx.byName} {
		if p, ok := m[key]; ok && p.Agent == agent {
			return p, true
		}
	}
	return Principal{}, false
}

// BuildPrincipalIndex indexes the live mesh state by (namespace, kind, name).
// Unlike the bundle's subject-keyed map, this index also carries agents
// (Kind=agent), so the messages handler can resolve sender and target runs and
// their hosting agents by name. The index mirrors the bundle's revocation
// rules: a finished (Completed/Failed), deleting or suspended run cannot send
// or receive, so it is excluded and resolves to unknown_target.
func BuildPrincipalIndex(agents []kubeadpv1alpha1.Agent, sessions []kubeadpv1alpha1.AgentSession, jobs []kubeadpv1alpha1.Job) *PrincipalIndex {
	idx := &PrincipalIndex{byName: map[principalKey]Principal{}, byJobID: map[principalKey]Principal{}}

	agentsByKey := map[string]kubeadpv1alpha1.Agent{}
	for i := range agents {
		a := agents[i]
		agentsByKey[agentKey(a.Namespace, a.Name)] = a
	}

	put := func(p Principal) {
		idx.byName[principalKey{p.Namespace, string(p.Kind), p.Name}] = p
	}

	for i := range agents {
		a := agents[i]
		if a.Spec.Suspend || !a.DeletionTimestamp.IsZero() {
			continue
		}
		p := Principal{
			Name:           a.Name,
			Namespace:      a.Namespace,
			Kind:           PrincipalKindAgent,
			Agent:          a.Name,
			Hosts:          kubeadpv1alpha1.HostsStrings(a.EffectiveHosts()),
			ServiceAccount: AgentSAName(a.Name),
			Labels:         a.Labels,
		}
		if a.Spec.TeamRef != nil {
			p.Team = a.Spec.TeamRef.Name
		}
		put(p)
	}

	for i := range sessions {
		s := sessions[i]
		agent, ok := agentsByKey[agentKey(s.Namespace, s.Spec.AgentRef.Name)]
		if !ok || agent.Spec.Suspend || !agent.DeletionTimestamp.IsZero() || !s.DeletionTimestamp.IsZero() {
			continue
		}
		put(principalFor(PrincipalKindSession, s.Name, s.Namespace, agent, s.Labels))
	}

	for i := range jobs {
		j := jobs[i]
		if j.Spec.AgentRef == nil {
			continue
		}
		agent, ok := agentsByKey[agentKey(j.Namespace, j.Spec.AgentRef.Name)]
		if !ok || agent.Spec.Suspend || !agent.DeletionTimestamp.IsZero() {
			continue
		}
		if !j.DeletionTimestamp.IsZero() ||
			j.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted ||
			j.Status.Phase == kubeadpv1alpha1.JobPhaseFailed {
			continue
		}
		p := principalFor(PrincipalKindJob, j.Name, j.Namespace, agent, j.Labels)
		p.JobID = j.Status.JobID
		put(p)
		if p.JobID != "" {
			idx.byJobID[principalKey{p.Namespace, string(PrincipalKindJob), p.JobID}] = p
		}
	}

	return idx
}
