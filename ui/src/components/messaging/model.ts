// Copyright Contributors to the kubeadp project
// Selector model, labels and pure helpers for the Messaging console.

import type {
  A2AAuditEntry,
  A2ADirectoryEntry,
  A2APolicyItem,
  A2APolicyRule,
  A2APrincipalSelector,
} from '../../api/client';
import { resourceToYaml } from '../../lib/yaml';

export const LABEL_MANAGED = 'kubeadp.io/managed';
export const LABEL_TEAM = 'kubeadp.io/team';
export const LABEL_LINEAGE = 'kubeadp.io/a2a-lineage';

/** All actions in API order. */
export const ACTIONS: ReadonlyArray<{ id: string; label: string }> = [
  { id: 'send', label: 'Send' },
  { id: 'reply', label: 'Reply' },
  { id: 'read-task', label: 'Read Task' },
  { id: 'list', label: 'List' },
  { id: 'interrupt', label: 'Interrupt' },
  { id: 'jobs:start', label: 'Start Job' },
  { id: 'jobs:control', label: 'Control Job' },
];

export const ACTION_IDS: ReadonlyArray<string> = ACTIONS.map((a) => a.id);

export function actionLabel(id: string): string {
  return ACTIONS.find((a) => a.id === id)?.label ?? id;
}

/** One attribute row of a principal selector. `value` of a `label` row is `key=value`. */
export type SelAttrKind = 'team' | 'agent' | 'role' | 'kind' | 'label' | 'identity';

export type SelAttribute = { kind: SelAttrKind; value: string };

export const SEL_ATTRIBUTES: ReadonlyArray<{ kind: SelAttrKind; label: string; chip: string }> = [
  { kind: 'team', label: 'Team', chip: 'team' },
  { kind: 'agent', label: 'Agent', chip: 'agent' },
  { kind: 'role', label: 'Role', chip: 'role' },
  { kind: 'kind', label: 'Type', chip: 'kind' },
  { kind: 'label', label: 'Label', chip: 'label' },
  { kind: 'identity', label: 'Identity', chip: 'identity' },
];

export const KIND_VALUES = ['agent', 'session', 'job'] as const;

export const HOST_ROLE_VALUES = [
  { value: 'jobs', label: 'Jobs' },
  { value: 'sessions', label: 'Sessions' },
] as const;

export function roleDisplayLabel(value: string): string {
  switch (value) {
    case 'jobs':
    case 'worker':
      return 'Jobs';
    case 'sessions':
    case 'orchestrator':
      return 'Sessions';
    default:
      return value;
  }
}

export function chipText(attr: SelAttribute): string {
  const chip = SEL_ATTRIBUTES.find((a) => a.kind === attr.kind)?.chip ?? attr.kind;
  const val = attr.kind === 'role' ? roleDisplayLabel(attr.value) : attr.value;
  return `${chip}: ${val}`;
}

/** A principal selector as ordered attribute rows. */
export function selectorToAttributes(sel?: A2APrincipalSelector | null): SelAttribute[] {
  const out: SelAttribute[] = [];
  if (!sel) return out;
  if (sel.team) out.push({ kind: 'team', value: sel.team });
  if (sel.agent) out.push({ kind: 'agent', value: sel.agent });
  if (sel.role) out.push({ kind: 'role', value: sel.role });
  if (sel.principalKind) out.push({ kind: 'kind', value: sel.principalKind });
  if (sel.labels) {
    for (const [k, v] of Object.entries(sel.labels)) out.push({ kind: 'label', value: `${k}=${v}` });
  }
  if (sel.spiffe) out.push({ kind: 'identity', value: sel.spiffe });
  return out;
}

/** Attribute rows back to a principal selector; an empty list is `undefined` (Any). */
export function attributesToSelector(attrs: SelAttribute[]): A2APrincipalSelector | undefined {
  const sel: A2APrincipalSelector = {};
  let labels: Record<string, string> | undefined;
  for (const a of attrs) {
    if (!a.value) continue;
    switch (a.kind) {
      case 'team':
        sel.team = a.value;
        break;
      case 'agent':
        sel.agent = a.value;
        break;
      case 'role':
        sel.role = a.value;
        break;
      case 'kind':
        sel.principalKind = a.value as A2APrincipalSelector['principalKind'];
        break;
      case 'identity':
        sel.spiffe = a.value;
        break;
      case 'label': {
        const i = a.value.indexOf('=');
        if (i <= 0) continue;
        if (!labels) labels = {};
        labels[a.value.slice(0, i)] = a.value.slice(i + 1);
        break;
      }
    }
  }
  if (labels) sel.labels = labels;
  return Object.keys(sel).length ? sel : undefined;
}

export function isAnySelector(sel?: A2APrincipalSelector | null): boolean {
  return selectorToAttributes(sel).length === 0;
}

/**
 * A directory entry as a principal selector: an agent entry selects the agent
 * (and its team when it has one), a job or session entry selects by name under
 * its kind. Used to prefill the form from a Test Access pair.
 */
export function entryToSelector(entry?: A2ADirectoryEntry | null): A2APrincipalSelector | undefined {
  if (!entry) return undefined;
  const kind = entry.kind ?? (entry.agent ? 'agent' : undefined);
  const sel: A2APrincipalSelector = {};
  if (kind === 'job' || kind === 'session' || kind === 'agent') {
    sel.principalKind = kind;
  }
  if (entry.agent) sel.agent = entry.agent;
  if (entry.team) sel.team = entry.team;
  return Object.keys(sel).length ? sel : undefined;
}

/** All selector values, used for search and match highlighting. */
export function selectorValues(sel?: A2APrincipalSelector | null): string[] {
  return selectorToAttributes(sel).map(chipText);
}

/** An empty action list means all actions. */
export function isAllActions(actions?: string[] | null): boolean {
  return !actions || actions.length === 0;
}

export function isManaged(policy: A2APolicyItem): boolean {
  return policy.labels?.[LABEL_MANAGED] === 'true' || isLineagePolicy(policy);
}

export function isLineagePolicy(policy: A2APolicyItem): boolean {
  return Boolean(policy.labels?.[LABEL_LINEAGE]);
}

export type RuleOrigin =
  | { kind: 'custom' }
  | { kind: 'team' | 'job' | 'session'; name: string };

export function ruleOrigin(policy: A2APolicyItem): RuleOrigin {
  const ownerKind = (policy.ownerKind ?? '').toLowerCase();
  if (policy.ownerName && ownerKind) {
    if (ownerKind === 'team') return { kind: 'team', name: policy.ownerName };
    if (ownerKind === 'job') return { kind: 'job', name: policy.ownerName };
    if (ownerKind === 'agentsession' || ownerKind === 'session') return { kind: 'session', name: policy.ownerName };
  }
  const team = policy.labels?.[LABEL_TEAM];
  if (team) return { kind: 'team', name: team };
  if (isLineagePolicy(policy)) {
    return { kind: policy.ownerName ? (policy.ownerKind?.toLowerCase() === 'job' ? 'job' : 'session') : 'session', name: policy.ownerName ?? policy.name };
  }
  return { kind: 'custom' };
}

export function originLink(policy: A2APolicyItem, origin: RuleOrigin): string | null {
  if (origin.kind === 'custom') return null;
  const base =
    origin.kind === 'team'
      ? `/teams/${policy.namespace}/${encodeURIComponent(origin.name)}`
      : origin.kind === 'job'
        ? `/jobs/${policy.namespace}/${encodeURIComponent(origin.name)}`
        : `/sessions/${policy.namespace}/${encodeURIComponent(origin.name)}`;
  return base;
}

export function originLabel(origin: RuleOrigin): string {
  return origin.kind === 'custom' ? 'Custom' : 'System';
}

/**
 * Duration parser for ttl values like `30m`, `2h`, `1h30m`, `500ms`, `1.5h`.
 *
 * TTLs are stored as Go `metav1.Duration` strings, which the server parses
 * with `time.ParseDuration`: a sequence of (fractional) numbers each with a
 * unit, nothing else. Only that whole-string, unit-anchored subset is
 * accepted here; anything else yields null instead of a partial value.
 */
export function durationToMs(ttl?: string | null): number | null {
  if (!ttl) return null;
  const re = /(\d+(?:\.\d+)?)(ms|s|m|h)/g;
  let total = 0;
  let consumed = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(ttl)) !== null) {
    if (m.index !== consumed) return null;
    const n = Number(m[1]);
    total += m[2] === 'ms' ? n : m[2] === 's' ? n * 1000 : m[2] === 'm' ? n * 60_000 : n * 3_600_000;
    consumed = m.index + m[0].length;
  }
  return consumed > 0 && consumed === ttl.length ? total : null;
}

/** The time the rule expires: creation of the policy object plus the rule ttl. */
export function expiresAt(policy: A2APolicyItem, rule: A2APolicyRule): number | null {
  if (!rule.ttl) return null;
  const ttl = durationToMs(rule.ttl);
  const created = policy.createdAt ? Date.parse(policy.createdAt) : NaN;
  if (ttl === null || Number.isNaN(created)) return null;
  return created + ttl;
}

export type RuleStatusState = 'active' | 'expired' | 'invalid';

export type RuleStatus = { state: RuleStatusState; error?: string };

export function ruleStatus(policy: A2APolicyItem, rule: A2APolicyRule): RuleStatus {
  if (policy.ready === false && policy.error) return { state: 'invalid', error: policy.error };
  const exp = expiresAt(policy, rule);
  if (exp !== null && exp < Date.now()) return { state: 'expired' };
  return { state: 'active' };
}

export const STATUS_LABEL: Record<RuleStatusState, string> = {
  active: 'Active',
  expired: 'Expired',
  invalid: 'Invalid',
};

/** Directory states of a principal. */
export const STATE_LABEL: Record<string, string> = {
  ready: 'Ready',
  running: 'Running',
  active: 'Running',
  notready: 'Not Ready',
  pending: 'Queued',
  queued: 'Queued',
  failed: 'Failed',
};

/** Audit results, in display order. */
export const AUDIT_RESULTS = ['Delivered', 'Queued', 'Expired', 'Dropped', 'Denied', 'Rejected'] as const;
export type AuditResult = (typeof AUDIT_RESULTS)[number];

export const REASON_LABEL: Record<string, string> = {
  policy_denied: 'Policy Denied',
  unknown_principal: 'Unknown Principal',
  rate_limited: 'Rate Limited',
  too_large: 'Message Too Large',
  hop_limit: 'Hop Limit Exceeded',
  target_unreachable: 'Destination Unreachable',
  duplicate: 'Duplicate',
  expired: 'Expired',
};

export function reasonLabel(reason?: string | null): string {
  if (!reason) return '—';
  return REASON_LABEL[reason] ?? reason;
}

export function auditResult(entry: A2AAuditEntry): AuditResult {
  switch (entry.outcome) {
    case 'injected':
    case 'delivered':
      return 'Delivered';
    case 'queued':
      return 'Queued';
    case 'expired':
      return 'Expired';
    case 'dropped':
      return 'Dropped';
    case 'rejected':
      return entry.reason === 'policy_denied' ? 'Denied' : 'Rejected';
    default:
      return 'Dropped';
  }
}

/** can-message decision of one action. */
export type DecisionInfo = {
  decision: 'Allow' | 'Deny' | null;
  note?: string;
  matched: string | null;
};

export function decisionInfo(decision: string, rule?: string | null): DecisionInfo {
  switch (decision) {
    case 'allowed':
      return { decision: 'Allow', matched: rule || '—' };
    case 'denied_by_rule':
      return { decision: 'Deny', matched: rule || '—' };
    case 'denied_by_default':
      return { decision: 'Deny', matched: 'Default' };
    case 'unknown_sender':
      return { decision: null, note: 'Source Not Active', matched: null };
    case 'unknown_receiver':
      return { decision: null, note: 'Destination Not Active', matched: null };
    default:
      return { decision: null, matched: rule || null };
  }
}

/** Available variables in a rule condition (CEL). */
export const CEL_VARIABLES: ReadonlyArray<string> = [
  'request.hop',
  'request.size',
  'request.time',
  'request.state',
  'sender.team',
  'sender.role',
  'sender.principalKind',
  'sender.namespace',
  'sender.name',
  'target.team',
  'target.role',
  'target.name',
];

/** Splits `namespace/policy/rule` as returned by the server. */
export function parseRuleRef(ref: string): { namespace: string; policy: string; rule: string } | null {
  const parts = ref.split('/');
  if (parts.length !== 3) return null;
  return { namespace: parts[0], policy: parts[1], rule: parts[2] };
}

function clean(obj: object): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(obj)) {
    if (v === undefined || v === null) continue;
    if (typeof v === 'object' && !Array.isArray(v) && Object.keys(v as object).length === 0) continue;
    out[k] = v;
  }
  return out;
}

/** The rule as it is stored, without undefined fields. */
export function cleanRule(rule: A2APolicyRule): Record<string, unknown> {
  return clean({
    name: rule.name,
    effect: rule.effect,
    from: rule.from ? clean(rule.from) : undefined,
    to: rule.to ? clean(rule.to) : undefined,
    actions: rule.actions,
    when: rule.when,
    ttl: rule.ttl,
  });
}

/** Raw YAML of the whole policy object. */
export function policyYaml(policy: A2APolicyItem): string {
  return resourceToYaml({
    apiVersion: 'kubeadp.io/v1alpha1',
    kind: 'A2APolicy',
    metadata: {
      name: policy.name,
      namespace: policy.namespace,
      ...(policy.labels ? { labels: { ...policy.labels } } : {}),
    },
    spec: { rules: policy.spec.rules.map(cleanRule) },
  });
}

export type Subject = { agent?: string; team?: string };

/**
 * Whether one side of a rule explicitly names the subject (agent or team).
 * An empty side (Any) is not a match here: the card lists rules that name
 * the subject, not every rule that could apply.
 */
export function sideNamesSubject(sel: A2APrincipalSelector | undefined, s: Subject): boolean {
  if (!sel) return false;
  if (s.agent && sel.agent === s.agent) return true;
  if (s.team && sel.team === s.team) return true;
  return false;
}

export type CardDirection = 'Inbound' | 'Outbound' | 'Both';

export type CardRow = {
  policy: A2APolicyItem;
  rule: A2APolicyRule;
  direction: CardDirection;
  peer: A2APrincipalSelector | undefined;
};

/** Rules that name the subject, with their direction and the peer side. */
export function rulesForSubject(policies: A2APolicyItem[], s: Subject): CardRow[] {
  const out: CardRow[] = [];
  for (const p of policies) {
    for (const r of p.spec.rules) {
      const outMatch = sideNamesSubject(r.from, s);
      const inMatch = sideNamesSubject(r.to, s);
      if (!outMatch && !inMatch) continue;
      out.push({
        policy: p,
        rule: r,
        direction: outMatch && inMatch ? 'Both' : outMatch ? 'Outbound' : 'Inbound',
        peer: outMatch ? r.to : r.from,
      });
    }
  }
  return out;
}
