// Copyright Contributors to the kubeadp project

// Turns messaging rules, states and outcomes into the words the console
// shows. Whether a message is allowed is only ever decided by the server.

import type {
  A2AAuditEntry,
  A2APolicyAction,
  A2APolicyItem,
  A2APolicyRule,
  A2APrincipalSelector,
} from '../../api/client';

// Labels the operator sets on the rules it creates and owns.
export const LABEL_MANAGED = 'kubeadp.io/managed';
export const LABEL_TEAM = 'kubeadp.io/team';
export const LABEL_LINEAGE = 'kubeadp.io/a2a-lineage';

export const isAutomatic = (policy: A2APolicyItem): boolean => policy.labels?.[LABEL_MANAGED] === 'true';

/** An action: its name in the form and its phrase; `of` says whose tasks or jobs are meant. */
export const ACTIONS: Array<{
  value: A2APolicyAction;
  label: string;
  phrase: (who: string, of: (things: string) => string) => string;
}> = [
  { value: 'send', label: 'Send Messages', phrase: (who) => `message ${who}` },
  { value: 'reply', label: 'Reply', phrase: (who) => `reply to ${who}` },
  { value: 'read-task', label: 'See Tasks', phrase: (_, of) => `see ${of('tasks')}` },
  { value: 'list', label: 'See in the Directory', phrase: (who) => `see ${who} in the directory` },
  { value: 'interrupt', label: 'Interrupt', phrase: (who) => `interrupt ${who}` },
  { value: 'jobs:start', label: 'Start Jobs', phrase: (who) => `start jobs on ${who}` },
  { value: 'jobs:control', label: 'Control Jobs', phrase: (_, of) => `control ${of('jobs')}` },
];

const joinWords = (words: string[]): string =>
  words.length < 2 ? words.join('') : `${words.slice(0, -1).join(', ')} and ${words[words.length - 1]}`;

/** One side of a rule in words: "everyone", "members of team platform", "sessions of agent reviewer". */
export function describeSide(side?: A2APrincipalSelector): string {
  if (!side) return 'everyone';
  const labels = Object.entries(side.labels || {}).map(([k, v]) => `${k}=${v}`);
  const kind = side.principalKind ? `${side.principalKind}s` : '';
  const role = side.role === 'worker' || side.role === 'orchestrator' ? `${side.role} agents` : side.role || '';
  const parts: string[] = [];
  if (side.agent) parts.push(`${kind && side.principalKind !== 'agent' ? `${kind} of ` : ''}agent ${side.agent}`);
  else if (role) parts.push(kind && side.principalKind !== 'agent' ? `${kind} of ${role}` : role);
  else if (kind) parts.push(kind);
  if (side.agent && role) parts.push(`as one of the ${role}`);
  if (side.team) parts.push(parts.length ? `in team ${side.team}` : `members of team ${side.team}`);
  if (labels.length) parts.push(`${parts.length ? '' : 'everyone '}with the label ${joinWords(labels)}`);
  if (side.spiffe) parts.push(`${parts.length ? '' : 'everyone '}with the identity ${side.spiffe}`);
  return parts.join(' ') || 'everyone';
}

export function sameSide(a?: A2APrincipalSelector, b?: A2APrincipalSelector): boolean {
  const key = (side?: A2APrincipalSelector) =>
    JSON.stringify(
      Object.entries(side || {})
        .map(([k, v]) => [k, k === 'labels' ? Object.entries(v as object).sort() : v])
        .sort()
    );
  return key(a) === key(b);
}

/** One rule as one sentence: "Members of team platform may message each other and see each other's tasks." */
export function ruleSentence(rule: A2APolicyRule): string {
  const mutual = !!rule.from && sameSide(rule.from, rule.to);
  const target = mutual ? 'each other' : describeSide(rule.to);
  const actions = ACTIONS.filter((a) => rule.actions?.includes(a.value));
  let what: string;
  if (!actions.length || actions.length === ACTIONS.length) {
    what = rule.effect === 'Deny' ? `not do anything with ${target}` : `do everything with ${target}`;
  } else {
    // Naming the target once is enough; after that a pronoun reads better.
    const phrases = actions.map((a, i) => {
      if (mutual) return a.phrase(target, (things) => `each other's ${things}`);
      return i ? a.phrase('them', (things) => `their ${things}`) : a.phrase(target, (things) => `the ${things} of ${target}`);
    });
    what = rule.effect === 'Deny' ? `not ${phrases.join(' or ')}` : joinWords(phrases);
  }
  const subject = describeSide(rule.from);
  return `${subject.charAt(0).toUpperCase()}${subject.slice(1)} may ${what}.`;
}

/** Why an automatic rule exists. */
export function automaticReason(policy: A2APolicyItem): string {
  if (policy.ownerName) {
    if (policy.ownerKind === 'Team') return `Created for the team ${policy.ownerName}.`;
    if (policy.ownerKind === 'Job') return `Created for the job ${policy.ownerName} and the jobs it started.`;
    if (policy.ownerKind === 'AgentSession')
      return `Created for the session ${policy.ownerName} and the jobs it started.`;
  }
  if (policy.labels?.[LABEL_TEAM]) return `Created for the team ${policy.labels[LABEL_TEAM]}.`;
  if (policy.labels?.[LABEL_LINEAGE]) return 'Created for a job and the jobs it started.';
  return 'Created automatically.';
}

const STATES: Record<string, { label: string; tone: string }> = {
  ready: { label: 'Ready', tone: 'bg-emerald-50 text-emerald-700' },
  running: { label: 'Running', tone: 'bg-blue-50 text-blue-700' },
  active: { label: 'Active', tone: 'bg-emerald-50 text-emerald-700' },
  notready: { label: 'Not Ready', tone: 'bg-amber-50 text-amber-700' },
  pending: { label: 'Pending', tone: 'bg-amber-50 text-amber-700' },
  queued: { label: 'Queued', tone: 'bg-amber-50 text-amber-700' },
  failed: { label: 'Failed', tone: 'bg-red-50 text-red-700' },
};

export function stateBadge(state?: string): { label: string; tone: string } {
  const known = STATES[state || ''];
  if (known) return known;
  const label = state ? state.charAt(0).toUpperCase() + state.slice(1) : 'Unknown';
  return { label, tone: 'bg-stone-100 text-stone-600' };
}

export type Result = 'Delivered' | 'Waiting' | 'Not Delivered' | 'Refused';

export const RESULT_TONES: Record<Result, string> = {
  Delivered: 'bg-emerald-50 text-emerald-700',
  Waiting: 'bg-amber-50 text-amber-700',
  'Not Delivered': 'bg-red-50 text-red-700',
  Refused: 'bg-red-50 text-red-700',
};

export function auditResult(entry: Pick<A2AAuditEntry, 'outcome'>): Result {
  switch (entry.outcome) {
    case 'injected':
    case 'delivered':
      return 'Delivered';
    case 'queued':
      return 'Waiting';
    case 'expired':
    case 'dropped':
      return 'Not Delivered';
    default:
      return 'Refused';
  }
}

const REASONS: Record<string, string> = {
  policy_denied: 'No rule allows it, or a rule refuses it',
  unknown_principal: 'The sender does not exist or is not running',
  rate_limited: 'Too many messages in a short time',
  too_large: 'The message is too large',
  hop_limit: 'The message was passed on too many times',
  target_unreachable: 'The receiver could not be reached',
  duplicate: 'The same message was already delivered',
  expired: 'The receiver did not pick it up in time',
};

export const reasonWords = (reason?: string): string => (reason ? REASONS[reason] || reason : '');
