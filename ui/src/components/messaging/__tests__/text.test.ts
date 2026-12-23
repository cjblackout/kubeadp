import { describe, expect, it } from 'vitest';
import type { A2APolicyRule } from '../../../api/client';
import { emptySide, formToRule, ruleToForm, sideIsComplete } from '../form';
import { auditResult, reasonWords, ruleSentence } from '../text';

const rule = (patch: Partial<A2APolicyRule>): A2APolicyRule => ({ name: 'r', effect: 'Allow', ...patch });

describe('ruleSentence', () => {
  it.each<[string, A2APolicyRule]>([
    [
      "Members of team a may message each other, reply to each other, see each other's tasks and see each other in the directory.",
      rule({ from: { team: 'a' }, to: { team: 'a' }, actions: ['send', 'reply', 'read-task', 'list'] }),
    ],
    [
      'Sessions of agent lead may message agent builder and control their jobs.',
      rule({
        from: { agent: 'lead', principalKind: 'session' },
        to: { agent: 'builder' },
        actions: ['jobs:control', 'send'],
      }),
    ],
    [
      'Members of team staging may not message everyone with the label env=production or start jobs on them.',
      rule({
        effect: 'Deny',
        from: { team: 'staging' },
        to: { labels: { env: 'production' } },
        actions: ['send', 'jobs:start'],
      }),
    ],
    ['Everyone may do everything with everyone.', rule({})],
    ['Jobs of worker agents in team a may do everything with everyone.', rule({ from: { team: 'a', role: 'worker', principalKind: 'job' } })],
    ['Agent a may see the tasks of jobs of agent b.', rule({ from: { agent: 'a' }, to: { agent: 'b', principalKind: 'job' }, actions: ['read-task'] })],
  ])('%s', (sentence, r) => {
    expect(ruleSentence(r)).toBe(sentence);
  });
});

describe('rule form', () => {
  it.each<[string, A2APolicyRule]>([
    ['one field per side', rule({ from: { team: 'a' }, to: { agent: 'b' }, actions: ['send'] })],
    ['a kind', rule({ from: { principalKind: 'agent' }, actions: ['list'] })],
    [
      'every field',
      rule({
        effect: 'Deny',
        from: { team: 'a', agent: 'b', role: 'worker', principalKind: 'job', labels: { x: 'y' }, spiffe: 'spiffe://c/*' },
        to: { spiffe: 'spiffe://c/ns' },
        actions: ['send', 'interrupt'],
        when: 'request.hop < 3',
        ttl: '24h0m0s',
      }),
    ],
    ['all actions', rule({ from: { role: 'orchestrator' } })],
  ])('keeps %s', (_, r) => {
    expect(formToRule(ruleToForm(r))).toEqual({ to: undefined, when: undefined, ttl: undefined, actions: undefined, from: undefined, ...r });
  });

  it('does not save a side that names nobody', () => {
    expect(sideIsComplete({ ...emptySide, mode: 'team' })).toBe(false);
    expect(sideIsComplete({ ...emptySide, mode: 'labels', labels: [{ key: '', value: '' }] })).toBe(false);
    expect(sideIsComplete({ ...emptySide, mode: 'team', team: 'a' })).toBe(true);
    expect(sideIsComplete(emptySide)).toBe(true);
  });
});

it('names results and reasons in words', () => {
  expect(auditResult({ outcome: 'injected' })).toBe('Delivered');
  expect(auditResult({ outcome: 'queued' })).toBe('Waiting');
  expect(auditResult({ outcome: 'dropped' })).toBe('Not Delivered');
  expect(auditResult({ outcome: 'rejected' })).toBe('Refused');
  expect(reasonWords('rate_limited')).toBe('Too many messages in a short time');
  expect(reasonWords('something_new')).toBe('something_new');
});
