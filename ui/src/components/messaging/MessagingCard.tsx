// Copyright Contributors to the kubeadp project
// The messaging rules that name one agent or its team, on the page of that
// agent or team.

import React from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { a2aApi } from '../../api/client';
import { ActionChips, EffectBadge, SelectorChips } from './chips';
import { rulesForSubject, type CardRow } from './model';
import { ResourceTable, type ResourceColumn } from '../ResourceTable';

const COLUMNS: ResourceColumn<CardRow>[] = [
  { key: 'peer', label: 'Peer', mobileRole: 'name', render: (r) => <SelectorChips selector={r.peer} /> },
  {
    key: 'direction',
    label: 'Direction',
    mobileLabel: 'Direction',
    mobileLine: true,
    render: (r) => <span className="text-[13px] text-stone-700">{r.direction}</span>,
  },
  {
    key: 'actions',
    label: 'Actions',
    mobileLabel: 'Actions',
    mobileLine: true,
    render: (r) => <ActionChips actions={r.rule.actions} />,
  },
  { key: 'effect', label: 'Effect', mobileRole: 'state', render: (r) => <EffectBadge effect={r.rule.effect} /> },
];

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
        <div className="mt-3 rounded-xl border border-stone-200">
          <ResourceTable<CardRow>
            rows={rows}
            columns={COLUMNS}
            getRowKey={(r) => `${r.policy.name}/${r.rule.name}/${r.direction}`}
            emptyState={null}
            ariaLabel="Messaging rules"
          />
        </div>
      ) : (
        <p className="mt-2 text-sm text-stone-500">No matching rules. Default: deny.</p>
      )}
    </section>
  );
}
