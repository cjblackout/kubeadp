//! Data-plane policy enforcement (PEP) for the A2A mesh -- the Rust mirror of
//! the operator's policy engine (`internal/a2a/policy.go` and `bundle.go`).
//!
//! The operator compiles the built-in team defaults plus every `A2APolicy`
//! object into ONE signed [`PolicyBundle`] served at
//! `GET /api/v1/a2a/v1/policy` (SPEC §7.9). Each daemon fetches it over the
//! authenticated operator HTTPS channel and evaluates it offline at the data
//! plane (SPEC §7.4):
//!
//!   1. authentication (the router layers above) -- 401;
//!   2. subject resolution -- the verified sender maps to exactly one
//!      principal in the bundle, else 401 `unknown_principal`;
//!   3. policy -- rules are evaluated for (sender -> target, action); deny
//!      wins and no matching Allow is a denial -- 403 `policy_denied`;
//!
//! # Bundle integrity
//!
//! The bundle is trusted because it is pulled over the authenticated
//! operator HTTPS channel (there is no operator signing key). A daemon can
//! never be rolled back to an older policy (`revision`/`revocationEpoch` never
//! go backwards) and refuses to authorize when its cached bundle is staler
//! than [`MAX_STALE_SECS`] (SPEC §7.16: fail-closed maxStale, default 15 min).
//!
//! # Mixed mode until the mesh flag day (M8)
//!
//! The bundle always carries the built-in team defaults. Only when the
//! operator has published at least one `A2APolicy` object does the bundle
//! contain non-`builtin:` rules; until then the data plane keeps today's
//! behaviour (the `interrupt` escalation is honoured only for operator/member
//! credentials exactly as before). [`PolicyEnforcer::policy_mode`] reports
//! which mode a bundle is in.
//!
//! # CEL subset
//!
//! Rule `when` conditions use the same deliberately small CEL subset as the Go
//! side, implemented identically here:
//!
//! ```text
//! comparisons : == != < <= > >=
//! logical     : && || !
//! parens      : ( )
//! literals    : integers, "strings", true, false
//! fields      : request.hop request.size request.time request.state
//!               sender.team sender.role sender.principalKind
//!               sender.namespace sender.name sender.agent sender.spiffe
//!               target.team target.role target.principalKind
//!               target.namespace target.name target.agent target.spiffe
//! ```
//!
//! `request.time` is the Unix epoch in seconds; strings compare
//! lexicographically, numbers numerically; a comparison between mismatched
//! types is false; a missing field is the empty string (or 0 for the numeric
//! request fields); anything outside the subset is a parse error and the rule
//! fails closed (it does not grant).

use std::collections::HashMap;
use std::sync::Arc;
use std::sync::RwLock;

use serde::Deserialize;

use super::client::DiscoveryError;

/// Env var for the fail-closed bundle staleness bound in seconds (SPEC §9.2
/// `a2a.max_stale_secs`). Defaults to [`MAX_STALE_SECS`].
pub const A2A_MAX_STALE_SECS_ENV: &str = "KUBEADP_A2A_MAX_STALE_SECS";
/// Default fail-closed bundle staleness bound: 15 minutes (SPEC §7.16).
pub const MAX_STALE_SECS: u64 = 900;

/// The message-plane default rate budget (SPEC §7.6) as interpreted from a
/// rule's `rateLimit` override: refill per minute and burst capacity.
pub const DEFAULT_RATE_CAPACITY: i64 = 5;
/// Default refill interval of one token per this many seconds per
/// (sender, recipient) pair.
pub const DEFAULT_RATE_REFILL_SECS: i64 = 6;

/// The principal kinds of the mesh (SPEC §2.13).
pub const KIND_AGENT: &str = "agent";
pub const KIND_SESSION: &str = "session";
pub const KIND_JOB: &str = "job";

/// The message-plane and interrupt action names (SPEC §7.9).
pub const ACTION_SEND: &str = "send";
pub const ACTION_REPLY: &str = "reply";
pub const ACTION_READ_TASK: &str = "read-task";
pub const ACTION_LIST: &str = "list";
pub const ACTION_INTERRUPT: &str = "interrupt";
pub const ACTION_JOBS_START: &str = "jobs:start";
pub const ACTION_JOBS_CONTROL: &str = "jobs:control";

/// Prefix of the built-in default rules the operator always compiles.
const BUILTIN_RULE_PREFIX: &str = "builtin:";

/// A mesh principal as resolved from its ServiceAccount subject (SPEC §2.13).
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Principal {
    pub name: String,
    pub namespace: String,
    pub kind: String,
    #[serde(default)]
    pub agent: String,
    #[serde(default)]
    pub team: String,
    #[serde(default)]
    pub role: String,
    #[serde(default)]
    pub service_account: String,
    #[serde(default)]
    pub spiffe: String,
    #[serde(default)]
    pub job_id: String,
    #[serde(default)]
    pub labels: HashMap<String, String>,
}

/// Selects a set of principals on one side of a rule. An empty field matches
/// anything.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PrincipalSelector {
    #[serde(default)]
    pub team: String,
    #[serde(default)]
    pub agent: String,
    #[serde(default)]
    pub role: String,
    #[serde(default)]
    pub principal_kind: String,
    #[serde(default)]
    pub spiffe: String,
    #[serde(default)]
    pub labels: HashMap<String, String>,
}

impl PrincipalSelector {
    fn matches(&self, p: &Principal) -> bool {
        if !self.team.is_empty() && self.team != p.team {
            return false;
        }
        if !self.agent.is_empty() && self.agent != p.agent {
            return false;
        }
        if !self.role.is_empty() && self.role != p.role {
            return false;
        }
        if !self.principal_kind.is_empty() && self.principal_kind != p.kind {
            return false;
        }
        if !self.spiffe.is_empty() && !spiffe_match(&self.spiffe, &p.spiffe) {
            return false;
        }
        for (k, v) in &self.labels {
            if p.labels.get(k) != Some(v) {
                return false;
            }
        }
        true
    }
}

/// Glob SPIFFE matching: `*` matches any run of characters within a path
/// segment and the pattern must align on `/` boundaries (mirrors `spiffeMatch`
/// in `internal/a2a/policy.go`).
fn spiffe_match(pattern: &str, value: &str) -> bool {
    if pattern == "*" {
        return !value.is_empty();
    }
    if let Some(prefix) = pattern.strip_suffix("/*") {
        return value.starts_with(prefix)
            && value.len() > prefix.len()
            && value.as_bytes()[prefix.len()] == b'/';
    }
    let pp: Vec<&str> = pattern.split('/').collect();
    let vp: Vec<&str> = value.split('/').collect();
    if pp.len() != vp.len() {
        return false;
    }
    for (p, v) in pp.iter().zip(vp.iter()) {
        if *p == "*" {
            continue;
        }
        if p != v {
            return false;
        }
    }
    true
}

/// One compiled authorization rule.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PolicyRule {
    pub name: String,
    /// "Allow" or "Deny" (the CRD enum values, as compiled by the operator).
    pub effect: String,
    #[serde(default)]
    pub from: Option<PrincipalSelector>,
    #[serde(default)]
    pub to: Option<PrincipalSelector>,
    #[serde(default)]
    pub actions: Vec<String>,
    #[serde(default)]
    pub when: String,
    #[serde(default)]
    pub ttl_seconds: i64,
}

impl PolicyRule {
    fn is_builtin(&self) -> bool {
        self.name.starts_with(BUILTIN_RULE_PREFIX)
    }

    fn matches_action(&self, action: &str) -> bool {
        if self.actions.is_empty() {
            return true;
        }
        self.actions.iter().any(|a| a == action)
    }
}

/// The wire bundle served by `GET /api/v1/a2a/v1/policy`.
#[derive(Debug, Clone, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PolicyBundle {
    /// Monotone revision; `?since=<rev>` answers 304 when the caller has it.
    pub revision: i64,
    /// Operator issuedAt (RFC3339 text; parsed best-effort for staleness).
    #[serde(default)]
    pub issued_at: String,
    #[serde(default)]
    pub operator: String,
    /// Subject (system:serviceaccount:&lt;ns&gt;:&lt;sa&gt;) -> principal.
    #[serde(default)]
    pub principals: HashMap<String, Principal>,
    #[serde(default)]
    pub rules: Vec<PolicyRule>,
    /// Monotone revocation counter; never rolls back.
    #[serde(default)]
    pub revocation_epoch: i64,
    /// Revoked ServiceAccount subjects.
    #[serde(default)]
    pub revoked: HashMap<String, serde_json::Value>,
    /// Hex sha256 of the body the operator served (content-integrity hint).
    #[serde(default)]
    pub sha256: String,
    #[serde(default)]
    pub oidc_issuer: String,
    #[serde(default)]
    pub oidc_audience: String,
    #[serde(default)]
    pub jwks_json: String,
}

/// The request-derived state available to `when` expressions.
#[derive(Debug, Clone, Default)]
pub struct RequestContext {
    pub hop: i64,
    pub size: i64,
    pub time: i64,
    pub state: String,
}

/// The outcome of evaluating the rules for one request (mirrors
/// `internal/a2a.Decision`).
#[derive(Debug, Clone, Default)]
pub struct Decision {
    pub allow: bool,
    pub matched_rule: String,
    pub allowing_rule: String,
    pub denying_rule: String,
}

/// Evaluates the rules for a request from `sender` to `target` performing
/// `action`. Deny wins; no matching Allow is a denial. Mirrors `internal/a2a.Decide`.
pub fn decide(
    rules: &[PolicyRule],
    sender: &Principal,
    target: &Principal,
    action: &str,
    request: &RequestContext,
) -> Decision {
    decide_at(rules, sender, target, action, request, 0, 0)
}

/// Like `decide`, but also drops rules whose `ttl_seconds > 0` has elapsed
/// relative to `issued_at_unix` at `now_unix`.
pub fn decide_at(
    rules: &[PolicyRule],
    sender: &Principal,
    target: &Principal,
    action: &str,
    request: &RequestContext,
    issued_at_unix: i64,
    now_unix: i64,
) -> Decision {
    let mut d = Decision::default();
    for r in rules {
        if r.ttl_seconds > 0
            && issued_at_unix > 0
            && now_unix >= issued_at_unix.saturating_add(r.ttl_seconds)
        {
            continue;
        }
        if !r.matches_action(action) {
            continue;
        }
        let from_matches = match &r.from {
            Some(sel) => sel.matches(sender),
            None => true,
        };
        if !from_matches {
            continue;
        }
        let to_matches = match &r.to {
            Some(sel) => sel.matches(target),
            None => true,
        };
        if !to_matches {
            continue;
        }
        if !r.when.is_empty() {
            match eval_when(&r.when, sender, target, request) {
                Ok(true) => {}
                _ => continue,
            }
        }
        if r.effect.eq_ignore_ascii_case("Deny") {
            if d.denying_rule.is_empty() {
                d.denying_rule = r.name.clone();
            }
        } else {
            if d.allowing_rule.is_empty() {
                d.allowing_rule = r.name.clone();
            }
        }
    }
    if !d.denying_rule.is_empty() {
        d.matched_rule = d.denying_rule.clone();
        return d;
    }
    if !d.allowing_rule.is_empty() {
        d.allow = true;
        d.matched_rule = d.allowing_rule.clone();
    }
    d
}

// ---------------------------------------------------------------------------
// CEL-subset parser and evaluator (mirror of internal/a2a/policy.go)
// ---------------------------------------------------------------------------

#[derive(Debug, Clone, PartialEq)]
enum TokKind {
    Eof,
    Ident,
    Int,
    Str,
    Bool,
    Op,
    Paren,
}

#[derive(Debug, Clone)]
struct Tok {
    kind: TokKind,
    text: String,
}

fn is_cel_space(c: u8) -> bool {
    matches!(c, b' ' | b'\t' | b'\n' | b'\r')
}

fn is_cel_ident(c: u8) -> bool {
    c.is_ascii_alphanumeric() || c == b'_'
}

fn lex_cel(src: &str) -> Result<Vec<Tok>, String> {
    let b = src.as_bytes();
    let mut toks = Vec::new();
    let mut i = 0;
    while i < b.len() {
        while i < b.len() && is_cel_space(b[i]) {
            i += 1;
        }
        if i >= b.len() {
            break;
        }
        let c = b[i];
        if c.is_ascii_alphabetic() || c == b'_' {
            let start = i;
            while i < b.len() && is_cel_ident(b[i]) {
                i += 1;
            }
            let word = &src[start..i];
            match word {
                "true" | "false" => toks.push(Tok {
                    kind: TokKind::Bool,
                    text: word.to_string(),
                }),
                // Explicitly-unsupported CEL constructs: fail the parse so the
                // rule is dropped at compile time and never grants.
                "in" | "has" | "contains" | "startsWith" | "endsWith" | "matches" | "now" => {
                    return Err(format!(
                        "a2a policy: unsupported CEL construct {word:?} at offset {start}"
                    ))
                }
                _ => toks.push(Tok {
                    kind: TokKind::Ident,
                    text: word.to_string(),
                }),
            }
            continue;
        }
        if c.is_ascii_digit() || c == b'-' {
            let start = i;
            if c == b'-' {
                if i + 1 >= b.len() || !b[i + 1].is_ascii_digit() {
                    return Err(format!("a2a policy: unexpected '-' at offset {start}"));
                }
                i += 1;
            }
            while i < b.len() && b[i].is_ascii_digit() {
                i += 1;
            }
            toks.push(Tok {
                kind: TokKind::Int,
                text: src[start..i].to_string(),
            });
            continue;
        }
        if c == b'"' {
            let start = i;
            i += 1;
            let mut s = String::new();
            let mut closed = false;
            while i < b.len() {
                if b[i] == b'"' {
                    i += 1;
                    closed = true;
                    break;
                }
                if b[i] == b'\\' && i + 1 < b.len() {
                    i += 1;
                    match b[i] {
                        b'n' => s.push('\n'),
                        b't' => s.push('\t'),
                        other => s.push(other as char),
                    }
                    i += 1;
                    continue;
                }
                s.push(b[i] as char);
                i += 1;
            }
            if !closed {
                return Err(format!("a2a policy: unterminated string at offset {start}"));
            }
            toks.push(Tok {
                kind: TokKind::Str,
                text: s,
            });
            continue;
        }
        if c == b'(' || c == b')' {
            toks.push(Tok {
                kind: TokKind::Paren,
                text: (c as char).to_string(),
            });
            i += 1;
            continue;
        }
        if c == b'.' {
            toks.push(Tok {
                kind: TokKind::Op,
                text: ".".to_string(),
            });
            i += 1;
            continue;
        }
        if matches!(c, b'=' | b'!' | b'<' | b'>' | b'&' | b'|') {
            let start = i;
            let two = if i + 1 < b.len() {
                &src[start..start + 2]
            } else {
                ""
            };
            match two {
                "==" | "!=" | "<=" | ">=" | "&&" | "||" => {
                    toks.push(Tok {
                        kind: TokKind::Op,
                        text: two.to_string(),
                    });
                    i += 2;
                }
                "=" => {
                    return Err(format!(
                        "a2a policy: single '=' at offset {start} (use '==')"
                    ))
                }
                "&" | "|" => {
                    return Err(format!(
                        "a2a policy: single '{}' at offset {start} (use '{}{}')",
                        c as char, c as char, c as char
                    ))
                }
                _ => {
                    if matches!(c, b'!' | b'<' | b'>') {
                        toks.push(Tok {
                            kind: TokKind::Op,
                            text: (c as char).to_string(),
                        });
                        i += 1;
                    } else {
                        return Err(format!("a2a policy: unexpected {two:?} at offset {start}"));
                    }
                }
            }
            continue;
        }
        return Err(format!(
            "a2a policy: unexpected character {:?} at offset {i}",
            (c as char)
        ));
    }
    toks.push(Tok {
        kind: TokKind::Eof,
        text: String::new(),
    });
    Ok(toks)
}

#[derive(Debug, Clone)]
enum Node {
    Bin {
        op: String,
        left: Box<Node>,
        right: Box<Node>,
    },
    Not(Box<Node>),
    Field {
        root: String,
        name: String,
    },
    Literal {
        kind: TokKind,
        text: String,
        num: i64,
    },
}

struct Parser {
    toks: Vec<Tok>,
    pos: usize,
}

impl Parser {
    fn peek(&self) -> &Tok {
        &self.toks[self.pos]
    }
    fn next(&mut self) -> Tok {
        let t = self.toks[self.pos].clone();
        self.pos += 1;
        t
    }
    fn expect_op(&mut self, op: &str) -> bool {
        if self.peek().kind == TokKind::Op && self.peek().text == op {
            self.pos += 1;
            true
        } else {
            false
        }
    }

    fn parse_or(&mut self) -> Result<Node, String> {
        let mut left = self.parse_and()?;
        while self.expect_op("||") {
            let right = self.parse_and()?;
            left = Node::Bin {
                op: "||".to_string(),
                left: Box::new(left),
                right: Box::new(right),
            };
        }
        Ok(left)
    }

    fn parse_and(&mut self) -> Result<Node, String> {
        let mut left = self.parse_not()?;
        while self.expect_op("&&") {
            let right = self.parse_not()?;
            left = Node::Bin {
                op: "&&".to_string(),
                left: Box::new(left),
                right: Box::new(right),
            };
        }
        Ok(left)
    }

    fn parse_not(&mut self) -> Result<Node, String> {
        if self.expect_op("!") {
            let x = self.parse_not()?;
            return Ok(Node::Not(Box::new(x)));
        }
        self.parse_comparison()
    }

    fn parse_comparison(&mut self) -> Result<Node, String> {
        let left = self.parse_operand()?;
        let t = self.peek().clone();
        if t.kind == TokKind::Op && is_comparison_op(&t.text) {
            self.pos += 1;
            let right = self.parse_operand()?;
            return Ok(Node::Bin {
                op: t.text,
                left: Box::new(left),
                right: Box::new(right),
            });
        }
        Ok(left)
    }

    fn parse_operand(&mut self) -> Result<Node, String> {
        let t = self.next();
        match t.kind {
            TokKind::Paren => {
                if t.text != "(" {
                    return Err(format!("a2a policy: unexpected {:?}", t.text));
                }
                let n = self.parse_or()?;
                let cl = self.next();
                if cl.kind != TokKind::Paren || cl.text != ")" {
                    return Err("a2a policy: missing ')'".to_string());
                }
                Ok(n)
            }
            TokKind::Ident => {
                let root = t.text;
                if root != "request" && root != "sender" && root != "target" {
                    return Err(format!(
                        "a2a policy: unknown variable {root:?} (supported: request, sender, target)"
                    ));
                }
                let dot = self.next();
                if dot.kind != TokKind::Op || dot.text != "." {
                    return Err(format!("a2a policy: expected '.' after {root:?}"));
                }
                let name = self.next();
                if name.kind != TokKind::Ident {
                    return Err("a2a policy: expected field name".to_string());
                }
                Ok(Node::Field {
                    root,
                    name: name.text,
                })
            }
            TokKind::Int => {
                let num: i64 = t
                    .text
                    .parse()
                    .map_err(|_| format!("a2a policy: invalid integer {:?}", t.text))?;
                Ok(Node::Literal {
                    kind: TokKind::Int,
                    text: t.text,
                    num,
                })
            }
            TokKind::Str => Ok(Node::Literal {
                kind: TokKind::Str,
                text: t.text,
                num: 0,
            }),
            TokKind::Bool => Ok(Node::Literal {
                kind: TokKind::Bool,
                text: t.text,
                num: 0,
            }),
            _ => Err(format!("a2a policy: unexpected token {:?}", t.text)),
        }
    }
}

fn is_comparison_op(op: &str) -> bool {
    matches!(op, "==" | "!=" | "<" | "<=" | ">" | ">=")
}

/// Parses the subset into an AST rooted at a boolean expression.
fn parse_cel(src: &str) -> Result<Node, String> {
    let toks = lex_cel(src)?;
    let mut p = Parser { toks, pos: 0 };
    let n = p.parse_or()?;
    if p.peek().kind != TokKind::Eof {
        return Err(format!("a2a policy: unexpected token {:?}", p.peek().text));
    }
    Ok(n)
}

#[derive(Debug, Clone, PartialEq)]
enum CelValue {
    Int(i64),
    Str(String),
    Bool(bool),
}

fn principal_field(name: &str, p: &Principal) -> Result<CelValue, String> {
    match name {
        "team" => Ok(CelValue::Str(p.team.clone())),
        "role" => Ok(CelValue::Str(p.role.clone())),
        "principalKind" => Ok(CelValue::Str(p.kind.clone())),
        "namespace" => Ok(CelValue::Str(p.namespace.clone())),
        "name" => Ok(CelValue::Str(p.name.clone())),
        "agent" => Ok(CelValue::Str(p.agent.clone())),
        "spiffe" => Ok(CelValue::Str(p.spiffe.clone())),
        // Mirrors the Go side (`principalField`): an unknown principal field
        // is an error so the rule fails closed.
        _ => Err(format!("a2a policy: unknown principal field {name:?}")),
    }
}

fn field_value(
    root: &str,
    name: &str,
    sender: &Principal,
    target: &Principal,
    request: &RequestContext,
) -> Result<CelValue, String> {
    match root {
        "request" => match name {
            "hop" => Ok(CelValue::Int(request.hop)),
            "size" => Ok(CelValue::Int(request.size)),
            "time" => Ok(CelValue::Int(request.time)),
            "state" => Ok(CelValue::Str(request.state.clone())),
            // Mirrors the Go side (`fieldValue`): an unknown request field is
            // an error so the rule fails closed.
            _ => Err(format!("a2a policy: unknown field {root}.{name}")),
        },
        "sender" => principal_field(name, sender),
        "target" => principal_field(name, target),
        _ => Err(format!("a2a policy: unknown field root {root:?}")),
    }
}

fn compare_values(op: &str, l: &CelValue, r: &CelValue) -> Result<bool, String> {
    match (l, r) {
        (CelValue::Int(a), CelValue::Int(b)) => match op {
            "==" => Ok(a == b),
            "!=" => Ok(a != b),
            "<" => Ok(a < b),
            "<=" => Ok(a <= b),
            ">" => Ok(a > b),
            ">=" => Ok(a >= b),
            _ => Err(format!("a2a policy: unsupported operator {op:?}")),
        },
        (CelValue::Str(a), CelValue::Str(b)) => match op {
            "==" => Ok(a == b),
            "!=" => Ok(a != b),
            "<" => Ok(a < b),
            "<=" => Ok(a <= b),
            ">" => Ok(a > b),
            ">=" => Ok(a >= b),
            _ => Err(format!("a2a policy: unsupported operator {op:?}")),
        },
        (CelValue::Bool(a), CelValue::Bool(b)) => match op {
            "==" => Ok(a == b),
            "!=" => Ok(a != b),
            _ => Err(format!(
                "a2a policy: unsupported operator {op:?} for booleans"
            )),
        },
        // Mismatched types: false (never an error), so the rule fails closed.
        _ => Ok(false),
    }
}

fn eval_value(
    n: &Node,
    sender: &Principal,
    target: &Principal,
    request: &RequestContext,
) -> Result<CelValue, String> {
    match n {
        Node::Literal { kind, text, num } => match kind {
            TokKind::Int => Ok(CelValue::Int(*num)),
            TokKind::Str => Ok(CelValue::Str(text.clone())),
            TokKind::Bool => Ok(CelValue::Bool(text == "true")),
            _ => Err("a2a policy: expression does not evaluate to a value".to_string()),
        },
        Node::Field { root, name } => field_value(root, name, sender, target, request),
        _ => Err("a2a policy: expression does not evaluate to a value".to_string()),
    }
}

/// Evaluates a parsed AST to a boolean. A bare (non-boolean) literal or field
/// is not a condition -- it errors so the rule fails closed.
fn eval_cel(
    n: &Node,
    sender: &Principal,
    target: &Principal,
    request: &RequestContext,
) -> Result<bool, String> {
    match n {
        Node::Literal { kind, text, .. } => {
            if *kind == TokKind::Bool {
                return Ok(text == "true");
            }
            Err("a2a policy: a bare literal is not a condition".to_string())
        }
        Node::Not(x) => {
            let b = eval_cel(x, sender, target, request)?;
            Ok(!b)
        }
        Node::Bin { op, left, right } => match op.as_str() {
            "&&" => {
                let l = eval_cel(left, sender, target, request)?;
                if !l {
                    return Ok(false);
                }
                eval_cel(right, sender, target, request)
            }
            "||" => {
                let l = eval_cel(left, sender, target, request)?;
                if l {
                    return Ok(true);
                }
                eval_cel(right, sender, target, request)
            }
            _ => {
                let l = eval_value(left, sender, target, request)?;
                let r = eval_value(right, sender, target, request)?;
                compare_values(op, &l, &r)
            }
        },
        Node::Field { .. } => Err("a2a policy: a bare field is not a condition".to_string()),
    }
}

/// Parses and evaluates a `when` expression (SUBSET_SUPPORTED). Returns
/// `Ok(false)` for a malformed expression or an unknown field, so a bad rule
/// never grants access (fail closed). Mirrors `internal/a2a.EvalWhen`.
pub fn eval_when(
    expr: &str,
    sender: &Principal,
    target: &Principal,
    request: &RequestContext,
) -> Result<bool, String> {
    let node = parse_cel(expr)?;
    eval_cel(&node, sender, target, request)
}

// ---------------------------------------------------------------------------
// The enforcer (bundle cache + fail-closed staleness)
// ---------------------------------------------------------------------------

/// The enforcing view over a fetched bundle: the parsed bundle plus the local
/// clock at fetch time, so staleness can be computed without touching
/// `PolicyBundle` again.
#[derive(Debug, Clone)]
struct BundleState {
    bundle: PolicyBundle,
    fetched_at_unix: i64,
    issued_unix: i64,
}

impl BundleState {
    fn new(bundle: PolicyBundle, now_unix: i64) -> Self {
        let issued_unix = chrono::DateTime::parse_from_rfc3339(&bundle.issued_at)
            .map(|dt| dt.timestamp())
            .unwrap_or(0);
        BundleState {
            bundle,
            fetched_at_unix: now_unix,
            issued_unix,
        }
    }

    /// True when the bundle carries at least one non-built-in rule, i.e. the
    /// operator has published an A2APolicy object and the data plane must
    /// enforce policy (mixed-mode switch, SPEC M8).
    fn policy_mode(&self) -> bool {
        self.bundle.rules.iter().any(|r| !r.is_builtin())
    }

    /// True when the bundle is older than [`MAX_STALE_SECS`] (fail closed).
    fn stale(&self, now_unix: i64, max_stale_secs: u64) -> bool {
        // The bundle's own issuedAt is authoritative for age; the fetch time
        // is a ceiling so a malformed/absent issuedAt still fails closed.
        let issued = if self.issued_unix > 0 {
            self.issued_unix
        } else {
            self.fetched_at_unix
        };
        let age = now_unix.saturating_sub(issued);
        age > max_stale_secs as i64
    }
}

/// The process-wide PEP: a lazily-initialized bundle cache read by the router
/// auth layers and refreshed from the operator by the discovery bootstrap.
#[derive(Clone, Default)]
pub struct PolicyEnforcer {
    state: Arc<RwLock<Option<BundleState>>>,
}

impl PolicyEnforcer {
    pub fn new() -> Self {
        Self::default()
    }

    /// Installs a freshly fetched bundle, refusing to go BACKWARDS in
    /// `revision` or `revocationEpoch` (no rollback). Returns `true` when a
    /// bundle is currently installed (new or retained).
    pub fn install(&self, bundle: PolicyBundle, now_unix: i64) -> bool {
        let mut slot = self.state.write().unwrap_or_else(|e| e.into_inner());
        if let Some(cur) = slot.as_ref() {
            if bundle.revision < cur.bundle.revision
                || bundle.revocation_epoch < cur.bundle.revocation_epoch
            {
                return true;
            }
        }
        *slot = Some(BundleState::new(bundle, now_unix));
        true
    }

    /// True when no bundle has been installed yet.
    pub fn is_empty(&self) -> bool {
        self.state.read().map(|s| s.is_none()).unwrap_or(true)
    }

    /// Whether `subject` (a ServiceAccount subject) is on the bundle's
    /// revocation list: a revoked subject is never authorized.
    pub fn is_revoked(&self, subject: &str) -> bool {
        self.state
            .read()
            .ok()
            .and_then(|s| s.as_ref().map(|b| b.bundle.revoked.contains_key(subject)))
            .unwrap_or(false)
    }

    /// The installed bundle (a clone), when one is installed.
    pub fn bundle(&self) -> Option<PolicyBundle> {
        self.state
            .read()
            .ok()
            .and_then(|s| s.as_ref().map(|b| b.bundle.clone()))
    }

    /// True when the operator has published A2APolicy objects (non-builtin
    /// rules); false keeps today's (mixed) behaviour.
    pub fn policy_mode(&self) -> bool {
        self.state
            .read()
            .ok()
            .and_then(|s| s.as_ref().map(BundleState::policy_mode))
            .unwrap_or(false)
    }

    /// True when the enforced bundle is staler than `max_stale_secs` and the
    /// PEP must fail closed: a stale bundle with A2APolicy objects cannot
    /// authorize new sends.
    pub fn stale(&self, now_unix: i64, max_stale_secs: u64) -> bool {
        self.state
            .read()
            .ok()
            .and_then(|s| s.as_ref().map(|b| b.stale(now_unix, max_stale_secs)))
            .unwrap_or(false)
    }

    /// Resolves a principal by ServiceAccount subject. `None` when unknown.
    pub fn principal_by_subject(&self, subject: &str) -> Option<Principal> {
        self.state.read().ok().and_then(|s| {
            s.as_ref()
                .and_then(|b| b.bundle.principals.get(subject).cloned())
        })
    }

    /// Resolves a principal by name and (optionally) namespace, preferring the
    /// first exact (name, namespace) match and falling back to a unique-name
    /// match. `None` when no principal matches.
    pub fn principal_by_name(&self, name: &str, ns: Option<&str>) -> Option<Principal> {
        let s = self.state.read().ok()?.as_ref()?.bundle.clone();
        let mut by_name: Vec<Principal> = s
            .principals
            .values()
            .filter(|p| p.name == name)
            .cloned()
            .collect();
        if let Some(ns) = ns {
            if let Some(p) = by_name.iter().find(|p| p.namespace == ns) {
                return Some(p.clone());
            }
        }
        if by_name.len() == 1 {
            return by_name.pop();
        }
        None
    }

    /// Evaluates `action` for (sender, target) and returns the decision.
    /// Mirrors `internal/a2a.Decide` with the request context converted to
    /// Unix epoch seconds.
    pub fn evaluate(
        &self,
        sender: &Principal,
        target: &Principal,
        action: &str,
        request: &RequestContext,
    ) -> Decision {
        let (rules, issued_at) = match self.state.read() {
            Ok(s) => s
                .as_ref()
                .map(|s| (s.bundle.rules.clone(), s.issued_unix))
                .unwrap_or_default(),
            Err(_) => (Vec::new(), 0),
        };
        decide_at(
            &rules,
            sender,
            target,
            action,
            request,
            issued_at,
            request.time,
        )
    }

    /// Feesable helper used by the auth layers: is `action` permitted for
    /// `sender_name -> target_name`? `False` (fail closed) when policy mode is
    /// active but the principals cannot be resolved, or when the bundle is
    /// stale.
    pub fn action_permitted(
        &self,
        sender_name: &str,
        target_name: &str,
        action: &str,
        request: &RequestContext,
        now_unix: i64,
        max_stale_secs: u64,
    ) -> bool {
        if self.stale(now_unix, max_stale_secs) {
            // Fail closed: a missing or stale bundle must not authorize.
            return false;
        }
        if self.is_revoked(sender_name) {
            return false;
        }
        let Some(sender) = self
            .principal_by_subject(sender_name)
            .or_else(|| self.principal_by_name(sender_name, None))
        else {
            return false;
        };
        if !sender.service_account.is_empty()
            && self.is_revoked(&format!(
                "system:serviceaccount:{}:{}",
                sender.namespace, sender.service_account
            ))
        {
            return false;
        }
        let ns = (!sender.namespace.is_empty()).then_some(sender.namespace.as_str());
        let Some(target) = self
            .principal_by_subject(target_name)
            .or_else(|| self.principal_by_name(target_name, ns))
        else {
            return false;
        };
        let (rules, issued_at) = match self.state.read() {
            Ok(s) => s
                .as_ref()
                .map(|s| (s.bundle.rules.clone(), s.issued_unix))
                .unwrap_or_default(),
            Err(_) => (Vec::new(), 0),
        };
        decide_at(
            &rules, &sender, &target, action, request, issued_at, now_unix,
        )
        .allow
    }
}

/// The process-wide policy enforcer, mirroring the `jobset::global_registry`
/// pattern. Lazily initialized; tests may install an isolated one per thread.
static GLOBAL_ENFORCER: std::sync::Mutex<Option<Arc<PolicyEnforcer>>> = std::sync::Mutex::new(None);

#[cfg(test)]
thread_local! {
    static TEST_LOCAL_ENFORCER: std::cell::RefCell<Option<Arc<PolicyEnforcer>>> =
        const { std::cell::RefCell::new(None) };
}

/// The process-wide [`PolicyEnforcer`], created on first use.
pub fn global_enforcer() -> Arc<PolicyEnforcer> {
    #[cfg(test)]
    if let Some(local) = TEST_LOCAL_ENFORCER.with(|c| c.borrow().clone()) {
        return local;
    }
    let mut slot = GLOBAL_ENFORCER.lock().unwrap_or_else(|e| e.into_inner());
    if slot.is_none() {
        *slot = Some(Arc::new(PolicyEnforcer::new()));
    }
    slot.as_ref().cloned().expect("enforcer initialized above")
}

/// The effective fail-closed staleness bound from the environment (SPEC §9.2
/// `a2a.max_stale_secs`), defaulting to [`MAX_STALE_SECS`].
pub fn max_stale_secs_from_env() -> u64 {
    std::env::var(A2A_MAX_STALE_SECS_ENV)
        .ok()
        .and_then(|v| v.trim().parse::<u64>().ok())
        .filter(|v| *v > 0)
        .unwrap_or(MAX_STALE_SECS)
}

/// Fetches the policy bundle from the operator (SPEC §7.9
/// `GET /a2a/v1/policy`). `since` makes the operator answer 304 when the
/// caller already has that revision. Returns `Ok(None)` on 304 (unchanged).
pub async fn fetch_policy_bundle(
    operator_url: &str,
    token: Option<&str>,
    since: Option<i64>,
) -> Result<Option<PolicyBundle>, DiscoveryError> {
    let url = format!(
        "{}/api/v1/a2a/v1/policy",
        operator_url.trim_end_matches('/')
    );
    let client = super::client::builder_with_server_ca()
        .map_err(DiscoveryError::Directory)?
        .connect_timeout(super::client::A2A_CONNECT_TIMEOUT)
        .timeout(super::client::A2A_REQUEST_TIMEOUT)
        .build()
        .map_err(|e| DiscoveryError::Directory(format!("failed to build HTTP client: {e}")))?;

    let mut req = client.get(&url);
    if let Some(tok) = token {
        if let Ok(v) = reqwest::header::HeaderValue::from_str(&format!("Bearer {tok}")) {
            req = req.header(reqwest::header::AUTHORIZATION, v);
        }
    }
    if let Some(since) = since {
        req = req.query(&[("since", since.to_string())]);
    }
    let resp = req
        .send()
        .await
        .map_err(|e| DiscoveryError::Directory(format!("request {url}: {e}")))?;
    if resp.status() == reqwest::StatusCode::NOT_MODIFIED {
        return Ok(None);
    }
    if !resp.status().is_success() {
        let status = resp.status();
        let body = resp.text().await.unwrap_or_default();
        return Err(DiscoveryError::Directory(format!(
            "operator policy returned {status}: {body}"
        )));
    }
    let bundle: PolicyBundle = resp
        .json()
        .await
        .map_err(|e| DiscoveryError::Directory(format!("invalid policy bundle: {e}")))?;
    Ok(Some(bundle))
}

/// Installs a freshly fetched bundle into the process-wide enforcer, refusing
/// to roll back. Returns `true` when a bundle is installed.
pub fn install_global(bundle: PolicyBundle) -> bool {
    let enforcer = global_enforcer();
    let now = crate::core::a2a::inbox::now_unix() as i64;
    enforcer.install(bundle, now)
}

/// The operator endpoint + mesh token captured at mesh bootstrap, so the
/// background refresh loop and the synchronous unknown-principal pull can
/// reach the operator without threading the values through every call site.
#[derive(Debug, Clone)]
pub struct BootstrapCtx {
    /// Operator base URL (SPEC §9.2 `a2a.operator_url`).
    pub operator_url: String,
    /// The daemon's ServiceAccount mesh token, if any.
    pub token: Option<String>,
}

static BOOTSTRAP: std::sync::Mutex<Option<BootstrapCtx>> = std::sync::Mutex::new(None);

/// Records the operator endpoint + token for the PEP (called once at mesh
/// bootstrap). A `None`/empty operator URL keeps a previous bootstrap.
pub fn set_bootstrap(operator_url: String, token: Option<String>) {
    if operator_url.trim().is_empty() {
        return;
    }
    let mut slot = BOOTSTRAP.lock().unwrap_or_else(|e| e.into_inner());
    *slot = Some(BootstrapCtx {
        operator_url,
        token,
    });
}

/// The recorded operator endpoint + token, if any.
fn bootstrap() -> Option<BootstrapCtx> {
    BOOTSTRAP.lock().unwrap_or_else(|e| e.into_inner()).clone()
}

/// One refresh round: fetch the bundle with `since` = the current revision and
/// install any change. Silent when there is no operator bootstrap or the
/// operator answers 304. `Ok(true)` when a (possibly unchanged) bundle is now
/// installed.
pub async fn refresh_policy_once() -> bool {
    let Some(ctx) = bootstrap() else {
        return false;
    };
    let since = global_enforcer().bundle().map(|b| b.revision);
    match fetch_policy_bundle(&ctx.operator_url, ctx.token.as_deref(), since).await {
        Ok(Some(bundle)) => {
            crate::logging::succeeded("policy:refresh");
            install_global(bundle)
        }
        Ok(None) => {
            crate::logging::succeeded("policy:refresh");
            true // 304: unchanged, still installed
        }
        Err(err) => {
            crate::logging::fail_event(
                tracing::Level::WARN,
                "policy:refresh",
                &crate::logging::FailureContext {
                    component: "a2a",
                    msg: "operator policy refresh failed",
                    ..Default::default()
                },
                "retry",
                &err.to_string(),
            );
            false
        }
    }
}

/// The background refresh loop (SPEC §7.9 distribution: daemons "pull it over
/// the authenticated channel"). The operator answers `?since=<rev>` with 304
/// when the caller already has the revision; there is no SSE/long-poll for the
/// bundle, so the loop is a short-interval poll that is cheap because every
/// unchanged round is 304. Failures are logged and the loop keeps running: a
/// bundle already installed keeps enforcing (and fails closed once it crosses
/// [`MAX_STALE_SECS`] because the request path re-checks staleness on every
/// evaluation).
pub fn spawn_refresh_loop() {
    static STARTED: std::sync::Once = std::sync::Once::new();
    STARTED.call_once(|| {
        tokio::spawn(async move {
            let mut interval = tokio::time::interval(std::time::Duration::from_secs(30));
            interval.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
            loop {
                interval.tick().await;
                refresh_policy_once().await;
            }
        });
    });
}

/// The synchronous pull on an unknown principal: when policy mode is active and
/// `name` is not (yet) a principal of the cached bundle, fetch once from the
/// operator, so a freshly-started job can talk at once (SPEC §7.9
/// distribution). No-op when the principal is already known or there is no
/// operator bootstrap. The caller re-checks afterward -- a still-unknown
/// principal fails closed.
pub async fn ensure_principal(name: &str) {
    let enforcer = global_enforcer();
    if !enforcer.policy_mode() {
        return;
    }
    if enforcer.principal_by_name(name, None).is_some() {
        return;
    }
    refresh_policy_once().await;
}

/// Forwards the starter's mesh token to the operator's attested job
/// registration endpoint (`POST /api/v1/a2a/v1/jobs`), so the operator
/// verifies the starter via TokenReview and stamps `kubeadp.io/a2a-lineage`.
pub async fn register_attested_job(
    job_id: &str,
    namespace: &str,
    starter_token: &str,
) -> Result<(), String> {
    let Some(ctx) = bootstrap() else {
        return Err("operator bootstrap not configured".to_string());
    };
    let url = format!(
        "{}/api/v1/a2a/v1/jobs",
        ctx.operator_url.trim_end_matches('/')
    );
    let client = super::client::builder_with_server_ca()?
        .timeout(std::time::Duration::from_secs(10))
        .build()
        .map_err(|e| format!("http client: {e}"))?;
    let mut req = client.post(&url).json(&serde_json::json!({
        "jobId": job_id,
        "namespace": namespace,
        "starterToken": starter_token,
    }));
    if let Some(tok) = ctx.token.as_deref() {
        req = req.bearer_auth(tok);
    }
    let resp = req.send().await.map_err(|e| format!("send: {e}"))?;
    if !resp.status().is_success() {
        return Err(format!("operator returned {}", resp.status()));
    }
    Ok(())
}

#[cfg(test)]
/// Resets the thread-local enforcer and installs `bundle` into a fresh
/// enforcer. Lets the HTTP-layer router tests in `mod.rs` prove policy
/// enforcement through the real request path.
pub fn test_reset_and_install(bundle: PolicyBundle) -> Arc<PolicyEnforcer> {
    let enforcer = Arc::new(PolicyEnforcer::new());
    let now = crate::core::a2a::inbox::now_unix() as i64;
    enforcer.install(bundle, now);
    TEST_LOCAL_ENFORCER.with(|c| *c.borrow_mut() = Some(enforcer.clone()));
    enforcer
}

#[cfg(test)]
/// Clears the thread-local enforcer (so a test does not leak policy into the
/// next one).
pub fn test_reset_enforcer() {
    TEST_LOCAL_ENFORCER.with(|c| *c.borrow_mut() = None);
}

#[cfg(test)]
mod tests {
    use super::*;

    fn principal(name: &str, team: &str, kind: &str) -> Principal {
        Principal {
            name: name.to_string(),
            namespace: "ns1".to_string(),
            kind: kind.to_string(),
            agent: name.to_string(),
            team: team.to_string(),
            role: "worker".to_string(),
            service_account: format!("sa-{name}"),
            spiffe: String::new(),
            job_id: String::new(),
            labels: HashMap::new(),
        }
    }

    fn alias_rule(
        name: &str,
        effect: &str,
        from: Option<PrincipalSelector>,
        to: Option<PrincipalSelector>,
        actions: Vec<&str>,
        when: &str,
    ) -> PolicyRule {
        PolicyRule {
            name: name.to_string(),
            effect: effect.to_string(),
            from,
            to,
            actions: actions.into_iter().map(|s| s.to_string()).collect(),
            when: when.to_string(),
            ttl_seconds: 0,
        }
    }

    #[test]
    fn selector_matches_and_empty_matches_all() {
        let a = principal("a", "team-x", KIND_AGENT);
        let s = PrincipalSelector {
            team: "team-x".to_string(),
            ..Default::default()
        };
        assert!(s.matches(&a));
        let s2 = PrincipalSelector {
            team: "team-y".to_string(),
            ..Default::default()
        };
        assert!(!s2.matches(&a));
        assert!(PrincipalSelector::default().matches(&a));
    }

    #[test]
    fn spiffe_glob_matches() {
        assert!(spiffe_match("spiffe://example/*", "spiffe://example/ns/sa"));
        assert!(spiffe_match("*", "spiffe://anything"));
        assert!(!spiffe_match("*", ""));
        assert!(!spiffe_match("spiffe://example/a", "spiffe://example/b"));
    }

    #[test]
    fn deny_wins_over_allow() {
        let rules = vec![
            alias_rule("allow-a", "Allow", None, None, vec![ACTION_SEND], ""),
            alias_rule("deny-a", "Deny", None, None, vec![ACTION_SEND], ""),
        ];
        let sender = principal("sender", "t", KIND_AGENT);
        let target = principal("target", "t", KIND_AGENT);
        let req = RequestContext {
            hop: 0,
            size: 10,
            time: 0,
            state: String::new(),
        };
        let d = decide(&rules, &sender, &target, ACTION_SEND, &req);
        assert!(!d.allow);
        assert_eq!(d.denying_rule, "deny-a");
        assert_eq!(d.matched_rule, "deny-a");
    }

    #[test]
    fn no_matching_allow_is_denial() {
        // Only an allow for a different action.
        let rules = vec![alias_rule(
            "only-reply",
            "Allow",
            None,
            None,
            vec![ACTION_REPLY],
            "",
        )];
        let sender = principal("sender", "t", KIND_AGENT);
        let target = principal("target", "t", KIND_AGENT);
        let req = RequestContext {
            hop: 0,
            size: 10,
            time: 0,
            state: String::new(),
        };
        let d = decide(&rules, &sender, &target, ACTION_SEND, &req);
        assert!(!d.allow);
        assert!(d.allowing_rule.is_empty());
    }

    #[test]
    fn when_expr_filters_to_team_and_hop() {
        let rules = vec![alias_rule(
            "hops-lt-3",
            "Allow",
            None,
            None,
            vec![ACTION_SEND],
            "sender.team == \"team-x\" && request.hop < 3 && target.name == \"target\"",
        )];
        let sender = principal("sender", "team-x", KIND_AGENT);
        let target = principal("target", "t", KIND_AGENT);
        let req = RequestContext {
            hop: 1,
            size: 10,
            time: 100,
            state: String::new(),
        };
        let d = decide(&rules, &sender, &target, ACTION_SEND, &req);
        assert!(d.allow, "matching when must allow");
        assert_eq!(d.allowing_rule, "hops-lt-3");

        let req3 = RequestContext {
            hop: 4,
            size: 10,
            time: 100,
            state: String::new(),
        };
        let d3 = decide(&rules, &sender, &target, ACTION_SEND, &req3);
        assert!(!d3.allow, "hop >= 3 must not match");

        let other = principal("other", "team-y", KIND_AGENT);
        let req2 = RequestContext {
            hop: 1,
            size: 10,
            time: 100,
            state: String::new(),
        };
        let d2 = decide(&rules, &other, &target, ACTION_SEND, &req2);
        assert!(!d2.allow, "wrong team must not match");
    }

    #[test]
    fn bad_when_fails_closed() {
        let rules = vec![alias_rule(
            "bad",
            "Allow",
            None,
            None,
            vec![ACTION_SEND],
            "sender.country == \"DE\"",
        )];
        let sender = principal("sender", "t", KIND_AGENT);
        let target = principal("target", "t", KIND_AGENT);
        let req = RequestContext {
            hop: 0,
            size: 10,
            time: 0,
            state: String::new(),
        };
        let d = decide(&rules, &sender, &target, ACTION_SEND, &req);
        assert!(!d.allow, "a rule with an unsupported field must not grant");
    }

    #[test]
    fn lexer_rejects_single_equals_and_unknown_fields() {
        assert!(parse_cel("sender.team == \"x\"").is_ok());
        assert!(parse_cel("sender.team = \"x\"").is_err());
        assert!(parse_cel("sender.team == \"x\" && (request.hop < 3 || !false)").is_ok());
        assert!(
            parse_cel("has(sender.team)").is_err(),
            "has() is unsupported"
        );
        assert!(parse_cel("request.now == 1").is_err(), "now is unsupported");
    }

    #[test]
    fn enforcer_policy_mode_and_fail_closed_stale() {
        let e = PolicyEnforcer::new();
        assert!(!e.policy_mode());

        let rules = vec![alias_rule(
            "deny-all-interrupt",
            "Deny",
            None,
            None,
            vec![ACTION_INTERRUPT],
            "",
        )];
        // Empty issuedAt so staleness is computed from the WHOLESALE fetch
        // clock (deterministic regardless of the host wall clock).
        let bundle = PolicyBundle {
            revision: 1,
            issued_at: String::new(),
            operator: "kubeadp-operator".to_string(),
            principals: HashMap::new(),
            rules,
            revocation_epoch: 0,
            revoked: HashMap::new(),
            sha256: String::new(),
            ..Default::default()
        };
        // Install at fetch time 1000; evaluate at now 1500 (age 500).
        e.install(bundle, 1000);
        assert!(e.policy_mode());

        let now = 1500;
        assert!(e.stale(now, 1), "age 500 > maxStale 1 -> stale");
        assert!(!e.stale(now, 900), "age 500 <= maxStale 900 -> fresh");
        let sender = principal("sender", "t", KIND_AGENT);
        let target = principal("target", "t", KIND_AGENT);
        let req = RequestContext {
            hop: 0,
            size: 10,
            time: now,
            state: String::new(),
        };
        let d = decide(
            &e.bundle().unwrap().rules,
            &sender,
            &target,
            ACTION_INTERRUPT,
            &req,
        );
        assert!(!d.allow);
        assert_eq!(d.denying_rule, "deny-all-interrupt");
    }

    #[test]
    fn enforcer_never_rolls_back() {
        let e = PolicyEnforcer::new();
        let mk = |rev: i64| PolicyBundle {
            revision: rev,
            issued_at: String::new(),
            operator: "op".to_string(),
            principals: HashMap::new(),
            rules: Vec::new(),
            revocation_epoch: rev,
            revoked: HashMap::new(),
            sha256: String::new(),
            ..Default::default()
        };
        e.install(mk(5), 1000);
        assert!(
            e.install(mk(3), 1001),
            "an install always reports installed"
        );
        assert_eq!(e.bundle().unwrap().revision, 5, "must not roll back");
    }

    #[test]
    fn decide_at_expires_ttl_allow_rule() {
        let sender = principal("a", "team-a", KIND_AGENT);
        let target = principal("b", "team-b", KIND_AGENT);
        let mut r = alias_rule("ttl-allow", "Allow", None, None, vec![ACTION_SEND], "");
        r.ttl_seconds = 60;
        let rules = vec![r];
        let req = RequestContext::default();

        assert!(decide_at(&rules, &sender, &target, ACTION_SEND, &req, 1000, 1059).allow);
        assert!(!decide_at(&rules, &sender, &target, ACTION_SEND, &req, 1000, 1060).allow);
    }

    #[test]
    fn enforcer_expires_ttl_allow_rule() {
        let e = PolicyEnforcer::new();
        let mut principals = HashMap::new();
        principals.insert(
            "system:serviceaccount:ns:a".to_string(),
            principal("a", "team-a", KIND_AGENT),
        );
        principals.insert(
            "system:serviceaccount:ns:b".to_string(),
            principal("b", "team-b", KIND_AGENT),
        );
        let mut r = alias_rule("ttl-allow", "Allow", None, None, vec![ACTION_SEND], "");
        r.ttl_seconds = 60;
        let bundle = PolicyBundle {
            revision: 1,
            issued_at: "1970-01-01T00:16:40Z".to_string(),
            operator: "op".to_string(),
            principals,
            rules: vec![r],
            revocation_epoch: 1,
            revoked: HashMap::new(),
            sha256: String::new(),
            ..Default::default()
        };
        e.install(bundle, 1000);
        let req = RequestContext::default();
        assert!(e.action_permitted("a", "b", ACTION_SEND, &req, 1059, 300));
        assert!(!e.action_permitted("a", "b", ACTION_SEND, &req, 1060, 300));
    }

    #[test]
    fn enforcer_refuses_revoked_subject() {
        let e = PolicyEnforcer::new();
        let mut principals = HashMap::new();
        principals.insert(
            "system:serviceaccount:ns1:sa-a".to_string(),
            principal("a", "team-a", KIND_AGENT),
        );
        principals.insert(
            "system:serviceaccount:ns1:sa-b".to_string(),
            principal("b", "team-b", KIND_AGENT),
        );
        let mut revoked = HashMap::new();
        revoked.insert(
            "system:serviceaccount:ns1:sa-a".to_string(),
            serde_json::json!({}),
        );
        let bundle = PolicyBundle {
            revision: 1,
            issued_at: "1970-01-01T00:16:40Z".to_string(),
            operator: "op".to_string(),
            principals,
            rules: vec![alias_rule(
                "allow-send",
                "Allow",
                None,
                None,
                vec![ACTION_SEND],
                "",
            )],
            revocation_epoch: 1,
            revoked,
            sha256: String::new(),
            ..Default::default()
        };
        e.install(bundle, 1000);
        let req = RequestContext::default();
        assert!(e.is_revoked("system:serviceaccount:ns1:sa-a"));
        assert!(!e.is_revoked("system:serviceaccount:ns1:sa-b"));
        assert!(!e.action_permitted("a", "b", ACTION_SEND, &req, 1010, 300));
        assert!(e.action_permitted("b", "a", ACTION_SEND, &req, 1010, 300));
    }
}
