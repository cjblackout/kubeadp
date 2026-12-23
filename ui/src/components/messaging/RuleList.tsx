// Copyright Contributors to the kubeadp project

import React from 'react';
import type { A2APolicyItem, A2APolicyRule } from '../../api/client';
import CollapsibleSection from '../CollapsibleSection';
import EmptyState, { MessagingIcon } from '../EmptyState';
import { DeleteActionIcon, EditActionIcon, RowActionButton } from '../ResourceTable';
import { LABEL_LINEAGE, automaticReason, isAutomatic, ruleSentence } from './text';

const CARD = 'divide-y divide-stone-100 rounded-xl border border-stone-200 bg-white shadow-card';

function Rule({
  policy,
  rule,
  note,
  actions,
}: {
  policy: A2APolicyItem;
  rule: A2APolicyRule;
  note?: string;
  actions?: React.ReactNode;
}) {
  return (
    <li className="flex items-start justify-between gap-3 px-4 py-3" data-testid="rule-line">
      <div className="min-w-0 break-words">
        <p className="text-sm text-stone-800">{ruleSentence(rule)}</p>
        <p className="mt-1 text-xs text-stone-500">
          {note || `${rule.name} in ${policy.namespace}`}
          {rule.when && (
            <>
              {' · only when '}
              <code>{rule.when}</code>
            </>
          )}
          {rule.ttl && ` · expires after ${rule.ttl}`}
        </p>
        {policy.error && <p className="mt-1 text-xs text-red-600">Not in effect: {policy.error}</p>}
      </div>
      {actions && <div className="flex shrink-0 items-center gap-1">{actions}</div>}
    </li>
  );
}

const rulesOf = (policies: A2APolicyItem[]) =>
  policies.flatMap((policy) =>
    (policy.spec.rules || []).map((rule, index) => ({
      policy,
      rule,
      index,
      key: `${policy.namespace}/${policy.name}/${index}`,
    }))
  );

export default function RuleList({
  policies,
  onEdit,
  onDelete,
}: {
  policies: A2APolicyItem[];
  onEdit: (policy: A2APolicyItem, index: number) => void;
  onDelete: (policy: A2APolicyItem, index: number) => void;
}) {
  const own = rulesOf(policies.filter((p) => !isAutomatic(p)));
  const automatic = policies.filter(isAutomatic);
  const general = rulesOf(automatic.filter((p) => !p.labels?.[LABEL_LINEAGE]));
  const runs = rulesOf(automatic.filter((p) => p.labels?.[LABEL_LINEAGE]));

  return (
    <div className="space-y-6">
      <p className="text-sm text-stone-600">
        Everything that no rule allows is refused. A rule that refuses always wins.
      </p>
      <section aria-labelledby="your-rules">
        <h2 id="your-rules" className="mb-2 text-sm font-semibold text-stone-800">
          Your Rules
        </h2>
        {own.length ? (
          <ul className={CARD}>
            {own.map(({ policy, rule, index, key }) => (
              <Rule
                key={key}
                policy={policy}
                rule={rule}
                actions={
                  <>
                    <RowActionButton title={`Edit rule ${rule.name}`} onClick={() => onEdit(policy, index)}>
                      <EditActionIcon />
                    </RowActionButton>
                    <RowActionButton
                      title={`Delete rule ${rule.name}`}
                      variant="danger"
                      onClick={() => onDelete(policy, index)}
                    >
                      <DeleteActionIcon />
                    </RowActionButton>
                  </>
                }
              />
            ))}
          </ul>
        ) : (
          <EmptyState
            icon={<MessagingIcon />}
            title="No Rules of Your Own"
            description="Add a rule to let agents of different teams message each other, or to refuse something the automatic rules allow."
          />
        )}
      </section>
      {automatic.length > 0 && (
        <section aria-labelledby="automatic-rules" className="space-y-2">
          <h2 id="automatic-rules" className="text-sm font-semibold text-stone-800">
            Automatic Rules
          </h2>
          {general.length > 0 && (
            <ul className={CARD}>
              {general.map(({ policy, rule, key }) => (
                <Rule key={key} policy={policy} rule={rule} note={automaticReason(policy)} />
              ))}
            </ul>
          )}
          {runs.length > 0 && (
            <CollapsibleSection
              title={`Rules for Jobs and Their Starters (${runs.length})`}
              description="A job may talk to whoever started it and to the jobs it started."
            >
              <ul className="max-h-[32rem] divide-y divide-stone-100 overflow-y-auto">
                {runs.map(({ policy, rule, key }) => (
                  <Rule key={key} policy={policy} rule={rule} note={automaticReason(policy)} />
                ))}
              </ul>
            </CollapsibleSection>
          )}
        </section>
      )}
    </div>
  );
}
