import React, { useState } from 'react';
import { formatConditionType, formatReason, formatStatus, formatConditionMessage } from '../lib/conditions';
import TimeAgo from './TimeAgo';

export interface ConditionItem {
  type: string;
  status: string;
  reason?: string;
  message?: string;
  lastTransitionTime?: string;
}

const UNHEALTHY_TRUE_TYPES = new Set([
  'WorkerSyncStale',
  'Suspended',
  'Queued',
  'JobStalled',
  'JobLost',
  'Failed',
  'Stopped',
  'QuotaDenied',
  'QuotaHeld',
  'GitSyncPending',
  'EngineSetupRequired',
  'QuotaWarning',
  'QuotaExceeded',
  'QuotaExhausted',
  'WaitingForQuota',
]);

function isConditionInformational(c: ConditionItem): boolean {
  if (c.status !== 'False') return false;
  if (c.type === 'TeamValid' && c.reason === 'NoTeam') return true;
  if (c.type === 'InstructionsLoaded' && c.reason === 'NotConfigured') return true;
  if (c.type === 'EngineSetupRequired' && c.reason === 'Ready') return true;
  return false;
}

function isConditionUnhealthy(c: ConditionItem): boolean {
  if (isConditionInformational(c)) return false;
  return c.status === (UNHEALTHY_TRUE_TYPES.has(c.type) ? 'True' : 'False');
}

interface ConditionsSectionProps {
  conditions?: ConditionItem[];
  title?: string;
}

export default function ConditionsSection({ conditions, title = 'Conditions' }: ConditionsSectionProps) {
  const hasUnhealthy = (conditions ?? []).some(isConditionUnhealthy);
  const [sectionOpen, setSectionOpen] = useState<boolean>(hasUnhealthy);
  const [expandedRows, setExpandedRows] = useState<Record<number, boolean>>({});

  if (!conditions || conditions.length === 0) return null;

  const toggleRow = (idx: number) => {
    setExpandedRows((prev) => ({ ...prev, [idx]: !prev[idx] }));
  };

  return (
    <div data-testid="conditions-section" className="border border-stone-200 rounded-xl bg-white overflow-hidden">
      <button
        type="button"
        onClick={() => setSectionOpen((o) => !o)}
        aria-expanded={sectionOpen}
        className="w-full px-4 py-3 flex items-center justify-between text-left bg-stone-50 hover:bg-stone-100/80 transition-colors"
      >
        <div className="flex items-center gap-2">
          <span className="text-xs font-display font-semibold text-stone-700">
            {title}
          </span>
          <span className="text-xs text-stone-500">({conditions.length})</span>
          {hasUnhealthy ? (
            <span className="px-1.5 py-0.5 rounded text-[10px] font-medium bg-amber-100 text-amber-800">
              Attention
            </span>
          ) : (
            <span className="px-1.5 py-0.5 rounded text-[10px] font-medium bg-emerald-100 text-emerald-700">
              Healthy
            </span>
          )}
        </div>
        <span className="text-xs text-stone-400">{sectionOpen ? 'Hide' : 'Show'}</span>
      </button>

      {sectionOpen && (
        <div className="divide-y divide-stone-100">
          {conditions.map((c, idx) => {
            const isOpen = !!expandedRows[idx];
            const informational = isConditionInformational(c);
            const unhealthy = isConditionUnhealthy(c);
            return (
              <div key={`${c.type}-${idx}`} className="px-4 py-2.5">
                <button
                  type="button"
                  onClick={() => toggleRow(idx)}
                  aria-expanded={isOpen}
                  className="w-full flex items-center justify-between text-left gap-3"
                >
                  <div className="flex items-center gap-2 min-w-0">
                    <span
                      className={`inline-block w-2 h-2 rounded-full shrink-0 ${
                        unhealthy ? 'bg-amber-500' : informational ? 'bg-stone-400' : 'bg-emerald-500'
                      }`}
                    />
                    <span className="text-sm font-medium text-stone-800 break-words sm:truncate">
                      {formatConditionType(c.type)}
                    </span>
                  </div>
                  <div className="flex items-center gap-2 shrink-0 text-xs text-stone-500">
                    <span>{formatStatus(c.status)}</span>
                    <span>{isOpen ? '−' : '+'}</span>
                  </div>
                </button>
                {isOpen && (
                  <div className="mt-2 pl-4 text-xs text-stone-600 space-y-1">
                    {c.reason && (
                      <div>
                        <span className="font-medium text-stone-500">Reason:</span> {formatReason(c.reason)}
                      </div>
                    )}
                    {c.message && (
                      <div className="whitespace-pre-line break-words">
                        <span className="font-medium text-stone-500">Message:</span> {formatConditionMessage(c.message)}
                      </div>
                    )}
                    {c.lastTransitionTime && (
                      <div>
                        <span className="font-medium text-stone-500">Last transition:</span>{' '}
                        <TimeAgo date={c.lastTransitionTime} />
                      </div>
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
