// Copyright Contributors to the kubeadp project

// The state of the rule form and its conversion from and to a rule. The
// "custom" selection shows every field of a side, so a rule written by hand
// can be edited without losing anything.

import type {
  A2APolicyAction,
  A2APolicyEffect,
  A2APolicyRule,
  A2APrincipalSelector,
} from '../../api/client';
import { ACTIONS } from './text';

export type SideMode = 'everyone' | 'team' | 'agent' | 'role' | 'kind' | 'labels' | 'custom';

export interface SideState {
  mode: SideMode;
  team: string;
  agent: string;
  role: string;
  kind: string;
  labels: Array<{ key: string; value: string }>;
  spiffe: string;
}

export interface RuleFormState {
  name: string;
  effect: A2APolicyEffect;
  from: SideState;
  to: SideState;
  actions: A2APolicyAction[];
  when: string;
  ttl: string;
}

export const emptySide: SideState = {
  mode: 'everyone',
  team: '',
  agent: '',
  role: '',
  kind: '',
  labels: [],
  spiffe: '',
};

export const agentSide = (agent: string): SideState => ({ ...emptySide, mode: 'agent', agent });

export const emptyRule: RuleFormState = {
  name: '',
  effect: 'Allow',
  from: emptySide,
  to: emptySide,
  actions: ['send', 'reply'],
  when: '',
  ttl: '',
};

export const DNS_NAME = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
export const DURATION = /^([0-9]+(ms|s|m|h))+$/;

/** The fields a selection shows; only these reach the rule. */
export const shows = (side: SideState, field: Exclude<SideMode, 'everyone' | 'custom'> | 'spiffe'): boolean =>
  side.mode === 'custom' || side.mode === field;

export function sideFromSelector(selector?: A2APrincipalSelector): SideState {
  const side: SideState = {
    mode: 'everyone',
    team: selector?.team || '',
    agent: selector?.agent || '',
    role: selector?.role || '',
    kind: selector?.principalKind || '',
    labels: Object.entries(selector?.labels || {}).map(([key, value]) => ({ key, value })),
    spiffe: selector?.spiffe || '',
  };
  const used = (['team', 'agent', 'role', 'kind', 'labels', 'spiffe'] as const).filter((f) => side[f].length > 0);
  if (used.length > 1 || used[0] === 'spiffe') side.mode = 'custom';
  else if (used.length === 1) side.mode = used[0] as SideMode;
  return side;
}

export function sideToSelector(side: SideState): A2APrincipalSelector | undefined {
  const selector: A2APrincipalSelector = {};
  if (shows(side, 'team') && side.team) selector.team = side.team;
  if (shows(side, 'agent') && side.agent) selector.agent = side.agent;
  if (shows(side, 'role') && side.role) selector.role = side.role;
  if (shows(side, 'kind') && side.kind) selector.principalKind = side.kind as A2APrincipalSelector['principalKind'];
  if (shows(side, 'spiffe') && side.spiffe) selector.spiffe = side.spiffe;
  if (shows(side, 'labels')) {
    const labels = side.labels.filter(({ key }) => key);
    if (labels.length) selector.labels = Object.fromEntries(labels.map(({ key, value }) => [key, value]));
  }
  return Object.keys(selector).length ? selector : undefined;
}

/** A side that names nobody would silently mean everyone. */
export const sideIsComplete = (side: SideState): boolean =>
  side.mode === 'everyone' || side.mode === 'custom' || !!sideToSelector(side);

export function ruleToForm(rule: A2APolicyRule): RuleFormState {
  return {
    name: rule.name,
    effect: rule.effect,
    from: sideFromSelector(rule.from),
    to: sideFromSelector(rule.to),
    // A rule without actions covers all of them.
    actions: rule.actions?.length ? [...rule.actions] : ACTIONS.map((a) => a.value),
    when: rule.when || '',
    ttl: rule.ttl || '',
  };
}

export function formToRule(state: RuleFormState): A2APolicyRule {
  const all = state.actions.length === ACTIONS.length;
  return {
    name: state.name,
    effect: state.effect,
    from: sideToSelector(state.from),
    to: sideToSelector(state.to),
    actions: all ? undefined : ACTIONS.map((a) => a.value).filter((a) => state.actions.includes(a)),
    when: state.when || undefined,
    ttl: state.ttl || undefined,
  };
}
