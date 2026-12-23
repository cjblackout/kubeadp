// Copyright Contributors to the kubeadp project

import React, { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import type { A2AAuditQueryResponse, A2ARunRef } from '../../api/client';
import EmptyState, { MessagingIcon } from '../EmptyState';
import Select from '../Select';
import TimeAgo from '../TimeAgo';
import { RESULT_TONES, auditResult, reasonWords, type Result } from './text';

function Party({ run, agent }: { run?: A2ARunRef; agent: string }) {
  if (!run?.name) return <span className="break-all text-stone-800">{agent}</span>;
  const base = run.kind === 'job' ? 'jobs' : run.kind === 'session' ? 'sessions' : 'agents';
  return (
    <Link
      to={`/${base}/${run.namespace}/${run.name}`}
      title={run.kind === 'agent' ? undefined : `Runs on agent ${run.agent || agent}`}
      className="break-all text-stone-800 hover:text-primary-600"
    >
      {run.name}
    </Link>
  );
}

export default function ActivityList({
  audit,
  onShowRules,
}: {
  audit: A2AAuditQueryResponse;
  onShowRules: () => void;
}) {
  const [agent, setAgent] = useState('');
  const [result, setResult] = useState('');
  const rows = useMemo(() => [...(audit.rows || [])].sort((a, b) => b.timestamp - a.timestamp), [audit]);
  const agents = useMemo(
    () => [...new Set(rows.flatMap((r) => [r.fromAgentId, r.toAgentId]))].filter(Boolean).sort(),
    [rows]
  );

  if (!audit.enabled) {
    return (
      <EmptyState
        icon={<MessagingIcon />}
        title="Recording Is Off"
        description="Nobody records which agent messaged which. An administrator can turn the recording on in the configuration."
        action={{ label: 'Open Configuration', to: '/config' }}
      />
    );
  }
  if (!rows.length) {
    return (
      <EmptyState
        icon={<MessagingIcon />}
        title="No Messages Yet"
        description="As soon as agents message each other, every message appears here with its result. The text of a message is never recorded."
      />
    );
  }
  const shown = rows.filter(
    (r) =>
      (!agent || r.fromAgentId === agent || r.toAgentId === agent) && (!result || auditResult(r) === result)
  );
  return (
    <div className="space-y-4">
      <div className="grid gap-3 sm:max-w-lg sm:grid-cols-2">
        <Select
          aria-label="Agent"
          options={[{ value: '', label: 'All Agents' }, ...agents.map((n) => ({ value: n, label: n }))]}
          value={agent}
          onChange={setAgent}
        />
        <Select
          aria-label="Result"
          options={[
            { value: '', label: 'All Results' },
            ...(Object.keys(RESULT_TONES) as Result[]).map((r) => ({ value: r, label: r })),
          ]}
          value={result}
          onChange={setResult}
        />
      </div>
      {shown.length ? (
        <ul
          className="divide-y divide-stone-100 rounded-xl border border-stone-200 bg-white shadow-card"
          data-testid="activity-list"
        >
          {shown.map((row, i) => {
            const outcome = auditResult(row);
            const why = outcome === 'Delivered' || outcome === 'Waiting' ? '' : reasonWords(row.reason);
            return (
              <li key={`${row.messageId}/${row.outcome}/${i}`} className="px-4 py-3">
                <div className="flex flex-wrap items-center gap-2 text-sm">
                  <Party run={row.fromRun} agent={row.fromAgentId} />
                  <span className="text-stone-500">to</span>
                  <Party run={row.toRun} agent={row.toAgentId} />
                  <span className={`rounded-full px-2 py-0.5 text-xs font-medium ${RESULT_TONES[outcome]}`}>
                    {outcome}
                  </span>
                  <span className="ml-auto text-xs text-stone-500">
                    <TimeAgo date={new Date(row.timestamp * 1000).toISOString()} />
                  </span>
                </div>
                {(why || row.rule) && (
                  <p className="mt-1 break-words text-xs text-stone-500">
                    {why}
                    {why && row.rule && ' · '}
                    {row.rule && (
                      <button type="button" onClick={onShowRules} className="text-primary-600 hover:underline">
                        Rule {row.rule}
                      </button>
                    )}
                  </p>
                )}
              </li>
            );
          })}
        </ul>
      ) : (
        <EmptyState icon={<MessagingIcon />} title="Nothing Matches" description="No message matches the filters. Choose another agent or result." />
      )}
      {audit.truncated && <p className="text-xs text-stone-500">Only the newest messages are shown.</p>}
    </div>
  );
}
