// Copyright Contributors to the kubeadp project
// The messaging rules that name one agent or its team, on the page of that
// agent or team.

import React from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { a2aApi } from '../../api/client';
import { ActionChips, EffectBadge, SelectorChips } from './chips';
import { rulesForSubject, type CardRow } from './model';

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
  const subject = { agent, team };
  const rows: CardRow[] = (data?.items || []).flatMap((p) => rulesForSubject([p], subject));
  const filter = team ? `team:${team}` : agent ? `agent:${agent}` : '';
  const viewAllTo = `/messaging?tab=rules${filter ? `&search=${encodeURIComponent(filter)}` : ''}`;

  return (
    <section className="rounded-xl border border-stone-200 bg-white p-5 shadow-card" data-testid="messaging-card">
      <div className="flex items-center justify-between gap-3">
        <h3 className="text-sm font-semibold text-stone-800">Messaging Rules</h3>
        <Link to={viewAllTo} className="text-xs font-medium text-primary-600 hover:underline">
          View All
        </Link>
      </div>
      {isLoading ? (
        <p className="mt-2 text-sm text-stone-500">Loading…</p>
      ) : error ? (
        <p className="mt-2 text-sm text-red-600">{(error as Error).message}</p>
      ) : rows.length ? (
        <div className="mt-3 overflow-x-auto">
          <table className="min-w-full divide-y divide-stone-100 text-sm" aria-label="Messaging rules">
            <thead className="bg-stone-50">
              <tr>
                <th className="px-3 py-1.5 text-left text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Direction</th>
                <th className="px-3 py-1.5 text-left text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Peer</th>
                <th className="px-3 py-1.5 text-left text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Actions</th>
                <th className="px-3 py-1.5 text-left text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Effect</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-stone-100 bg-white">
              {rows.map((r, i) => (
                <tr key={`${r.policy.name}/${r.rule.name}-${i}`}>
                  <td className="px-3 py-1.5 text-[13px] text-stone-700">{r.direction}</td>
                  <td className="px-3 py-1.5"><SelectorChips selector={r.peer} /></td>
                  <td className="px-3 py-1.5"><ActionChips actions={r.rule.actions} /></td>
                  <td className="px-3 py-1.5"><EffectBadge effect={r.rule.effect} /></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <p className="mt-2 text-sm text-stone-500">No matching rules. Default: deny.</p>
      )}
    </section>
  );
}
