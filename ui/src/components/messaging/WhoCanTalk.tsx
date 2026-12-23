// Copyright Contributors to the kubeadp project

import React, { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import {
  a2aApi,
  engineDisplayName,
  type A2ADirectoryEntry,
  type A2APolicyItem,
  type A2APrincipalSelector,
} from '../../api/client';
import EmptyState, { MessagingIcon } from '../EmptyState';
import Select from '../Select';
import { describeSide, stateBadge } from './text';

const RUNS_SHOWN = 5;

const entryKey = (e: A2ADirectoryEntry): string => `${e.namespace}/${e.kind}/${e.name}`;

const entryPath = (e: A2ADirectoryEntry): string =>
  `/${e.kind === 'agent' ? 'agents' : e.kind === 'job' ? 'jobs' : 'sessions'}/${e.namespace}/${e.name}`;

/** Whom the rules name as receivers of this agent's messages, in words. */
export function sendRules(agent: A2ADirectoryEntry, policies: A2APolicyItem[]): string {
  const names = (side?: A2APrincipalSelector) =>
    (!side?.team || side.team === agent.team) &&
    (!side?.agent || side.agent === agent.name) &&
    (!side?.role || side.role === (agent.role || 'worker'));
  const allowed = new Set<string>();
  const refused = new Set<string>();
  for (const rule of policies.flatMap((p) => p.spec.rules || [])) {
    if (rule.actions?.length && !rule.actions.includes('send')) continue;
    // Rules for single jobs, labels and identities say nothing about the whole agent.
    if (!names(rule.from) || rule.from?.labels || rule.from?.spiffe) continue;
    const target =
      rule.to?.team && rule.to.team === agent.team && Object.keys(rule.to).length === 1
        ? 'everyone in its team'
        : describeSide(rule.to);
    (rule.effect === 'Deny' ? refused : allowed).add(target);
  }
  const list = (set: Set<string>) => {
    const all = set.has('everyone') ? ['everyone'] : [...set];
    return all.length > 3 ? `${all.slice(0, 3).join(', ')} and ${all.length - 3} more` : all.join(', ');
  };
  if (!allowed.size) return 'May message no one, because no rule allows it.';
  return `May message ${list(allowed)}${refused.size ? `, but not ${list(refused)}` : ''}.`;
}

function StateBadge({ state }: { state?: string }) {
  const { label, tone } = stateBadge(state);
  return <span className={`rounded-full px-2 py-0.5 text-xs font-medium ${tone}`}>{label}</span>;
}

function CanMessageCheck({
  directory,
  onAddRule,
}: {
  directory: A2ADirectoryEntry[];
  onAddRule: (from: A2ADirectoryEntry, to: A2ADirectoryEntry) => void;
}) {
  const [fromKey, setFrom] = useState('');
  const [toKey, setTo] = useState('');
  const options = useMemo(() => {
    const many = new Set(directory.map((e) => e.namespace)).size > 1;
    return directory.map((e) => ({
      value: entryKey(e),
      label: `${e.name}${e.kind === 'agent' ? '' : ` (${e.kind})`}${many ? ` in ${e.namespace}` : ''}`,
    }));
  }, [directory]);
  const from = directory.find((e) => entryKey(e) === fromKey);
  const to = directory.find((e) => entryKey(e) === toKey);
  const check = useQuery({
    // Below the key of the rules, so that a saved rule asks again.
    queryKey: ['a2a-policies', 'can-message', fromKey, toKey],
    queryFn: () =>
      a2aApi.canMessage(from!.namespace, {
        from: from!.name,
        fromKind: from!.kind,
        to: to!.name,
        toKind: to!.kind,
        toNamespace: to!.namespace,
      }),
    enabled: !!from && !!to && fromKey !== toKey,
  });
  const answer = check.data;

  return (
    <section className="rounded-xl border border-stone-200 bg-white p-4 shadow-card" aria-label="Check">
      <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
        <span className="text-sm font-medium text-stone-800">Can</span>
        <div className="min-w-0 flex-1">
          <Select options={options} value={fromKey} placeholder="Choose a sender" onChange={setFrom} aria-label="Sender" />
        </div>
        <span className="text-sm font-medium text-stone-800">message</span>
        <div className="min-w-0 flex-1">
          <Select options={options} value={toKey} placeholder="Choose a receiver" onChange={setTo} aria-label="Receiver" />
        </div>
        <span className="hidden text-sm font-medium text-stone-800 sm:inline">?</span>
      </div>
      <div aria-live="polite">
        {fromKey && fromKey === toKey && <p className="mt-3 text-sm text-stone-500">Choose two different names.</p>}
        {check.isLoading && check.fetchStatus !== 'idle' && <p className="mt-3 text-sm text-stone-500">Checking…</p>}
        {check.error && <p className="mt-3 text-sm text-red-600">{(check.error as Error).message}</p>}
        {answer && from && to && (
          <div className="mt-3 flex flex-wrap items-center gap-2" data-testid="can-message-answer">
            <span
              className={`rounded-full px-2 py-0.5 text-xs font-semibold ${
                answer.allowed ? 'bg-emerald-50 text-emerald-700' : 'bg-red-50 text-red-700'
              }`}
            >
              {answer.allowed ? 'Yes' : 'No'}
            </span>
            <span className="min-w-0 break-words text-sm text-stone-700">{answer.reason}</span>
            {answer.decision === 'denied_by_default' && (
              <button
                type="button"
                onClick={() => onAddRule(from, to)}
                className="text-sm font-medium text-primary-600 hover:underline"
              >
                Add Rule
              </button>
            )}
          </div>
        )}
      </div>
    </section>
  );
}

function AgentRow({
  agent,
  runs,
  policies,
}: {
  agent: A2ADirectoryEntry;
  runs: A2ADirectoryEntry[];
  policies: A2APolicyItem[];
}) {
  const [all, setAll] = useState(false);
  return (
    <li className="px-4 py-3" data-testid="talk-agent">
      <div className="flex flex-wrap items-center gap-2">
        <Link to={entryPath(agent)} className="break-all text-sm font-medium text-stone-800 hover:text-primary-600">
          {agent.name}
        </Link>
        <StateBadge state={agent.state} />
        {agent.engine && <span className="text-xs text-stone-500">{engineDisplayName(agent.engine)}</span>}
      </div>
      <p className="mt-1 text-xs text-stone-500">{sendRules(agent, policies)}</p>
      {runs.length > 0 && (
        <ul className="mt-2 space-y-1 border-l-2 border-stone-200 pl-3">
          {(all ? runs : runs.slice(0, RUNS_SHOWN)).map((run) => (
            <li key={entryKey(run)} className="flex flex-wrap items-center gap-2 text-xs">
              <span className="text-stone-500">{run.kind === 'job' ? 'Job' : 'Session'}</span>
              <Link to={entryPath(run)} className="break-all text-stone-700 hover:text-primary-600">
                {run.name}
              </Link>
              <StateBadge state={run.state} />
            </li>
          ))}
          {runs.length > RUNS_SHOWN && (
            <li>
              <button
                type="button"
                onClick={() => setAll(!all)}
                className="text-xs font-medium text-primary-600 hover:underline"
              >
                {all ? 'Show Fewer' : `Show All ${runs.length}`}
              </button>
            </li>
          )}
        </ul>
      )}
    </li>
  );
}

export default function WhoCanTalk({
  directory,
  policies,
  onAddRule,
}: {
  directory: A2ADirectoryEntry[];
  policies: A2APolicyItem[];
  onAddRule: (from: A2ADirectoryEntry, to: A2ADirectoryEntry) => void;
}) {
  const { teams, runs } = useMemo(() => {
    const byTeam = new Map<string, A2ADirectoryEntry[]>();
    const byAgent = new Map<string, A2ADirectoryEntry[]>();
    for (const e of directory) {
      const map = e.kind === 'agent' ? byTeam : byAgent;
      const key = e.kind === 'agent' ? e.team || '' : `${e.namespace}/${e.agent}`;
      map.set(key, [...(map.get(key) || []), e]);
    }
    // Agents without a team come last.
    const sorted = [...byTeam].sort(([a], [b]) => Number(!a) - Number(!b) || a.localeCompare(b));
    return { teams: sorted, runs: byAgent };
  }, [directory]);

  if (!teams.length) {
    return (
      <EmptyState
        icon={<MessagingIcon />}
        title="No Agents Yet"
        description="Agents appear here as soon as they exist, together with their sessions and running jobs."
      />
    );
  }
  return (
    <div className="space-y-6">
      <CanMessageCheck directory={directory} onAddRule={onAddRule} />
      {teams.map(([team, agents]) => (
        <section key={team} data-testid="talk-group">
          <h2 className="mb-2 text-sm font-semibold text-stone-800">
            {team ? (
              <Link to={`/teams/${agents[0].namespace}/${team}`} className="hover:text-primary-600">
                {team}
              </Link>
            ) : (
              'Without a Team'
            )}
          </h2>
          <ul className="divide-y divide-stone-100 rounded-xl border border-stone-200 bg-white shadow-card">
            {agents.map((agent) => (
              <AgentRow
                key={entryKey(agent)}
                agent={agent}
                runs={runs.get(`${agent.namespace}/${agent.name}`) || []}
                policies={policies}
              />
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}
