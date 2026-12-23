// Copyright Contributors to the kubeadp project
// Display atoms of the Agent Messaging console: chips, badges and status cells.

import React from 'react';
import { Link } from 'react-router-dom';
import type { A2APolicyItem, A2APolicyRule, A2APrincipalSelector } from '../../api/client';
import { TimeAgo } from '../TimeAgo';
import {
  STATUS_LABEL,
  STATE_LABEL,
  actionLabel,
  chipText,
  expiresAt,
  isAllActions,
  originLabel,
  originLink,
  ruleOrigin,
  ruleStatus,
  selectorToAttributes,
  type RuleOrigin,
  type RuleStatusState,
  type SelAttribute,
} from './model';

const EFFECT_CLASSES: Record<string, string> = {
  Allow: 'bg-emerald-50 text-emerald-700 ring-1 ring-emerald-200',
  Deny: 'bg-red-50 text-red-700 ring-1 ring-red-200',
};

export function EffectBadge({ effect }: { effect: string }) {
  const cls = EFFECT_CLASSES[effect] ?? 'bg-stone-50 text-stone-600 ring-1 ring-stone-200';
  return <span className={`inline-flex items-center rounded-full px-2 py-0.5 text-[11px] font-medium ${cls}`}>{effect}</span>;
}

const STATE_CLASSES: Record<string, string> = {
  ready: 'bg-emerald-50 text-emerald-700 ring-1 ring-emerald-200',
  running: 'bg-blue-50 text-blue-700 ring-1 ring-blue-200',
  active: 'bg-blue-50 text-blue-700 ring-1 ring-blue-200',
  notready: 'bg-amber-50 text-amber-700 ring-1 ring-amber-200',
  pending: 'bg-stone-100 text-stone-600 ring-1 ring-stone-200',
  queued: 'bg-stone-100 text-stone-600 ring-1 ring-stone-200',
  failed: 'bg-red-50 text-red-700 ring-1 ring-red-200',
};

export function StateBadge({ state }: { state?: string }) {
  if (!state) return <span className="text-stone-400">—</span>;
  const cls = STATE_CLASSES[state] ?? 'bg-stone-100 text-stone-600 ring-1 ring-stone-200';
  return <span className={`inline-flex items-center rounded-full px-2 py-0.5 text-[11px] font-medium ${cls}`}>{STATE_LABEL[state] ?? state}</span>;
}

const STATUS_CLASSES: Record<RuleStatusState, string> = {
  active: 'text-emerald-700',
  expired: 'text-amber-700',
  invalid: 'text-red-700',
};

export function StatusCell({ policy, rule }: { policy: A2APolicyItem; rule: A2APolicyRule }) {
  const status = ruleStatus(policy, rule);
  const cls = STATUS_CLASSES[status.state];
  if (status.state === 'invalid' && status.error) {
    return (
      <span title={status.error}>
        <span className={`inline-flex items-center font-medium ${cls}`}>
          {STATUS_LABEL[status.state]}
          <svg className="ml-1 h-3.5 w-3.5" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true">
            <path
              fillRule="evenodd"
              d="M18 10A8 8 0 11 2 10a8 8 0 01 16 0zm-7-4a1 1 0 11-2 0 1 1 0 01 2 0zM9 9a1 1 0 000 2v3a1 1 0 001 1h1a1 1 0 100-2v-3a1 1 0 00-1-1H9z"
              clipRule="evenodd"
            />
          </svg>
        </span>
      </span>
    );
  }
  return <span className={`font-medium ${cls}`}>{STATUS_LABEL[status.state]}</span>;
}

export function AnyChip() {
  return <span className="inline-flex items-center rounded-full bg-stone-100 px-2 py-0.5 font-mono text-[11px] text-stone-500">Any</span>;
}

export function SelectorChips({ selector, max = Infinity }: { selector?: A2APrincipalSelector | null; max?: number }) {
  const attrs = selectorToAttributes(selector);
  if (attrs.length === 0) return <AnyChip />;
  const shown = attrs.slice(0, max);
  const rest = attrs.length - shown.length;
  return (
    <span className="inline-flex flex-wrap items-center gap-1" data-testid="selector-chips">
      {shown.map((a, i) => (
        <Chip key={`${a.kind}-${a.value}-${i}`} text={chipText(a)} />
      ))}
      {rest > 0 && <Chip text={`+${rest}`} title={attrs.slice(max).map(chipText).join('\n')} />}
    </span>
  );
}

export function Chip({ text, title }: { text: string; title?: string }) {
  return (
    <span title={title} className="inline-flex items-center rounded-full bg-stone-100 px-2 py-0.5 font-mono text-[11px] text-stone-700">
      {text}
    </span>
  );
}

/** Action chips: ids as stored; an empty list is "All"; more than three collapse to two plus "+N". */
export function ActionChips({ actions }: { actions?: string[] | null }) {
  if (isAllActions(actions)) {
    return <span className="text-[13px] font-medium text-stone-700">All</span>;
  }
  const shown = actions.slice(0, 2);
  const rest = actions.length - shown.length;
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      {shown.map((a) => (
        <Chip key={a} text={a} />
      ))}
      {rest > 0 && <Chip text={`+${rest}`} title={actions.slice(2).join('\n')} />}
    </span>
  );
}

/** All actions listed with id and label, for the expanded row and the form. */
export function ActionList({ actions }: { actions?: string[] | null }) {
  if (isAllActions(actions)) {
    return <span className="text-[13px] font-medium text-stone-700">All</span>;
  }
  return (
    <span className="flex flex-wrap gap-x-4 gap-y-1">
      {actions.map((a) => (
        <span key={a} className="inline-flex items-center gap-1.5 text-[13px] text-stone-700">
          <span className="font-mono text-[12px]">{a}</span>
          <span className="text-stone-500">{actionLabel(a)}</span>
        </span>
      ))}
    </span>
  );
}

export function OriginCell({ policy }: { policy: A2APolicyItem }) {
  const origin: RuleOrigin = ruleOrigin(policy);
  const link = originLink(policy, origin);
  if (origin.kind === 'custom') return <span className="text-[13px] text-stone-700">Custom</span>;
  const word = origin.kind === 'team' ? 'Team' : origin.kind === 'job' ? 'Job' : 'Session';
  return (
    <span className="text-[13px] text-stone-700">
      System&nbsp;
      {link ? (
        <Link to={link} className="font-medium text-primary-600 hover:underline">
          {word} {origin.name}
        </Link>
      ) : (
        <span className="font-medium">{word} {origin.name}</span>
      )}
    </span>
  );
}

/** Expires: relative time of createdAt + ttl, absolute time as tooltip; "Never" when none. */
export function ExpiresCell({ policy, rule }: { policy: A2APolicyItem; rule: A2APolicyRule }) {
  const exp = expiresAt(policy, rule);
  if (exp === null) return <span className="text-[13px] text-stone-500">Never</span>;
  const d = new Date(exp);
  return (
    <span title={d.toISOString()}>
      <TimeAgo date={d.toISOString()} className="text-[13px] text-stone-700" />
    </span>
  );
}

export function ConditionCell({ value }: { value?: string | null }) {
  if (!value) return <span className="text-stone-400">—</span>;
  return (
    <span title={value} className="block max-w-[220px] truncate font-mono text-[12px] text-stone-700">
      {value}
    </span>
  );
}

export function RuleName({ policy, rule }: { policy: A2APolicyItem; rule: A2APolicyRule }) {
  const differs = `${policy.namespace}/${policy.name}` !== rule.name;
  return (
    <span className="block min-w-0">
      <span className="block truncate font-mono text-[13px] text-stone-900">{rule.name}</span>
      {differs && (
        <span className="block truncate font-mono text-[11px] text-stone-500">
          {policy.namespace}/{policy.name}
        </span>
      )}
    </span>
  );
}

/** The fixed last row: Default Deny. */
export function DefaultRuleRow() {
  return (
    <tr className="border-t border-stone-200 bg-stone-50" data-testid="default-rule-row">
      <td className="px-4 py-3">
        <span className="block font-medium text-stone-900">Default</span>
      </td>
      <td className="px-4 py-3">
        <EffectBadge effect="Deny" />
      </td>
      <td className="px-4 py-3">
        <AnyChip />
      </td>
      <td className="px-4 py-3">
        <AnyChip />
      </td>
      <td className="px-4 py-3">
        <span className="text-[13px] font-medium text-stone-700">All</span>
      </td>
      <td className="px-4 py-3">
        <span className="text-stone-400">—</span>
      </td>
      <td className="px-4 py-3">
        <span className="text-[13px] text-stone-500">Never</span>
      </td>
      <td className="px-4 py-3">
        <span className="text-[13px] text-stone-700">System</span>
      </td>
      <td className="px-4 py-3">
        <span className="font-medium text-emerald-700">Active</span>
      </td>
      <td className="px-4 py-3" />
    </tr>
  );
}

/** Selector attribute rows as a definition list (expanded row). */
export function SelectorList({ selector }: { selector?: A2APrincipalSelector | null }) {
  const attrs: SelAttribute[] = selectorToAttributes(selector);
  if (attrs.length === 0) return <span className="text-[13px] text-stone-500">Any</span>;
  return (
    <ul className="flex flex-col gap-1">
      {attrs.map((a, i) => (
        <li key={i} className="font-mono text-[12px] text-stone-700">
          {chipText(a)}
        </li>
      ))}
    </ul>
  );
}
