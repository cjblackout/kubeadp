// Copyright Contributors to the kubeadp project
import { describe, expect, it } from 'vitest';
import type { A2AAuditEntry, A2ADirectoryEntry, A2APolicyItem, A2APolicyRule, A2APrincipalSelector } from '../../../api/client';
import {
  ACTIONS,
  ACTION_IDS,
  attributesToSelector,
  auditResult,
  cleanRule,
  decisionInfo,
  durationToMs,
  entryToSelector,
  expiresAt,
  isAllActions,
  isAnySelector,
  isLineagePolicy,
  isManaged,
  originLabel,
  parseRuleRef,
  policyYaml,
  reasonLabel,
  rulesForSubject,
  ruleOrigin,
  ruleStatus,
  selectorToAttributes,
  selectorValues,
  type SelAttribute,
} from '../model';

const policy = (over: Partial<A2APolicyItem> = {}): A2APolicyItem => ({
  name: 'team-platform',
  namespace: 'agents',
  spec: { rules: [{ name: 'team-mesh', effect: 'Allow' }] },
  ready: true,
  createdAt: '2026-12-01T00:00:00Z',
  ...over,
});

describe('selector model', () => {
  it('round-trips a full selector to attribute rows and back', () => {
    const sel: A2APrincipalSelector = { team: 'platform', agent: 'reviewer', role: 'worker', principalKind: 'agent', labels: { 'kubeadp.io/team': 'platform', stage: 'prod' }, spiffe: 'spiffe://cluster/ns/agent/reviewer' };
    const attrs = selectorToAttributes(sel);
    expect(attrs).toEqual([
      { kind: 'team', value: 'platform' },
      { kind: 'agent', value: 'reviewer' },
      { kind: 'role', value: 'worker' },
      { kind: 'kind', value: 'agent' },
      { kind: 'label', value: 'kubeadp.io/team=platform' },
      { kind: 'label', value: 'stage=prod' },
      { kind: 'identity', value: 'spiffe://cluster/ns/agent/reviewer' },
    ]);
    expect(attributesToSelector(attrs)).toEqual(sel);
  });

  it('treats an empty list as Any', () => {
    expect(attributesToSelector([])).toBeUndefined();
    expect(isAnySelector(undefined)).toBe(true);
    expect(isAnySelector({})).toBe(true);
  });

  it('builds a selector from a directory entry', () => {
    expect(entryToSelector({ name: 'a1', namespace: 'agents', agent: 'a1', team: 'platform', kind: 'agent' })).toEqual({
      principalKind: 'agent',
      agent: 'a1',
      team: 'platform',
    });
    expect(entryToSelector({ name: 'job-1', namespace: 'agents', kind: 'job' })).toEqual({ principalKind: 'job' });
    expect(entryToSelector({ name: 'a1', namespace: 'agents', agent: 'a1' })).toEqual({ principalKind: 'agent', agent: 'a1' });
    expect(entryToSelector(undefined)).toBeUndefined();
    expect(entryToSelector({} as A2ADirectoryEntry)).toBeUndefined();
  });

  it('skips empty attribute values', () => {
    const attrs: SelAttribute[] = [{ kind: 'team', value: '' }, { kind: 'agent', value: 'a1' }];
    expect(attributesToSelector(attrs)).toEqual({ agent: 'a1' });
  });

  it('renders selector values as chips', () => {
    expect(selectorValues({ team: 'platform', role: 'worker' })).toEqual(['team: platform', 'role: worker']);
  });
});

describe('actions', () => {
  it('has the seven API actions in order', () => {
    expect(ACTION_IDS).toEqual(['send', 'reply', 'read-task', 'list', 'interrupt', 'jobs:start', 'jobs:control']);
    expect(ACTIONS.length).toBe(7);
  });

  it('treats an empty action list as all actions', () => {
    expect(isAllActions(undefined)).toBe(true);
    expect(isAllActions([])).toBe(true);
    expect(isAllActions(['send'])).toBe(false);
  });
});

describe('policy object classification', () => {
  it('classifies managed team policies', () => {
    const p = policy({ labels: { 'kubeadp.io/managed': 'true', 'kubeadp.io/team': 'platform' } });
    expect(isManaged(p)).toBe(true);
    expect(ruleOrigin(p)).toEqual({ kind: 'team', name: 'platform' });
    expect(originLabel(ruleOrigin(p))).toBe('System');
  });

  it('classifies lineage policies as system owned by the root', () => {
    const p = policy({
      name: 'lineage-abc',
      labels: { 'kubeadp.io/managed': 'true', 'kubeadp.io/a2a-lineage': 'abc' },
      ownerKind: 'Job',
      ownerName: 'batch-1',
    });
    expect(isLineagePolicy(p)).toBe(true);
    expect(isManaged(p)).toBe(true);
    expect(ruleOrigin(p)).toEqual({ kind: 'job', name: 'batch-1' });
  });

  it('classifies custom policies', () => {
    const p = policy({ name: 'allow-x' });
    expect(isManaged(p)).toBe(false);
    expect(ruleOrigin(p)).toEqual({ kind: 'custom' });
    expect(originLabel(ruleOrigin(p))).toBe('Custom');
  });
});

describe('durations and status', () => {
  it('parses durations', () => {
    expect(durationToMs('30m')).toBe(1_800_000);
    expect(durationToMs('1h30m')).toBe(5_400_000);
    expect(durationToMs('500ms')).toBe(500);
    // The server stores metav1.Duration, parsed with time.ParseDuration.
    expect(durationToMs('1.5h')).toBe(5_400_000);
    expect(durationToMs('0.5s')).toBe(500);
    expect(durationToMs('1m30s')).toBe(90_000);
    expect(durationToMs('')).toBeNull();
    expect(durationToMs(undefined)).toBeNull();
    expect(durationToMs('abc')).toBeNull();
    // Garbage around or between segments is refused, not partially summed.
    expect(durationToMs('5x30m')).toBeNull();
    expect(durationToMs('1h junk')).toBeNull();
    expect(durationToMs('1.5.5h')).toBeNull();
    expect(durationToMs('30m1h ')).toBeNull();
    // A bare number has no unit (time.ParseDuration rejects it too).
    expect(durationToMs('30')).toBeNull();
    // Negative ttls are not a valid rule lifetime.
    expect(durationToMs('-30m')).toBeNull();
  });

  it('computes the expiry from the creation of the policy object', () => {
    const r: A2APolicyRule = { name: 'x', effect: 'Allow', ttl: '10m' };
    const p = policy({ spec: { rules: [r] } });
    expect(expiresAt(p, r)).toBe(Date.parse('2026-12-01T00:00:00Z') + 600_000);
    expect(expiresAt(p, { ...r, ttl: undefined })).toBeNull();
  });

  it('derives rule status', () => {
    const valid: A2APolicyRule = { name: 'a', effect: 'Allow' };
    expect(ruleStatus(policy(), valid).state).toBe('active');
    const broken = policy({ ready: false, error: 'invalid ttl' });
    expect(ruleStatus(broken, valid)).toEqual({ state: 'invalid', error: 'invalid ttl' });
    const stale = policy({ createdAt: '2020-01-01T00:00:00Z' });
    expect(ruleStatus(stale, { name: 'a', effect: 'Allow', ttl: '1m' }).state).toBe('expired');
  });
});

describe('audit rows', () => {
  const entry = (over: Partial<A2AAuditEntry>): A2AAuditEntry => ({
    timestamp: 1730000000,
    fromAgentId: 'a1',
    toAgentId: 'a2',
    messageId: 'm1',
    outcome: 'injected',
    ...over,
  });

  it('maps outcomes to results', () => {
    expect(auditResult(entry({}))).toBe('Delivered');
    expect(auditResult(entry({ outcome: 'delivered' as A2AAuditEntry['outcome'] }))).toBe('Delivered');
    expect(auditResult(entry({ outcome: 'queued' }))).toBe('Queued');
    expect(auditResult(entry({ outcome: 'expired' }))).toBe('Expired');
    expect(auditResult(entry({ outcome: 'dropped' }))).toBe('Dropped');
    expect(auditResult(entry({ outcome: 'rejected', reason: 'policy_denied' }))).toBe('Denied');
    expect(auditResult(entry({ outcome: 'rejected', reason: 'rate_limited' }))).toBe('Rejected');
  });

  it('maps reasons to terms and keeps unknown reasons', () => {
    expect(reasonLabel('policy_denied')).toBe('Policy Denied');
    expect(reasonLabel('unknown_principal')).toBe('Unknown Principal');
    expect(reasonLabel('rate_limited')).toBe('Rate Limited');
    expect(reasonLabel('too_large')).toBe('Message Too Large');
    expect(reasonLabel('hop_limit')).toBe('Hop Limit Exceeded');
    expect(reasonLabel('target_unreachable')).toBe('Destination Unreachable');
    expect(reasonLabel('duplicate')).toBe('Duplicate');
    expect(reasonLabel('expired')).toBe('Expired');
    expect(reasonLabel('something_else')).toBe('something_else');
    expect(reasonLabel(undefined)).toBe('—');
  });
});

describe('can-message decisions', () => {
  it('maps server decisions', () => {
    expect(decisionInfo('allowed', 'ns/p/r')).toEqual({ decision: 'Allow', matched: 'ns/p/r' });
    expect(decisionInfo('denied_by_rule', 'ns/p/deny')).toEqual({ decision: 'Deny', matched: 'ns/p/deny' });
    expect(decisionInfo('denied_by_default')).toEqual({ decision: 'Deny', matched: 'Default' });
    expect(decisionInfo('unknown_sender')).toEqual({ decision: null, note: 'Source Not Active', matched: null });
    expect(decisionInfo('unknown_receiver')).toEqual({ decision: null, note: 'Destination Not Active', matched: null });
  });
});

describe('rule references and YAML', () => {
  it('parses namespace/policy/rule references', () => {
    expect(parseRuleRef('agents/team-platform/mesh')).toEqual({ namespace: 'agents', policy: 'team-platform', rule: 'mesh' });
    expect(parseRuleRef('nope')).toBeNull();
  });

  it('keeps only stored fields', () => {
    expect(cleanRule({ name: 'r', effect: 'Allow', from: { team: 'x' }, to: { agent: 'y' }, when: 'request.hop < 3' })).toEqual({
      name: 'r',
      effect: 'Allow',
      from: { team: 'x' },
      to: { agent: 'y' },
      when: 'request.hop < 3',
    });
    expect(cleanRule({ name: 'r', effect: 'Deny' })).toEqual({ name: 'r', effect: 'Deny' });
  });

  it('renders the policy object as YAML', () => {
    const p = policy({ spec: { rules: [{ name: 'mesh', effect: 'Allow', from: { team: 'platform' } }] } });
    const y = policyYaml(p);
    expect(y).toContain('kind: A2APolicy');
    expect(y).toContain('name: team-platform');
    expect(y).toContain('effect: Allow');
    expect(y).toContain('team: platform');
  });
});

describe('subject rules for the card', () => {
  const p = policy({ spec: { rules: [] } });
  it('matches agents and teams by name on either side', () => {
    const policies = [
      policy({
        spec: {
          rules: [
            { name: 'out', effect: 'Allow', from: { agent: 'a1' }, to: { team: 'platform' } },
            { name: 'in', effect: 'Allow', from: { role: 'worker' }, to: { agent: 'a1' } },
            { name: 'both', effect: 'Allow', from: { agent: 'a1' }, to: { agent: 'a1' } },
            { name: 'other', effect: 'Allow', from: { agent: 'zz' }, to: { agent: 'yy' } },
          ],
        },
      }),
    ];
    const rows = rulesForSubject(policies, { agent: 'a1' });
    expect(rows.map((r) => [r.rule.name, r.direction, r.peer])).toEqual([
      ['out', 'Outbound', { team: 'platform' }],
      ['in', 'Inbound', { role: 'worker' }],
      ['both', 'Both', { agent: 'a1' }],
    ]);
    expect(rows.length).toBe(3);
  });

  it('matches by team', () => {
    const policies = [
      policy({ spec: { rules: [{ name: 'x', effect: 'Allow', from: { team: 'platform' }, to: { agent: 'a2' } }] } }),
    ];
    expect(rulesForSubject(policies, { team: 'platform' }).map((r) => [r.direction, r.peer])).toEqual([['Outbound', { agent: 'a2' }]]);
  });

  it('ignores rules that do not name the subject', () => {
    expect(rulesForSubject([p], { agent: 'a1' })).toEqual([]);
  });
});
