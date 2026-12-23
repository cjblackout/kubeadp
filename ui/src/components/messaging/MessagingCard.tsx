// Copyright Contributors to the kubeadp project

import React from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { a2aApi, type A2APrincipalSelector } from '../../api/client';
import { LABEL_LINEAGE, ruleSentence } from './text';

const RULES_SHOWN = 4;

/** The messaging rules that name one agent or its team, on the page of that agent or team. */
export default function MessagingCard({
  namespace,
  agent,
  team,
}: {
  namespace: string;
  agent?: string;
  team?: string;
}) {
  const { data, isLoading, error } = useQuery({
    queryKey: ['a2a-policies', namespace],
    queryFn: () => a2aApi.listPolicies(namespace),
  });
  const names = (side?: A2APrincipalSelector) =>
    !!side && ((!!agent && side.agent === agent) || (!!team && !side.agent && side.team === team));
  const rules = (data?.items || [])
    .filter((p) => !p.labels?.[LABEL_LINEAGE])
    .flatMap((p) => (p.spec.rules || []).map((rule) => ({ rule, key: `${p.name}/${rule.name}` })))
    .filter(({ rule }) => names(rule.from) || names(rule.to));

  return (
    <section className="rounded-xl border border-stone-200 bg-white p-5 shadow-card" data-testid="messaging-card">
      <div className="flex items-center justify-between gap-3">
        <h3 className="text-sm font-semibold text-stone-800">Messaging</h3>
        <Link to="/messaging" className="text-xs font-medium text-primary-600 hover:underline">
          Open Agent Messaging
        </Link>
      </div>
      {isLoading ? (
        <p className="mt-2 text-sm text-stone-500">Loading…</p>
      ) : error ? (
        <p className="mt-2 text-sm text-red-600">{(error as Error).message}</p>
      ) : rules.length ? (
        <ul className="mt-2 space-y-1.5 text-sm text-stone-700">
          {rules.slice(0, RULES_SHOWN).map(({ rule, key }) => (
            <li key={key} className="break-words">
              {ruleSentence(rule)}
            </li>
          ))}
          {rules.length > RULES_SHOWN && (
            <li>
              <Link to="/messaging?tab=rules" className="text-xs font-medium text-primary-600 hover:underline">
                {rules.length - RULES_SHOWN} More
              </Link>
            </li>
          )}
        </ul>
      ) : (
        <p className="mt-2 text-sm text-stone-500">
          No rule names this {agent ? 'agent' : 'team'}. What no rule allows is refused.
        </p>
      )}
    </section>
  );
}
