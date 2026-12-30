// Copyright Contributors to the kubeadp project

package a2a

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// This file compiles the operator's A2APolicy objects and the built-in team
// defaults into one policy bundle per the control-plane draft (SPEC §7.9
// GET /a2a/v1/policy, §7.16 revocation epoch and maxStale). Every daemon
// fetches the bundle for the ServiceAccount subjects it serves and evaluates
// it offline at the data-plane PEP.
//
// The bundle is trusted because the daemon pulls it over the authenticated,
// service-to-service operator HTTPS channel (architecture v2: there is no
// operator signing key). A daemon still checks the sha256 content hash of the
// body it received against the hash the operator computed, the revocation
// epoch (a bundle whose epoch is older than the last seen one is refused) and
// the maxStale window (a bundle older than maxStale fails new sends closed).
//
// Built-in team rules: a Team whose A2A communication is explicitly disabled
// ("spec.a2a.enabled: false") is compiled into deny rules that stop its members
// from sending, replying, reading tasks or listing each other in the directory,
// regardless of any allow rule. Every other decision is default-deny and is
// produced by the A2APolicy object rules (SPEC §7.6). These built-in rules
// appear in the compiled bundle so a daemon that only knows the bundle behaves
// correctly even without an A2APolicy object.

// PolicyBundle is the wire format of the compiled policy, shared with the Rust
// daemon (src/kubeadp-agent/src/core/a2a/policy.rs mirrors this shape).
type PolicyBundle struct {
	// Revision is a monotonically increasing integer; ?since=<rev> returns 304
	// when the caller already has this revision.
	Revision int64 `json:"revision"`
	// IssuedAt is the operator's clock when the bundle was compiled (RFC3339).
	IssuedAt time.Time `json:"issuedAt"`
	// Operator is the issuing operator identity (issuer name).
	Operator string `json:"operator"`
	// Principals maps a ServiceAccount subject
	// (system:serviceaccount:<ns>:<sa>) to the resolved principal.
	Principals map[string]Principal `json:"principals"`
	// Rules are the compiled policy rules (built-in team defaults followed by
	// the A2APolicy object rules, deduplicated by name).
	Rules []PolicyRule `json:"rules"`
	// RevocationEpoch is a monotonic counter bumped whenever a principal or
	// credential is revoked; daemons must refuse a bundle whose epoch is older
	// than the last seen one.
	RevocationEpoch int64 `json:"revocationEpoch"`
	// Revoked is the set of revoked ServiceAccount subjects.
	Revoked map[string]struct{} `json:"revoked,omitempty"`
	// SHA256 is the hex sha256 of the JSON body the operator served, used by
	// the daemon as a content-integrity check over the operator channel.
	SHA256 string `json:"sha256,omitempty"`
}

// BundleCompileOptions controls the bundle compiler.
type BundleCompileOptions struct {
	// Revision is the revision number to stamp; the server derives it from the
	// resource version of the inputs (the max resourceVersion) so an unchanged
	// mesh yields the same revision.
	Revision int64
	// IssuedAt is the compilation clock.
	IssuedAt time.Time
	// Operator is the issuing operator identity (defaults to DefaultIssuer).
	Operator string
	// RevocationEpoch is carried through from the operator state.
	RevocationEpoch int64
	// Revoked is the current revocation list (ServiceAccount subjects).
	Revoked map[string]struct{}
}

// CompileBundle builds the policy bundle from the live mesh state. It returns
// the compiled bundle (unsigned) plus a per-error summary; a principal or rule
// that fails to map is reported in the returned []string instead of failing
// the whole bundle (fail-closed at evaluation, not at compile).
func CompileBundle(
	agents []kubeadpv1alpha1.Agent,
	sessions []kubeadpv1alpha1.AgentSession,
	jobs []kubeadpv1alpha1.Job,
	teams []kubeadpv1alpha1.Team,
	policies []kubeadpv1alpha1.A2APolicy,
	opts BundleCompileOptions,
) (*PolicyBundle, []string) {
	var problems []string

	teamNames := map[string]struct{}{}
	for i := range teams {
		teamNames[agentKey(teams[i].Namespace, teams[i].Name)] = struct{}{}
	}

	// Build principals per subject. A session/job needs an Agent; if it is
	// missing we skip the principal and report it.
	principalBySubject := map[string]Principal{}
	revoked := map[string]struct{}{}
	for subj := range opts.Revoked {
		revoked[subj] = struct{}{}
	}

	agentsByKey := map[string]kubeadpv1alpha1.Agent{}
	for i := range agents {
		a := agents[i]
		agentsByKey[agentKey(a.Namespace, a.Name)] = a
	}

	for i := range agents {
		a := agents[i]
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
			if _, ok := teamNames[agentKey(a.Namespace, p.Team)]; !ok {
				problems = append(problems, fmt.Sprintf("agent %s/%s references unknown team %q", a.Namespace, a.Name, p.Team))
			}
		}
		addPrincipal(principalBySubject, p)
		if a.Spec.Suspend || !a.DeletionTimestamp.IsZero() {
			revoked[p.Subject()] = struct{}{}
		}
	}

	for i := range sessions {
		s := sessions[i]
		agent, ok := agentsByKey[agentKey(s.Namespace, s.Spec.AgentRef.Name)]
		if !ok {
			problems = append(problems, fmt.Sprintf("session %s/%s references unknown agent %q", s.Namespace, s.Name, s.Spec.AgentRef.Name))
			continue
		}
		p := principalFor(PrincipalKindSession, s.Name, s.Namespace, agent, s.Labels)
		addPrincipal(principalBySubject, p)
		if !s.DeletionTimestamp.IsZero() || agent.Spec.Suspend || !agent.DeletionTimestamp.IsZero() {
			revoked[p.Subject()] = struct{}{}
		}
	}

	for i := range jobs {
		j := jobs[i]
		if j.Spec.AgentRef == nil {
			continue
		}
		agent, ok := agentsByKey[agentKey(j.Namespace, j.Spec.AgentRef.Name)]
		if !ok {
			// A finished Job keeps no principal in the bundle, so the missing
			// Agent behind it is history, not a defect: the Job is left out
			// without a problem. A Job that is not finished still names an
			// Agent that does not exist; that is reported, and the caller
			// limits the repetition of the report.
			if j.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted ||
				j.Status.Phase == kubeadpv1alpha1.JobPhaseFailed {
				continue
			}
			problems = append(problems, fmt.Sprintf("job %s/%s references unknown agent %q", j.Namespace, j.Name, j.Spec.AgentRef.Name))
			continue
		}
		p := principalFor(PrincipalKindJob, j.Name, j.Namespace, agent, j.Labels)
		p.JobID = j.Status.JobID
		addPrincipal(principalBySubject, p)
		if !j.DeletionTimestamp.IsZero() ||
			j.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted ||
			j.Status.Phase == kubeadpv1alpha1.JobPhaseFailed ||
			agent.Spec.Suspend || !agent.DeletionTimestamp.IsZero() {
			revoked[p.Subject()] = struct{}{}
		}
	}

	// Sort rules deterministically: built-in defaults first, then A2APolicy
	// object rules in (namespace, name, index) order.
	var rules []PolicyRule
	seenRuleNames := map[string]struct{}{}
	addRule := func(r PolicyRule) {
		if _, ok := seenRuleNames[r.Name]; ok {
			problems = append(problems, fmt.Sprintf("duplicate policy rule name %q; keeping the first", r.Name))
			return
		}
		seenRuleNames[r.Name] = struct{}{}
		rules = append(rules, r)
	}

	// Teams with A2A communication explicitly disabled are compiled as deny
	// rules: members may not send, reply, read tasks or list each other in the
	// directory. A deny rule wins over any allow rule (including a custom
	// A2APolicy allow for the same team), so a disabled Team stays dark even
	// when a broad rule would otherwise allow it. Cross-team communication is
	// unaffected and remains governed by the A2APolicy rules. The rule name is
	// reported as the decision rule and shown in the audit log and console.
	for i := range teams {
		t := teams[i]
		if t.Spec.A2A == nil || t.Spec.A2A.Enabled == nil || *t.Spec.A2A.Enabled {
			continue
		}
		addRule(PolicyRule{
			Name:    fmt.Sprintf("team-disabled/%s/%s", t.Namespace, t.Name),
			Effect:  EffectDeny,
			From:    &PrincipalSelector{Team: t.Name},
			To:      &PrincipalSelector{Team: t.Name},
			Actions: []PolicyAction{ActionSend, ActionInterrupt, ActionReply, ActionReadTask, ActionList},
			// Another namespace can have a Team with the same name.
			When: fmt.Sprintf("sender.namespace == %q && target.namespace == %q", t.Namespace, t.Namespace),
		})
	}

	type policyRef struct {
		ns, name string
		idx      int
	}
	var policyRefs []policyRef
	for i := range policies {
		pol := policies[i]
		for j := range pol.Spec.Rules {
			policyRefs = append(policyRefs, policyRef{ns: pol.Namespace, name: pol.Name, idx: j})
		}
	}
	sort.Slice(policyRefs, func(a, b int) bool {
		if policyRefs[a].ns != policyRefs[b].ns {
			return policyRefs[a].ns < policyRefs[b].ns
		}
		if policyRefs[a].name != policyRefs[b].name {
			return policyRefs[a].name < policyRefs[b].name
		}
		return policyRefs[a].idx < policyRefs[b].idx
	})

	for _, pr := range policyRefs {
		r := policiesIndex(policies, pr.ns, pr.name, pr.idx)
		if r == nil {
			continue
		}
		cr := compileRule(r, r.Spec.Rules[pr.idx], opts.IssuedAt)
		if cr == nil {
			problems = append(problems, fmt.Sprintf("a2apolicy %s/%s rule %q failed to compile or has expired", r.Namespace, r.Name, r.Spec.Rules[pr.idx].Name))
			continue
		}
		// Rule names are unique within one A2APolicy only.
		cr.Name = r.Namespace + "/" + r.Name + "/" + cr.Name
		addRule(*cr)
	}

	if len(revoked) == 0 {
		revoked = nil
	}
	bundle := &PolicyBundle{
		Revision:        opts.Revision,
		IssuedAt:        opts.IssuedAt,
		Operator:        opts.Operator,
		Principals:      principalBySubject,
		Rules:           rules,
		RevocationEpoch: opts.RevocationEpoch,
		Revoked:         revoked,
	}
	if bundle.Operator == "" {
		bundle.Operator = DefaultIssuer
	}
	return bundle, problems
}

// policiesIndex looks up an A2APolicy by namespace/name and returns a pointer
// suitable for rule extraction.
func policiesIndex(policies []kubeadpv1alpha1.A2APolicy, ns, name string, idx int) *kubeadpv1alpha1.A2APolicy {
	for i := range policies {
		if policies[i].Namespace == ns && policies[i].Name == name && idx < len(policies[i].Spec.Rules) {
			return &policies[i]
		}
	}
	return nil
}

func agentKey(ns, name string) string { return ns + "/" + name }

func principalFor(kind PrincipalKind, name, namespace string, agent kubeadpv1alpha1.Agent, objLabels map[string]string) Principal {
	var labels map[string]string
	if len(agent.Labels) > 0 || len(objLabels) > 0 {
		labels = make(map[string]string, len(agent.Labels)+len(objLabels))
		for k, v := range agent.Labels {
			labels[k] = v
		}
		for k, v := range objLabels {
			labels[k] = v
		}
	}
	p := Principal{
		Name:           name,
		Namespace:      namespace,
		Kind:           kind,
		Agent:          agent.Name,
		Hosts:          kubeadpv1alpha1.HostsStrings(agent.EffectiveHosts()),
		ServiceAccount: principalSAName(kind, name),
		Labels:         labels,
	}
	if agent.Spec.TeamRef != nil {
		p.Team = agent.Spec.TeamRef.Name
	}
	return p
}

// principalSAName matches the naming in the operator (a2a_mint_handler /
// a2a_directory_handler): agents use their own ServiceAccount name (handled by
// the caller), sessions and jobs use the kubeadp-session-/kubeadp-job- prefix.
func principalSAName(kind PrincipalKind, name string) string {
	switch kind {
	case PrincipalKindSession:
		return SessionSAName(name)
	case PrincipalKindJob:
		return JobSAName(name)
	default:
		return name
	}
}

func addPrincipal(bySubject map[string]Principal, p Principal) {
	subj := p.Subject()
	if _, ok := bySubject[subj]; ok {
		return
	}
	bySubject[subj] = p
}

// compileRule maps one CRD rule to a compiled PolicyRule, validating the
// effect and the `when` expression and dropping rules whose TTL has expired.
// The TTL start clock is the A2APolicy's creationTimestamp, so a time-boxed
// rule expires across recompiles. A nil result means the rule is invalid or
// expired.
func compileRule(pol *kubeadpv1alpha1.A2APolicy, r kubeadpv1alpha1.A2APolicyRule, compiledAt time.Time) *PolicyRule {
	effect := PolicyEffect(r.Effect)
	if effect != EffectAllow && effect != EffectDeny {
		return nil
	}
	start := pol.CreationTimestamp.Time
	if start.IsZero() {
		start = compiledAt
	}
	if r.TTL != nil {
		if r.TTL.Duration <= 0 || !compiledAt.Before(start.Add(r.TTL.Duration)) {
			return nil
		}
	}
	cr := &PolicyRule{
		Name:    r.Name,
		Effect:  effect,
		When:    r.When,
		Actions: make([]PolicyAction, 0, len(r.Actions)),
	}
	for _, a := range r.Actions {
		cr.Actions = append(cr.Actions, PolicyAction(a))
	}
	if r.From != nil {
		cr.From = compileSelector(r.From)
	}
	if r.To != nil {
		cr.To = compileSelector(r.To)
	}
	if r.TTL != nil {
		remaining := start.Add(r.TTL.Duration).Sub(compiledAt)
		secs := int64(remaining.Seconds())
		if secs < 1 {
			secs = 1
		}
		cr.TTLSeconds = secs
	}
	if r.When != "" {
		if _, err := parseCEL(r.When); err != nil {
			return nil
		}
	}
	return cr
}

func compileSelector(s *kubeadpv1alpha1.A2APrincipalSelector) *PrincipalSelector {
	out := &PrincipalSelector{
		Team:          s.Team,
		Agent:         s.Agent,
		Role:          s.Role,
		PrincipalKind: s.PrincipalKind,
		Spiffe:        s.Spiffe,
	}
	if len(s.Labels) > 0 {
		out.Labels = make(map[string]string, len(s.Labels))
		for k, v := range s.Labels {
			out.Labels[k] = v
		}
	}
	return out
}

// BundleBodyHash returns the hex sha256 of the bundle's JSON body, used by the
// daemon as a content-integrity check over the operator channel and by the
// server handler when it stamps the bundle's SHA256 field.
func BundleBodyHash(bundle *PolicyBundle) (string, error) {
	body, err := json.Marshal(bundle)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(body)
	return fmt.Sprintf("%x", sum), nil
}

// EncodeServedBundle returns the exact JSON body the policy endpoint serves for
// a compiled bundle: the bundle stamped with the sha256 of its own unsigned
// body, followed by the trailing newline a json.Encoder writes. Computing it
// once per rebuild lets every request of an unchanged bundle serve the same
// bytes instead of re-marshalling the whole bundle twice.
func EncodeServedBundle(bundle *PolicyBundle) ([]byte, error) {
	hash, err := BundleBodyHash(bundle)
	if err != nil {
		return nil, err
	}
	stamped := *bundle
	stamped.SHA256 = hash
	body, err := json.Marshal(stamped)
	if err != nil {
		return nil, err
	}
	return append(body, '\n'), nil
}
