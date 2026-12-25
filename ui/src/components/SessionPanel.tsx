import React from 'react';
import type { AgentSessionRemoteControlStatus, SessionInfo } from '../api/client';
import { sessionRemoteControlBadgeClasses } from '../utils/jobStatus';

// Format token count to human-readable string
function formatTokens(count: number): string {
  if (count >= 1_000_000) return `${(count / 1_000_000).toFixed(1)}M`;
  if (count >= 1_000) return `${(count / 1_000).toFixed(1)}k`;
  return count.toString();
}

// Format cost string to display value. Returns '-' for missing/zero cost.
function formatCost(cost?: string): string {
  if (!cost) return '-';
  const num = parseFloat(cost);
  if (isNaN(num) || num === 0) return '-';
  return `$${num.toFixed(4)}`;
}

// Check if cost has a meaningful (non-zero) value
function hasCost(cost?: string): boolean {
  if (!cost) return false;
  const num = parseFloat(cost);
  return !isNaN(num) && num > 0;
}

// Whether a session's remote-control state is shown: engines that cannot do
// remote control (OpenCode) report NotSupported and are not shown, and an
// absent status is not shown.
export function sessionRemoteControlVisible(rc?: AgentSessionRemoteControlStatus): boolean {
  return !!rc && !!rc.state && rc.state !== 'NotSupported';
}

// The state chip and the name the engine reports for the session's remote
// control. The reason (message) is carried as the chip's tooltip.
export function RemoteControlBadge({ rc }: { rc: AgentSessionRemoteControlStatus }) {
  return (
    <span className="inline-flex items-center gap-1.5">
      <span
        className={`px-2 py-0.5 rounded font-medium text-xs ${sessionRemoteControlBadgeClasses(rc.state)}`}
        title={rc.message}
      >
        {rc.state}
      </span>
      {rc.name && <span className="font-mono text-xs text-slate-500">{rc.name}</span>}
    </span>
  );
}

// The link to the remote-control session: an icon button that opens a new
// tab, only while the connection is up (state On) and the engine reported an
// https address.
export function RemoteControlLink({ rc, label }: { rc: AgentSessionRemoteControlStatus; label?: string }) {
  if (rc.state !== 'On' || !rc.url || !rc.url.startsWith('https://')) return null;
  return (
    <a
      href={rc.url}
      target="_blank"
      rel="noopener noreferrer"
      title="Open remote control"
      aria-label={label ? `Open remote control for ${label}` : 'Open remote control'}
      className="inline-flex items-center justify-center w-10 h-10 sm:w-auto sm:h-auto sm:p-1.5 text-stone-500 hover:text-stone-700 hover:bg-stone-100 rounded-lg"
    >
      <svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M15 3h6v6" />
        <path d="M10 14 21 3" />
        <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
      </svg>
    </a>
  );
}

function SessionSummaryCards({ session }: { session: SessionInfo }) {
  const summary = session.summary;
  if (!summary) return null;

  const input = summary.tokenUsage?.input || 0;
  const output = summary.tokenUsage?.output || 0;
  const cached = summary.tokenUsage?.cache || 0;
  const showCost = hasCost(summary.cost);

  return (
    <div className={`grid ${showCost ? 'grid-cols-2 sm:grid-cols-4' : 'grid-cols-2 sm:grid-cols-3'} gap-3`}>
      {/* Messages */}
      <div className="bg-stone-50 rounded-lg p-3 border border-stone-100">
        <dt className="text-[10px] font-display font-medium text-stone-400">Messages</dt>
        <dd className="mt-1 text-lg font-semibold text-stone-800 font-mono">{summary.messageCount || 0}</dd>
      </div>

      {/* Input tokens */}
      <div className="bg-stone-50 rounded-lg p-3 border border-stone-100">
        <dt className="text-[10px] font-display font-medium text-stone-400">Input</dt>
        <dd className="mt-1 text-lg font-semibold text-stone-800 font-mono">{formatTokens(input)}</dd>
        {cached > 0 && (
          <p className="text-[10px] text-stone-400 mt-0.5">+ {formatTokens(cached)} cached</p>
        )}
      </div>

      {/* Output tokens */}
      <div className="bg-stone-50 rounded-lg p-3 border border-stone-100">
        <dt className="text-[10px] font-display font-medium text-stone-400">Output</dt>
        <dd className="mt-1 text-lg font-semibold text-stone-800 font-mono">{formatTokens(output)}</dd>
      </div>

      {/* Cost - only shown when > 0 */}
      {showCost && (
        <div className="bg-stone-50 rounded-lg p-3 border border-stone-100">
          <dt className="text-[10px] font-display font-medium text-stone-400">Cost</dt>
          <dd className="mt-1 text-lg font-semibold text-stone-800 font-mono">{formatCost(summary.cost)}</dd>
        </div>
      )}
    </div>
  );
}

interface SessionPanelProps {
  session: SessionInfo;
  // The session's remote-control state, when the panel is shown for a session
  // that reports one (jobs started from a session).
  remoteControl?: AgentSessionRemoteControlStatus;
}

function SessionPanel({ session, remoteControl }: SessionPanelProps) {
  if (!session.summary) return null;

  return (
    <div>
      {sessionRemoteControlVisible(remoteControl) && remoteControl && (
        <div className="flex items-center gap-2 mb-3">
          <span className="text-xs font-display font-semibold text-stone-500">Remote Control</span>
          <RemoteControlBadge rc={remoteControl} />
          <RemoteControlLink rc={remoteControl} />
        </div>
      )}
      <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">
        Session Summary
      </h3>
      <SessionSummaryCards session={session} />
    </div>
  );
}

export default SessionPanel;
export {
  SessionSummaryCards,
  formatTokens,
  formatCost,
  hasCost,
};
