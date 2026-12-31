// Copyright Contributors to the kubeadp project

package a2a

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// This file defines the A2A data-plane policy model of SPEC §7.4/§7.6 and the
// small CEL-subset evaluator used for rule `when` conditions. The model and the
// evaluator are mirrored in the kubeadp-agent daemon
// (src/kubeadp-agent/src/core/a2a/policy.rs) so the operator (this package)
// compiles a policy bundle and every daemon evaluates it offline against the
// verified sender and target principals.
//
// The supported CEL subset for `when` is deliberately small and is implemented
// identically in Go and Rust:
//
//	comparisons : == != < <= > >=
//	logical     : && || !
//	parens      : ( )
//	literals    : integers, "strings", true, false
//	fields      : request.hop request.size request.time request.state
//	              sender.team sender.role sender.principalKind
//	              sender.namespace sender.name sender.agent sender.spiffe
//	              target.team target.role target.principalKind
//	              target.namespace target.name target.agent target.spiffe
//
// request.time is the Unix epoch in seconds. Strings compare lexicographically,
// numbers numerically; a comparison between mismatched types is false. A field
// that is not present evaluates as the empty string (or 0 for the request
// numeric fields). Anything outside this subset is a compile/parse error, and
// the operator rejects the A2APolicy at compile time (the rule is dropped and
// the policy's Compiled condition reports the error).

// PolicyEffect is the decision a matching rule renders.
type PolicyEffect string

const (
	// EffectAllow permits the action when the rule matches.
	EffectAllow PolicyEffect = "Allow"
	// EffectDeny forbids the action when the rule matches. Deny wins over any
	// Allow; a principal with no matching Allow is denied.
	EffectDeny PolicyEffect = "Deny"
)

// PolicyAction is an action a principal may perform in the mesh (SPEC §7.9).
type PolicyAction string

const (
	// ActionSend is sending a message to another principal.
	ActionSend PolicyAction = "send"
	// ActionReply is replying to a task.
	ActionReply PolicyAction = "reply"
	// ActionReadTask is reading a task.
	ActionReadTask PolicyAction = "read-task"
	// ActionList is listing tasks or principals.
	ActionList PolicyAction = "list"
	// ActionInterrupt is the interrupt escalation (SPEC §7.6: a policy action,
	// not a hard-coded operator exception).
	ActionInterrupt PolicyAction = "interrupt"
	// ActionJobsStart is starting a job on a worker.
	ActionJobsStart PolicyAction = "jobs:start"
	// ActionJobsControl is controlling (kill, pause, ...) a job on a worker.
	ActionJobsControl PolicyAction = "jobs:control"
)

// PrincipalKind is the kind of a mesh principal.
type PrincipalKind string

const (
	// PrincipalKindAgent is an Agent principal (the Agent itself).
	PrincipalKindAgent PrincipalKind = "agent"
	// PrincipalKindSession is an AgentSession principal.
	PrincipalKindSession PrincipalKind = "session"
	// PrincipalKindJob is a Job principal.
	PrincipalKindJob PrincipalKind = "job"
)

// Principal is a verified mesh principal as resolved from its ServiceAccount
// subject (SPEC §2.13: pure ServiceAccount model; the subject is
// system:serviceaccount:<namespace>:<sa>).
type Principal struct {
	// Name is the principal name (Agent, AgentSession or Job name).
	Name string `json:"name"`
	// Namespace is the Kubernetes namespace of the principal.
	Namespace string `json:"namespace"`
	// Kind is the principal kind: agent, session or job.
	Kind PrincipalKind `json:"kind"`
	// Agent is the hosting Agent name for session and job principals; equal to
	// Name for agent principals.
	Agent string `json:"agent,omitempty"`
	// Team is the hosting Agent's team (spec.teamRef), empty when unset.
	Team string `json:"team,omitempty"`
	// Hosts lists the workload kinds hosted by the Agent (jobs, sessions, or both).
	Hosts []string `json:"hosts,omitempty"`
	// ServiceAccount is the principal's ServiceAccount name (the SA subject
	// suffix). The bundle is keyed by the full subject
	// system:serviceaccount:<namespace>:<serviceAccount>.
	ServiceAccount string `json:"serviceAccount,omitempty"`
	// Spiffe is the principal's SPIFFE ID glob when the cluster maps
	// ServiceAccounts to SPIFFE identities.
	Spiffe string `json:"spiffe,omitempty"`
	// JobID is the worker job ID (Job.status.jobId) for job principals, used
	// by workers to map an incoming worker job ID to its exact principal.
	JobID string `json:"jobId,omitempty"`
	// Labels are the hosting Agent's labels.
	Labels map[string]string `json:"labels,omitempty"`
}

// Subject returns the full ServiceAccount subject key for the principal.
func (p Principal) Subject() string {
	return "system:serviceaccount:" + p.Namespace + ":" + p.ServiceAccount
}

// PrincipalSelector selects a set of principals on one side of a rule. The
// wire form is the same shape as A2APrincipalSelector in the CRD.
type PrincipalSelector struct {
	Team          string            `json:"team,omitempty"`
	Agent         string            `json:"agent,omitempty"`
	Role          string            `json:"role,omitempty"`
	PrincipalKind string            `json:"principalKind,omitempty"`
	Spiffe        string            `json:"spiffe,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
}

// Matches reports whether the selector matches the given principal. An empty
// selector matches anything.
func (s *PrincipalSelector) Matches(p Principal) bool {
	if s == nil {
		return true
	}
	if s.Team != "" && s.Team != p.Team {
		return false
	}
	if s.Agent != "" && s.Agent != p.Agent {
		return false
	}
	if s.Role != "" && !roleSelectorMatches(s.Role, p) {
		return false
	}
	if s.PrincipalKind != "" && s.PrincipalKind != string(p.Kind) {
		return false
	}
	if s.Spiffe != "" && !spiffeMatch(s.Spiffe, p.Spiffe) {
		return false
	}
	for k, v := range s.Labels {
		if p.Labels[k] != v {
			return false
		}
	}
	return true
}

// roleSelectorMatches evaluates a policy selector's role field against a principal.
// Legacy values "worker" and "orchestrator" map to "jobs" and "sessions" respectively.
// A session or job principal is matched strictly by its own kind, never by the
// other workloads hosted on its Agent; only an agent principal is matched by Hosts.
func roleSelectorMatches(selectorRole string, p Principal) bool {
	want := selectorRole
	switch want {
	case "worker":
		want = "jobs"
	case "orchestrator":
		want = "sessions"
	}
	switch p.Kind {
	case PrincipalKindSession:
		return want == "sessions"
	case PrincipalKindJob:
		return want == "jobs"
	default:
		for _, h := range p.Hosts {
			if h == want {
				return true
			}
		}
		return false
	}
}

// spiffeMatch matches a glob SPIFFE pattern: '*' matches any run of characters
// within a path segment and the pattern must align on '/' boundaries.
func spiffeMatch(pattern, value string) bool {
	if pattern == "*" {
		return value != ""
	}
	pp := strings.Split(pattern, "/")
	vp := strings.Split(value, "/")
	if len(pp) != len(vp) {
		return false
	}
	for i := range pp {
		if pp[i] == "*" {
			continue
		}
		if pp[i] != vp[i] {
			return false
		}
	}
	return true
}

// PolicyRule is one compiled authorization rule.
type PolicyRule struct {
	Name    string             `json:"name"`
	Effect  PolicyEffect       `json:"effect"`
	From    *PrincipalSelector `json:"from,omitempty"`
	To      *PrincipalSelector `json:"to,omitempty"`
	Actions []PolicyAction     `json:"actions,omitempty"`
	When    string             `json:"when,omitempty"`
	// TTLSeconds bounds how long the rule is active relative to the bundle
	// IssuedAt; 0 means no expiration.
	TTLSeconds int64 `json:"ttlSeconds,omitempty"`
}

// RequestContext is the request-derived state available to `when` expressions.
type RequestContext struct {
	// Hop is the current message hop count.
	Hop int
	// Size is the message body size in bytes.
	Size int64
	// Time is the request time (exposed as Unix epoch seconds).
	Time time.Time
	// State is the request/principal state (e.g. "running", "paused").
	State string
}

// Decision is the outcome of evaluating the rules for one request.
type Decision struct {
	// Allow is true when an Allow rule matched and no Deny rule matched.
	Allow bool
	// MatchedRule is the name of the first matching rule that decided the
	// outcome (the DenyingRule when denied, else the AllowingRule).
	MatchedRule string
	// AllowingRule is the name of the first matching Allow rule.
	AllowingRule string
	// DenyingRule is the name of a matching Deny rule.
	DenyingRule string
}

// DefaultRateCapacity and DefaultRateRefill reflect SPEC §7.6.
const (
	// DefaultRateCapacity is the default token bucket capacity.
	DefaultRateCapacity int64 = 5
	// DefaultRateRefillSecs is the default refill interval (1 token per this
	// many seconds per (sender, recipient) pair). Together with the capacity it
	// yields DefaultRatePerMinute()=30 requests per minute, the default A2A
	// message rate for a run.
	DefaultRateRefillSecs int64 = 2
)

// DefaultRatePerMinute converts the default refill to requests per minute
// (30/min).
func DefaultRatePerMinute() int64 {
	return 60 / DefaultRateRefillSecs
}

// Decide evaluates the rules for a request from sender to target performing
// action. Deny wins over Allow; no matching Allow is a denial. Rules are
// evaluated in order. Rule TTLs are enforced by the compiler (expired rules are
// dropped at compile time), so the evaluator does not consult the clock.
func Decide(rules []PolicyRule, sender, target Principal, action PolicyAction, request RequestContext) Decision {
	var d Decision
	for _, r := range rules {
		if !ruleMatchesAction(r, action) {
			continue
		}
		if !r.From.Matches(sender) {
			continue
		}
		if !r.To.Matches(target) {
			continue
		}
		if r.When != "" {
			ok, err := EvalWhen(r.When, sender, target, request)
			if err != nil || !ok {
				continue
			}
		}
		switch r.Effect {
		case EffectDeny:
			// Deny wins, keep scanning but record it.
			if d.DenyingRule == "" {
				d.DenyingRule = r.Name
			}
		case EffectAllow:
			if d.AllowingRule == "" {
				d.AllowingRule = r.Name
			}
		}
	}
	if d.DenyingRule != "" {
		d.MatchedRule = d.DenyingRule
		return d
	}
	if d.AllowingRule != "" {
		d.Allow = true
		d.MatchedRule = d.AllowingRule
		return d
	}
	return d
}

func ruleMatchesAction(r PolicyRule, action PolicyAction) bool {
	if len(r.Actions) == 0 {
		return true
	}
	for _, a := range r.Actions {
		if a == action {
			return true
		}
	}
	return false
}

// --- CEL-subset parser and evaluator -------------------------------------

// celToken is a lexical token of the CEL subset.
type celToken struct {
	kind celTokenKind
	text string
	pos  int
}

type celTokenKind int

const (
	celTokEOF celTokenKind = iota
	celTokIdent
	celTokInt
	celTokString
	celTokBool
	celTokOp
	celTokParen
)

type celLexer struct {
	src  string
	pos  int
	toks []celToken
}

// lexCEL tokenizes the expression. It returns an error on unknown characters.
func lexCEL(src string) ([]celToken, error) {
	l := &celLexer{src: src}
	for {
		for l.pos < len(l.src) && isCelSpace(l.src[l.pos]) {
			l.pos++
		}
		if l.pos >= len(l.src) {
			l.toks = append(l.toks, celToken{kind: celTokEOF, pos: l.pos})
			return l.toks, nil
		}
		start := l.pos
		c := l.src[l.pos]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_':
			for l.pos < len(l.src) && isCelIdent(l.src[l.pos]) {
				l.pos++
			}
			word := l.src[start:l.pos]
			switch word {
			case "true", "false":
				l.toks = append(l.toks, celToken{kind: celTokBool, text: word, pos: start})
			case "in", "has", "contains", "startsWith", "endsWith", "matches", "now":
				return nil, fmt.Errorf("a2a: unsupported CEL construct %q at offset %d", word, start)
			default:
				l.toks = append(l.toks, celToken{kind: celTokIdent, text: word, pos: start})
			}
		case c >= '0' && c <= '9' || c == '-':
			if c == '-' {
				if start+1 >= len(l.src) || !(l.src[start+1] >= '0' && l.src[start+1] <= '9') {
					return nil, fmt.Errorf("a2a: unexpected '-' at offset %d", start)
				}
				l.pos++
			}
			for l.pos < len(l.src) && (l.src[l.pos] >= '0' && l.src[l.pos] <= '9') {
				l.pos++
			}
			l.toks = append(l.toks, celToken{kind: celTokInt, text: l.src[start:l.pos], pos: start})
		case c == '"':
			l.pos++
			var sb strings.Builder
			for l.pos < len(l.src) && l.src[l.pos] != '"' {
				if l.src[l.pos] == '\\' && l.pos+1 < len(l.src) {
					l.pos++
					switch l.src[l.pos] {
					case 'n':
						sb.WriteByte('\n')
					case 't':
						sb.WriteByte('\t')
					default:
						sb.WriteByte(l.src[l.pos])
					}
					l.pos++
					continue
				}
				sb.WriteByte(l.src[l.pos])
				l.pos++
			}
			if l.pos >= len(l.src) {
				return nil, fmt.Errorf("a2a: unterminated string at offset %d", start)
			}
			l.pos++
			l.toks = append(l.toks, celToken{kind: celTokString, text: sb.String(), pos: start})
		case c == '(' || c == ')':
			l.pos++
			l.toks = append(l.toks, celToken{kind: celTokParen, text: string(c), pos: start})
		case c == '.':
			l.pos++
			l.toks = append(l.toks, celToken{kind: celTokOp, text: ".", pos: start})
		case c == '=' || c == '!' || c == '<' || c == '>' || c == '&' || c == '|':
			two := ""
			if l.pos+1 < len(l.src) {
				two = l.src[start : start+2]
			}
			switch two {
			case "==", "!=", "<=", ">=", "&&", "||":
				l.pos += 2
				l.toks = append(l.toks, celToken{kind: celTokOp, text: two, pos: start})
			default:
				switch c {
				case '=':
					return nil, fmt.Errorf("a2a: single '=' at offset %d (use '==')", start)
				case '&':
					return nil, fmt.Errorf("a2a: single '&' at offset %d (use '&&')", start)
				case '|':
					return nil, fmt.Errorf("a2a: single '|' at offset %d (use '||')", start)
				case '!', '<', '>':
					l.pos++
					l.toks = append(l.toks, celToken{kind: celTokOp, text: string(c), pos: start})
				default:
					return nil, fmt.Errorf("a2a: unexpected %q at offset %d", string(c), start)
				}
			}
		default:
			return nil, fmt.Errorf("a2a: unexpected character %q at offset %d", string(c), start)
		}
	}
}

func isCelSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
func isCelIdent(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// celNode is a parsed expression node.
type celNode interface{}

type celBinOp struct {
	op          string
	left, right celNode
}

type celUnaryOp struct {
	op string
	xn celNode
}

type celField struct {
	root string // sender, target or request
	name string
}

type celLiteral struct {
	kind celTokenKind
	text string
	num  int64
}

// parseCEL parses the subset into an AST rooted at a boolexpr.
func parseCEL(src string) (celNode, error) {
	toks, err := lexCEL(src)
	if err != nil {
		return nil, err
	}
	p := &celParser{toks: toks}
	n, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != celTokEOF {
		return nil, fmt.Errorf("a2a: unexpected token %q at offset %d", p.peek().text, p.peek().pos)
	}
	return n, nil
}

type celParser struct {
	toks []celToken
	pos  int
}

func (p *celParser) peek() celToken { return p.toks[p.pos] }
func (p *celParser) next() celToken { t := p.toks[p.pos]; p.pos++; return t }
func (p *celParser) expectOp(op string) bool {
	t := p.peek()
	if t.kind == celTokOp && t.text == op {
		p.pos++
		return true
	}
	return false
}

func (p *celParser) parseOr() (celNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.expectOp("||") {
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &celBinOp{op: "||", left: left, right: right}
	}
	return left, nil
}

func (p *celParser) parseAnd() (celNode, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.expectOp("&&") {
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = &celBinOp{op: "&&", left: left, right: right}
	}
	return left, nil
}

func (p *celParser) parseNot() (celNode, error) {
	if p.expectOp("!") {
		x, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return &celUnaryOp{op: "!", xn: x}, nil
	}
	return p.parseComparison()
}

func (p *celParser) parseComparison() (celNode, error) {
	left, err := p.parseOperand()
	if err != nil {
		return nil, err
	}
	t := p.peek()
	if t.kind == celTokOp && isComparisonOp(t.text) {
		p.pos++
		right, err := p.parseOperand()
		if err != nil {
			return nil, err
		}
		return &celBinOp{op: t.text, left: left, right: right}, nil
	}
	return left, nil
}

func isComparisonOp(op string) bool {
	switch op {
	case "==", "!=", "<", "<=", ">", ">=":
		return true
	}
	return false
}

func (p *celParser) parseOperand() (celNode, error) {
	t := p.peek()
	switch t.kind {
	case celTokParen:
		if t.text != "(" {
			return nil, fmt.Errorf("a2a: unexpected %q at offset %d", t.text, t.pos)
		}
		p.pos++
		n, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		cl := p.peek()
		if cl.kind != celTokParen || cl.text != ")" {
			return nil, fmt.Errorf("a2a: missing ')' at offset %d", cl.pos)
		}
		p.pos++
		return n, nil
	case celTokIdent:
		p.pos++
		root := t.text
		if root != "request" && root != "sender" && root != "target" {
			return nil, fmt.Errorf("a2a: unknown variable %q at offset %d (supported: request, sender, target)", root, t.pos)
		}
		dot := p.peek()
		if dot.kind != celTokOp || dot.text != "." {
			return nil, fmt.Errorf("a2a: expected '.' after %q at offset %d", root, dot.pos)
		}
		p.pos++
		name := p.peek()
		if name.kind != celTokIdent {
			return nil, fmt.Errorf("a2a: expected field name at offset %d", name.pos)
		}
		p.pos++
		return &celField{root: root, name: name.text}, nil
	case celTokInt:
		p.pos++
		n, err := strconv.ParseInt(t.text, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("a2a: invalid integer %q at offset %d", t.text, t.pos)
		}
		return &celLiteral{kind: celTokInt, text: t.text, num: n}, nil
	case celTokString:
		p.pos++
		return &celLiteral{kind: celTokString, text: t.text}, nil
	case celTokBool:
		p.pos++
		return &celLiteral{kind: celTokBool, text: t.text}, nil
	default:
		return nil, fmt.Errorf("a2a: unexpected token %q at offset %d", t.text, t.pos)
	}
}

// EvalWhen parses and evaluates a `when` expression. It returns false when the
// expression is malformed or references an unknown field, so a bad rule
// never grants access (fail closed).
func EvalWhen(expr string, sender, target Principal, request RequestContext) (bool, error) {
	node, err := parseCEL(expr)
	if err != nil {
		return false, err
	}
	return evalCel(node, sender, target, request)
}

func fieldValue(f *celField, sender, target Principal, request RequestContext, now int64) (celValue, bool) {
	switch f.root {
	case "request":
		switch f.name {
		case "hop":
			return celValue{kind: celValInt, num: int64(request.Hop)}, true
		case "size":
			return celValue{kind: celValInt, num: request.Size}, true
		case "time":
			return celValue{kind: celValInt, num: now}, true
		case "state":
			return celValue{kind: celValStr, str: request.State}, true
		}
	case "sender":
		return principalField(f.name, sender)
	case "target":
		return principalField(f.name, target)
	}
	return celValue{}, false
}

func principalField(name string, p Principal) (celValue, bool) {
	switch name {
	case "team":
		return celValue{kind: celValStr, str: p.Team}, true
	case "role":
		switch p.Kind {
		case PrincipalKindSession:
			return celValue{kind: celValStr, str: "sessions"}, true
		case PrincipalKindJob:
			return celValue{kind: celValStr, str: "jobs"}, true
		default:
			return celValue{kind: celValStr, str: strings.Join(p.Hosts, ",")}, true
		}
	case "principalKind":
		return celValue{kind: celValStr, str: string(p.Kind)}, true
	case "namespace":
		return celValue{kind: celValStr, str: p.Namespace}, true
	case "name":
		return celValue{kind: celValStr, str: p.Name}, true
	case "agent":
		return celValue{kind: celValStr, str: p.Agent}, true
	case "spiffe":
		return celValue{kind: celValStr, str: p.Spiffe}, true
	}
	return celValue{}, false
}

type celValKind int

const (
	celValInt celValKind = iota
	celValStr
	celValBool
)

type celValue struct {
	kind celValKind
	num  int64
	str  string
	bl   bool
}

func evalCel(n celNode, sender, target Principal, request RequestContext) (bool, error) {
	switch x := n.(type) {
	case *celLiteral:
		if x.kind == celTokBool {
			return x.text == "true", nil
		}
		return false, fmt.Errorf("a2a: a bare literal is not a condition")
	case *celUnaryOp:
		b, err := evalCel(x.xn, sender, target, request)
		if err != nil {
			return false, err
		}
		return !b, nil
	case *celBinOp:
		switch x.op {
		case "&&":
			l, err := evalCel(x.left, sender, target, request)
			if err != nil {
				return false, err
			}
			if !l {
				return false, nil
			}
			return evalCel(x.right, sender, target, request)
		case "||":
			l, err := evalCel(x.left, sender, target, request)
			if err != nil {
				return false, err
			}
			if l {
				return true, nil
			}
			return evalCel(x.right, sender, target, request)
		default:
			lv, err := evalValue(x.left, sender, target, request)
			if err != nil {
				return false, err
			}
			rv, err := evalValue(x.right, sender, target, request)
			if err != nil {
				return false, err
			}
			return compareValues(x.op, lv, rv)
		}
	case *celField:
		// A bare field is not a condition; treat as equality with the empty
		// string/zero so a malformed rule fails closed (denies).
		return false, fmt.Errorf("a2a: a bare field is not a condition")
	default:
		return false, fmt.Errorf("a2a: unsupported expression")
	}
}

func evalValue(n celNode, sender, target Principal, request RequestContext) (celValue, error) {
	switch x := n.(type) {
	case *celLiteral:
		switch x.kind {
		case celTokInt:
			return celValue{kind: celValInt, num: x.num}, nil
		case celTokString:
			return celValue{kind: celValStr, str: x.text}, nil
		case celTokBool:
			return celValue{kind: celValBool, bl: x.text == "true"}, nil
		}
	case *celField:
		if v, ok := fieldValue(x, sender, target, request, request.Time.Unix()); ok {
			return v, nil
		}
		return celValue{}, fmt.Errorf("a2a: unknown field %s.%s", x.root, x.name)
	}
	return celValue{}, fmt.Errorf("a2a: expression does not evaluate to a value")
}

func compareValues(op string, l, r celValue) (bool, error) {
	// Numeric comparison only against numeric; string comparison only against
	// string. Equality/inequality also work for booleans. Mismatched types are
	// false (never an error) so the rule fails closed.
	if l.kind == celValInt && r.kind == celValInt {
		switch op {
		case "==":
			return l.num == r.num, nil
		case "!=":
			return l.num != r.num, nil
		case "<":
			return l.num < r.num, nil
		case "<=":
			return l.num <= r.num, nil
		case ">":
			return l.num > r.num, nil
		case ">=":
			return l.num >= r.num, nil
		}
		return false, fmt.Errorf("a2a: unsupported operator %q", op)
	}
	if l.kind == celValStr && r.kind == celValStr {
		switch op {
		case "==":
			return l.str == r.str, nil
		case "!=":
			return l.str != r.str, nil
		case "<":
			return l.str < r.str, nil
		case "<=":
			return l.str <= r.str, nil
		case ">":
			return l.str > r.str, nil
		case ">=":
			return l.str >= r.str, nil
		}
		return false, fmt.Errorf("a2a: unsupported operator %q", op)
	}
	if l.kind == celValBool && r.kind == celValBool {
		switch op {
		case "==":
			return l.bl == r.bl, nil
		case "!=":
			return l.bl != r.bl, nil
		default:
			return false, fmt.Errorf("a2a: unsupported operator %q for booleans", op)
		}
	}
	return false, nil
}
