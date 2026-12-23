// Copyright Contributors to the kubeadp project
// The expanded row of a rule: a definition list plus the raw policy YAML.

import React from 'react';
import { useNavigate } from 'react-router-dom';
import type { A2APolicyItem, A2APolicyRule } from '../../api/client';
import RawButton from '../RawButton';
import TimeAgo from '../TimeAgo';
import { ActionList, SelectorList } from './chips';
import { STATUS_LABEL, expiresAt, policyYaml, ruleOrigin, ruleStatus } from './model';

function Item({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">{label}</dt>
      <dd className="mt-0.5 text-[13px] text-stone-800">{children}</dd>
    </div>
  );
}

export default function RuleDetail({
  policy,
  rule,
}: {
  policy: A2APolicyItem;
  rule: A2APolicyRule;
}) {
  const navigate = useNavigate();
  const origin = ruleOrigin(policy);
  const status = ruleStatus(policy, rule);
  const exp = expiresAt(policy, rule);
  const word = origin.kind === 'team' ? 'Team' : origin.kind === 'job' ? 'Job' : origin.kind === 'session' ? 'Session' : 'Custom';

  return (
    <div className="space-y-4">
      <dl className="grid grid-cols-1 gap-x-8 gap-y-3 sm:grid-cols-2 lg:grid-cols-3">
        <Item label="Policy Object">
          <span className="font-mono text-[12px]">
            {policy.namespace}/{policy.name}
          </span>
        </Item>
        <Item label="Namespace">{policy.namespace}</Item>
        <Item label="Owner">{origin.kind === 'custom' ? '—' : `${word} ${origin.name}`}</Item>
        <Item label="Source">
          <SelectorList selector={rule.from} />
        </Item>
        <Item label="Destination">
          <SelectorList selector={rule.to} />
        </Item>
        <Item label="Actions">
          <ActionList actions={rule.actions} />
        </Item>
        <Item label="Condition">
          {rule.when ? (
            <span className="break-all font-mono text-[12px]">{rule.when}</span>
          ) : (
            <span className="text-stone-400">—</span>
          )}
        </Item>
        <Item label="Lifetime">{rule.ttl ? rule.ttl : 'Unlimited'}</Item>
        {exp !== null && (
          <Item label={exp <= Date.now() ? 'Expired' : 'Expires'}>
            <span title={new Date(exp).toISOString()}>
              <TimeAgo date={new Date(exp).toISOString()} />
            </span>
          </Item>
        )}
        <Item label="Created">
          {policy.createdAt ? <TimeAgo date={policy.createdAt} /> : '—'}
        </Item>
        <Item label="Status">
          <span className={status.state === 'invalid' ? 'text-red-700' : status.state === 'expired' ? 'text-amber-700' : 'text-emerald-700'}>
            {STATUS_LABEL[status.state]}
          </span>
          {status.error && <span className="ml-2 text-red-600">{status.error}</span>}
        </Item>
      </dl>
      <div className="flex flex-wrap items-center gap-4 border-t border-stone-200 pt-3">
        <button
          type="button"
          onClick={() => navigate(`/messaging?tab=audit&rule=${encodeURIComponent(`${policy.namespace}/${policy.name}/${rule.name}`)}`)}
          className="text-sm font-medium text-primary-600 hover:underline"
        >
          View Matches
        </button>
        <RawButton
          listenHash={false}
          loadYaml={() => policyYaml(policy)}
          resource="A2APolicy"
          subtitle={`${policy.namespace}/${policy.name}`}
        />
      </div>
    </div>
  );
}
