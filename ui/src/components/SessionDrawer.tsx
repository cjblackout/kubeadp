import React, { useState, useEffect, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api, { AgentSession, AgentSessionRemoteControlStatus, AgentSessionSpec, RunEffectiveSettings, RunSettingEntry } from '../api/client';
import { EngineLabel } from './EngineLabel';
import { useToast } from '../contexts/ToastContext';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { usePendingRows } from '../hooks/usePendingRows';
import SessionTerminal from './SessionTerminal';
import SessionShareDialog from './SessionShareDialog';
import ConfirmDialog from './ConfirmDialog';
import SessionForm from './SessionForm';
import RawButton from './RawButton';
import AccessTab from './AccessTab';
import HindsightMemoryRows, { HindsightMemoryInfo } from './HindsightMemoryRows';
import { EditIconButton } from './EditIconButton';
import FilesViewer from './FilesViewer';
import SessionLog from './SessionLog';
import { ActionIconButton, DeleteIconButton, PlayIcon, RestartIcon, ShareIconButton, StopIcon } from './ActionIconButtons';
import { RemoteControlBadge, RemoteControlLink, sessionRemoteControlVisible } from './SessionPanel';
import { DisplayName } from './DisplayName';
import { resourceToYaml } from '../lib/yaml';
import { formatConditionType, formatReason, formatStatus, formatConditionMessage } from '../lib/conditions';
import { formatSeconds } from '../utils/time';
import StatusBadge from './StatusBadge';

type View = 'terminal' | 'log' | 'message' | 'files' | 'config' | 'access';

const VIEWS: Array<{ id: View; label: string }> = [
  { id: 'terminal', label: 'Terminal' },
  { id: 'log', label: 'Log' },
  { id: 'files', label: 'Files' },
  { id: 'config', label: 'Config' },
  { id: 'access', label: 'Access' },
];

function phaseLabel(phase: string): string {
  if (phase === 'Running') return 'Running';
  if (phase === 'Stopped') return 'Stopped';
  if (phase === 'Failed') return 'Failed';
  if (phase) return phase;
  return 'Pending';
}

function SpecValue({ value }: { value: React.ReactNode }) {
  return <dd className="mt-0.5 text-xs font-mono text-stone-800 break-all">{value}</dd>;
}

function SpecRow({ label, value }: { label: string; value?: React.ReactNode }) {
  if (value === undefined || value === null || value === '' || value === false) return null;
  return (
    <div>
      <dt className="text-[11px] text-stone-400">{label}</dt>
      <SpecValue value={value} />
    </div>
  );
}

function originLabel(origin: string): string {
  const labels: Record<string, string> = {
    job: 'Job',
    session: 'Session',
    project: 'Project',
    agent: 'Agent',
    config: 'Config',
  };
  return labels[origin] ?? origin;
}

function effectiveRows(effective?: RunEffectiveSettings): Array<{ name: string; type: string; source: string }> {
  const rows: Array<{ name: string; type: string; source: string }> = [];
  if (!effective) return rows;
  if (effective.grantsOrigin) {
    rows.push({ name: 'Sandbox Grants', type: 'Grants', source: originLabel(effective.grantsOrigin) });
  }
  const add = (type: string, entries?: RunSettingEntry[]) => {
    for (const e of entries ?? []) {
      rows.push({ name: e.name, type, source: originLabel(e.origin) });
    }
  };
  add('Credential', effective.credentials);
  add('Context', effective.contexts);
  add('Skill', effective.skills);
  add('MCP Server', effective.mcpServers);
  return rows;
}

function SessionConfigView({ session, spec, configHash, conditions, hindsightBank, hindsightMemory, effective, remoteControl }: {
  spec?: AgentSessionSpec;
  session: AgentSession;
  configHash?: string;
  conditions?: Array<{ type: string; status: string; reason?: string; message?: string }>;
  hindsightBank?: string;
  hindsightMemory?: HindsightMemoryInfo;
  effective?: RunEffectiveSettings;
  remoteControl?: AgentSessionRemoteControlStatus;
}) {
  const effectiveEntries = effectiveRows(effective);
  const hasMemory = Boolean(
    hindsightMemory?.bank ||
    hindsightBank ||
    hindsightMemory?.lastSuccessfulSave ||
    hindsightMemory?.waitingItems != null ||
    hindsightMemory?.lastError
  );
  const grantsEnv = Array.isArray(spec?.grantsEnv)
    ? spec.grantsEnv
    : spec?.grantsEnv
      ? Object.entries(spec.grantsEnv as Record<string, string>).map(([k, v]) => `${k}=${v}`)
      : [];
  const claudeArgs = Array.isArray(spec?.claudeArgs) ? spec.claudeArgs.join(' ') : spec?.claudeArgs;
  return (
    <div className="space-y-6">
      <div>
        <h4 className="text-xs font-display font-semibold text-stone-500 mb-2">Session Settings</h4>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <SpecRow label="Name" value={session.name} />
          <SpecRow label="Agent" value={session.agentName} />
          <SpecRow label="Engine" value={session.engine ? <EngineLabel engine={session.engine} /> : undefined} />
          <SpecRow label="Project" value={session.project} />
          <SpecRow label="Model" value={session.rawSpec?.model} />
          <SpecRow label="Uptime" value={session.uptimeSecs != null ? formatSeconds(session.uptimeSecs) : undefined} />
          <SpecRow label="ID" value={session.id} />
          <SpecRow
            label="Context"
            value={session.repository ?? (spec?.repoURL ? `${spec.repoURL}${spec.repoRef ? ` @ ${spec.repoRef}` : ''}` : undefined)}
          />
          <SpecRow label="Branch" value={session.branch} />
          <SpecRow label="Base Branch" value={session.baseBranch} />
          <SpecRow label="Folder" value={session.workDir} />
          <SpecRow label="Command-Line Arguments" value={claudeArgs || undefined} />
          <SpecRow label="Instructions" value={spec?.instructionsName ? `${spec.instructionsName}${spec.instructionsKey ? `:${spec.instructionsKey}` : ''}` : undefined} />
          <SpecRow label="Sandbox" value={spec?.sandbox !== undefined ? (spec.sandbox ? 'enabled' : 'disabled') : undefined} />
          <SpecRow label="Remote Control" value={sessionRemoteControlVisible(remoteControl) && remoteControl ? <RemoteControlBadge rc={remoteControl} /> : undefined} />
          <SpecRow label="Read-Only Paths" value={spec?.grantsROPaths?.length ? spec.grantsROPaths.join(', ') : undefined} />
          <SpecRow label="Read-Write Paths" value={spec?.grantsRWPaths?.length ? spec.grantsRWPaths.join(', ') : undefined} />
          <SpecRow label="Environment" value={grantsEnv.length ? grantsEnv.join(', ') : undefined} />
          <SpecRow label="Readiness Interval" value={spec?.readinessPollSecs != null ? `${spec.readinessPollSecs}s` : undefined} />
          <SpecRow label="Output Timeout" value={spec?.hangTimeoutSecs != null ? `${spec.hangTimeoutSecs}s` : undefined} />
          <SpecRow label="Termination Grace Period" value={spec?.killGraceSecs != null ? `${spec.killGraceSecs}s` : undefined} />
          <SpecRow label="Crash Limit" value={spec?.maxCrashes} />
          <SpecRow label="Crash Window" value={spec?.crashWindowSecs != null ? `${spec.crashWindowSecs}s` : undefined} />
          <SpecRow label="Failure Cooldown" value={spec?.failedCooldownSecs != null ? `${spec.failedCooldownSecs}s` : undefined} />
          <SpecRow label="Suspended" value={spec?.suspended ? 'yes' : undefined} />
        </div>
        {!spec && <p className="text-xs text-stone-400">No details available.</p>}
      </div>

      {effectiveEntries.length > 0 && (
        <div>
          <h4 className="text-xs font-display font-semibold text-stone-500 mb-2">Effective Settings</h4>
          <div className="overflow-x-auto rounded-lg border border-stone-200 bg-white">
            <table className="w-full text-sm">
              <thead>
                <tr className="bg-stone-50 text-left">
                  <th scope="col" className="px-4 py-2.5 text-xs font-display font-semibold text-stone-500">Name</th>
                  <th scope="col" className="px-4 py-2.5 text-xs font-display font-semibold text-stone-500">Type</th>
                  <th scope="col" className="px-4 py-2.5 text-xs font-display font-semibold text-stone-500">Source</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-stone-100">
                {effectiveEntries.map((row, i) => (
                  <tr key={`${row.type}-${row.name}-${i}`}>
                    <td className="px-4 py-2 font-mono text-xs text-stone-800">{row.name}</td>
                    <td className="px-4 py-2 text-stone-700">{row.type}</td>
                    <td className="px-4 py-2 text-stone-700">{row.source}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {hasMemory && (
        <div>
          <h4 className="text-xs font-display font-semibold text-stone-500 tracking-wider mb-2">Memory</h4>
          <dl className="grid grid-cols-1 sm:grid-cols-2 gap-4 bg-stone-50 p-3 rounded-lg border border-stone-100">
            <HindsightMemoryRows
              bank={hindsightBank}
              memory={hindsightMemory}
            />
          </dl>
        </div>
      )}

      <div>
        <h4 className="text-xs font-display font-semibold text-stone-500 mb-2">Configuration</h4>
        <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
          <dt className="text-[11px] text-stone-400">Configuration Fingerprint</dt>
          <SpecValue value={configHash || 'Pending restart'} />
        </div>
      </div>

      <div>
        <h4 className="text-xs font-display font-semibold text-stone-500 mb-2">Status</h4>
        {conditions && conditions.length > 0 ? (
          <div className="space-y-2">
            {conditions.map((c) => (
              <div key={c.type} className="flex flex-wrap items-baseline gap-x-3 gap-y-1 bg-stone-50 p-3 rounded-lg border border-stone-100">
                <span className={`px-1.5 py-0.5 rounded text-[10px] font-semibold font-mono ${c.status === 'True' ? 'bg-emerald-100 text-emerald-700' : 'bg-rose-100 text-rose-700'}`}>
                  {formatStatus(c.status)}
                </span>
                <span className="text-xs font-medium text-stone-800">{formatConditionType(c.type)}</span>
                {c.reason && <span className="text-[11px] text-stone-500">{formatReason(c.reason)}</span>}
                {c.message && <span className="text-[11px] text-stone-400 w-full sm:w-auto whitespace-pre-line break-words">{formatConditionMessage(c.message)}</span>}
              </div>
            ))}
          </div>
        ) : (
          <p className="text-xs text-stone-400">No status available.</p>
        )}
      </div>
    </div>
  );
}

interface SessionDrawerProps {
  namespace: string;
  agentName?: string;
  /** When set, shows sessions across all named agents from a single namespace list call. */
  agentNames?: string[];
  /** Show an Agent link next to each session row (for team/multi-agent views). */
  showAgentColumn?: boolean;
  /** Optional custom empty-state message. */
  emptyMessage?: string;
  /** Session to expand on first render (e.g. arriving from an old link). */
  initialOpenSession?: string | null;
  /** Incrementing counter: when it changes to a non-zero value the create form opens. */
  createSignal?: number;
  /** The tab of an agent, with the create form (default); false: a plain list. */
  showHeader?: boolean;
}

export default function SessionDrawer({
  namespace,
  agentName = '',
  agentNames,
  showAgentColumn = false,
  emptyMessage = 'No sessions on this agent.',
  initialOpenSession = null,
  createSignal = 0,
  showHeader = true,
}: SessionDrawerProps) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const isMultiAgent = agentNames !== undefined;
  const scopeKey = isMultiAgent ? `team:${[...agentNames].sort().join(',')}` : agentName;
  const queryKey = ['agentsessions', namespace, 'by-agent', scopeKey] as const;

  const [openSession, setOpenSession] = useState<string | null>(initialOpenSession);
  const [view, setView] = useState<View>('terminal');
  const [creating, setCreating] = useState(false);
  const [messageText, setMessageText] = useState('');
  const [deleteTarget, setDeleteTarget] = useState<AgentSession | null>(null);
  const [interruptTarget, setInterruptTarget] = useState<{ session: AgentSession; action: 'stop' | 'restart' } | null>(null);
  const [shareTarget, setShareTarget] = useState<AgentSession | null>(null);

  const { data: sessionsData, isLoading, error } = useListAll<AgentSession>(
    queryKey,
    (offset) =>
      api.listAgentSessions(namespace, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
        items: res.sessions,
        total: res.total,
      })),
    {
      enabled: !!namespace && (isMultiAgent ? agentNames.length > 0 : !!agentName),
      refetchInterval: 3000,
    },
  );

  const sessions: AgentSession[] = useMemo(() => {
    const allowed = isMultiAgent ? new Set(agentNames) : null;
    const filtered = (sessionsData ?? []).filter((s) =>
      allowed ? allowed.has(s.agentName) : s.agentName === agentName,
    );
    return filtered.sort((a, b) => {
      const ta = a.createdAt ? new Date(a.createdAt).getTime() : 0;
      const tb = b.createdAt ? new Date(b.createdAt).getTime() : 0;
      return tb - ta || a.name.localeCompare(b.name);
    });
  }, [sessionsData, agentName, agentNames, isMultiAgent]);

  const open = openSession ? sessions.find((s) => s.name === openSession) ?? null : null;

  // Reset the sub-view and message buffer whenever a different session opens.
  useEffect(() => {
    setView('terminal');
    setMessageText('');
  }, [openSession]);

  // Honor the "new session" request coming from the page header.
  useEffect(() => {
    if (createSignal > 0) setCreating(true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [createSignal]);

  const startMutation = useMutation({
    mutationKey: ['agent-session-start', namespace],
    mutationFn: (name: string) => api.startAgentSession(namespace, name),
    onSuccess: () => { addToast('Session started', 'success'); },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });
  const stopMutation = useMutation({
    mutationKey: ['agent-session-stop', namespace],
    mutationFn: (name: string) => api.stopAgentSession(namespace, name),
    onSuccess: () => { addToast('Session stopped', 'info'); },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });
  const restartMutation = useMutation({
    mutationKey: ['agent-session-restart', namespace],
    mutationFn: (name: string) => api.restartAgentSession(namespace, name),
    onSuccess: (res) => {
      const restarting = res?.phase === 'Restarting';
      addToast(restarting ? 'Session restart started' : 'Session restarted', restarting ? 'info' : 'success');
      queryClient.invalidateQueries({ queryKey });
    },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });
  const startPending = usePendingRows(['agent-session-start', namespace], (name: string) => name);
  const stopPending = usePendingRows(['agent-session-stop', namespace], (name: string) => name);
  const restartPending = usePendingRows(['agent-session-restart', namespace], (name: string) => name);
  const messageMutation = useMutation({
    mutationFn: (text: string) => api.messageAgentSession(namespace, openSession!, text),
    onSuccess: () => { addToast('Message delivered to session', 'success'); setMessageText(''); },
    onError: (err: Error) => addToast(`Message rejected: ${err.message}`, 'error'),
  });
  const deleteMutation = useMutation({
    mutationFn: (name: string) => api.deleteAgentSession(namespace, name),
    onSuccess: (_d, name) => {
      addToast(`Session "${deleteTarget?.displayName || name}" deleted`, 'success');
      setOpenSession((cur) => (cur === name ? null : cur));
      setDeleteTarget(null);
      queryClient.invalidateQueries({ queryKey });
    },
    onError: (err: Error) => {
      addToast(`Failed: ${err.message}`, 'error');
      setDeleteTarget(null);
    },
  });

  const toggle = (name: string) => {
    // Opening another session closes the current one (disconnecting its terminal).
    setOpenSession((cur) => (cur === name ? null : name));
  };

  if (isLoading && sessions.length === 0) {
    return (
      <div className="px-6 py-5">
        <div className="space-y-3">
          {[0, 1].map((i) => (
            <div key={i} className="h-12 bg-stone-100 rounded-lg animate-pulse" />
          ))}
        </div>
      </div>
    );
  }

  return (
    <div className={showHeader ? 'px-6 py-5 space-y-3' : 'p-4 space-y-3'} data-testid={showHeader ? 'session-drawer' : 'agent-sessions-list'}>
      {showHeader && creating && (
        <div className="bg-stone-50/70 rounded-xl border border-stone-200 p-4">
          <SessionForm
            mode="create"
            compact
            agent={agentName}
            namespace={namespace}
            existingNames={sessions.map((s) => s.name)}
            onSuccess={() => setCreating(false)}
            onCancel={() => setCreating(false)}
          />
        </div>
      )}

      {error ? (
        <div className="bg-red-50 border border-red-200 rounded-lg p-4">
          <p className="text-red-700 text-sm">Could not load sessions: {(error as Error).message}</p>
        </div>
      ) : sessions.length === 0 ? (
        <div className="border border-dashed border-stone-200 rounded-lg p-6 text-center">
          <p className="text-sm text-stone-500">{emptyMessage}</p>
          <p className="text-xs text-stone-400 mt-1">Create a session to open an interactive terminal.</p>
        </div>
      ) : (
        <div className={showHeader ? 'space-y-2' : 'divide-y divide-stone-100'}>
          {sessions.map((s) => {
            const isOpen = openSession === s.name;
            const bodyId = `session-body-${s.name}`;
            return (
              <div
                key={s.name}
                className={
                  showHeader
                    ? `rounded-lg border overflow-hidden transition-colors ${
                        isOpen ? 'border-primary-300' : 'border-stone-200'
                      }`
                    : 'overflow-hidden transition-colors'
                }
              >
                <div className={`flex flex-col sm:flex-row sm:items-center gap-1.5 sm:gap-3 px-4 py-2.5 ${isOpen ? 'bg-primary-50/40' : 'bg-white hover:bg-stone-50/60'}`}>
                  <button
                    type="button"
                    onClick={() => toggle(s.name)}
                    aria-expanded={isOpen}
                    aria-controls={bodyId}
                    aria-label={`${phaseLabel(s.phase)} session ${s.name}`}
                    className="flex flex-wrap sm:flex-nowrap items-center gap-2 sm:gap-3 flex-1 min-w-0 min-h-10 sm:min-h-0 text-left rounded focus:outline-none focus:ring-2 focus:ring-primary-500"
                  >
                    <svg
                      className={`w-3.5 h-3.5 shrink-0 text-stone-400 transition-transform ${isOpen ? 'rotate-90' : ''}`}
                      viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"
                    >
                      <path d="M9 5l7 7-7 7" />
                    </svg>
                    <span className="shrink-0 inline-flex items-center gap-1.5">
                      <StatusBadge phase={phaseLabel(s.phase)} />
                      {s.lastHealthResult === 'not-logged-in' && (
                        <span
                          className="inline-flex items-center px-1.5 py-0.5 rounded text-[11px] font-medium bg-amber-100 text-amber-800"
                          title="Sign in on the Auth tab of the Agent"
                        >
                          Signed out
                        </span>
                      )}
                    </span>
                    <span className="min-w-0 text-sm text-stone-800 font-medium [overflow-wrap:anywhere] sm:truncate">
                      <DisplayName name={s.name} displayName={s.displayName} className="inline" />
                    </span>
                    {showAgentColumn && s.agentName && (
                      <Link
                        to={`/agents/${namespace}/${s.agentName}`}
                        onClick={(e) => e.stopPropagation()}
                        className="text-xs font-medium text-primary-600 hover:text-primary-700 hover:underline shrink-0"
                      >
                        {s.agentName}
                      </Link>
                    )}
                  </button>

                  <div className="flex items-center sm:gap-1 min-w-0 sm:shrink-0 max-sm:-mx-2.5 max-sm:justify-between max-sm:[&>*]:min-w-0 max-sm:[&>*]:shrink">
                    {s.phase === 'Running' ? (
                      <ActionIconButton
                        label={`Stop session ${s.name}`}
                        onClick={() => setInterruptTarget({ session: s, action: 'stop' })}
                        disabled={stopPending(s.name)}
                      >
                        <StopIcon />
                      </ActionIconButton>
                    ) : (
                      <ActionIconButton
                        label={`Start session ${s.name}`}
                        onClick={() => startMutation.mutate(s.name)}
                        disabled={startPending(s.name)}
                      >
                        <PlayIcon />
                      </ActionIconButton>
                    )}
                    {sessionRemoteControlVisible(s.remoteControl) && s.remoteControl && (
                      <RemoteControlLink rc={s.remoteControl} label={s.displayName || s.name} />
                    )}
                    <ShareIconButton label={`Share Link ${s.name}`} onClick={() => setShareTarget(s)} />
                    <ActionIconButton
                      label={`Restart session ${s.name}`}
                      onClick={() => setInterruptTarget({ session: s, action: 'restart' })}
                      disabled={restartPending(s.name)}
                    >
                      <RestartIcon />
                    </ActionIconButton>
                    <RawButton
                      queryKey={['agentsession', namespace, s.name]}
                      loadYaml={() =>
                        resourceToYaml({
                          apiVersion: 'kubeadp.io/v1alpha1',
                          kind: 'AgentSession',
                          metadata: {
                            name: s.name,
                            namespace: s.namespace || namespace,
                          },
                          spec: s.spec,
                          status: {
                            phase: s.phase,
                            ...(s.engine ? { engine: s.engine } : {}),
                            ...(s.configHash ? { configHash: s.configHash } : {}),
                            ...(s.conditions ? { conditions: s.conditions } : {}),
                          },
                        })
                      }
                      resource="AgentSession"
                      subtitle={`${namespace}/${s.name}`}
                      listenHash={false}
                    />
                    <EditIconButton to={`/sessions/${s.namespace || namespace}/${s.name}/edit`} label={`Edit session ${s.name}`} />
                    <DeleteIconButton label={`Delete session ${s.name}`} onClick={() => setDeleteTarget(s)} /> </div> </div> {isOpen && ( <div id={bodyId} className="px-3 sm:px-4 py-4 bg-white space-y-3"> {s.lastHealthResult === 'not-logged-in' && ( <div role="alert" className="rounded border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-900"> This session is signed out. Sign in on the Auth tab of the Agent. </div> )} <div className="flex gap-1 overflow-x-auto border-b border-stone-100 -mx-3 sm:-mx-4 px-3 sm:px-4"> {VIEWS.map((v) => ( <button key={v.id} type="button" onClick={() => setView(v.id)} className={`px-3 py-2 text-xs font-medium border-b-2 whitespace-nowrap transition-colors ${ view === v.id ? 'border-primary-600 text-primary-700' : 'border-transparent text-stone-500 hover:text-stone-800' }`} > {v.label} </button> ))} </div> {view === 'terminal' && ( <SessionTerminal namespace={s.namespace} sessionName={s.name}
                        title={s.displayName} exists phase={s.phase} onViewLog={() => setView('log')} />
                    )}

                    {view === 'log' && <SessionLog namespace={s.namespace || namespace} name={s.name} />}

                    {view === 'message' && (
                      <div>
                        <h4 className="text-xs font-display font-semibold text-stone-500 mb-2">
                          Send a message
                        </h4>
                        <div className="flex flex-wrap sm:flex-nowrap gap-2">
                          <input
                            type="text"
                            placeholder="Message"
                            value={messageText}
                            onChange={(e) => setMessageText(e.target.value)}
                            onKeyDown={(e) => {
                              if (e.key === 'Enter' && messageText.trim()) messageMutation.mutate(messageText);
                            }}
                            className="flex-1 min-w-0 px-3 py-2 text-sm border border-stone-200 rounded-lg font-mono focus:border-primary-500 bg-white"
                          />
                          <button
                            type="button"
                            onClick={() => messageMutation.mutate(messageText)}
                            disabled={!messageText.trim() || messageMutation.isPending}
                            className="px-4 py-2 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-50"
                          >
                            Send
                          </button>
                        </div>
                      </div>
                    )}

                    {view === 'files' && (
                      <FilesViewer
                        kind="agentsessions"
                        namespace={s.namespace}
                        name={s.name}
                        project={s.project}
                        worktree={s.workDir}
                      />
                    )}

                    {view === 'config' && (
                      <SessionConfigView
                        session={s}
                        spec={s.spec}
                        configHash={s.configHash}
                        conditions={s.conditions}
                        hindsightBank={s.hindsightBank}
                        hindsightMemory={s.hindsightMemory}
                        effective={s.effective}
                        remoteControl={s.remoteControl}
                      />
                    )}

                    {view === 'access' && (
                      <AccessTab
                        ownerKind="agentsessions"
                        namespace={s.namespace}
                        name={s.name}
                        access={s.access}
                        accessStatus={s.accessStatus}
                        generation={s.generation}
                      />
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      <SessionShareDialog
        namespace={namespace}
        sessionName={shareTarget?.name ?? ''}
        open={!!shareTarget}
        onClose={() => setShareTarget(null)}
      />

      <ConfirmDialog
        open={!!interruptTarget}
        title={interruptTarget?.action === 'restart' ? 'Restart Session' : 'Stop Session'}
        message={
          <>
            Are you sure you want to {interruptTarget?.action} session{' '}
            <DisplayName name={interruptTarget?.session.name ?? ''} displayName={interruptTarget?.session.displayName} />
            ? The current turn is interrupted. The conversation and the files are retained.
          </>
        }
        confirmLabel={interruptTarget?.action === 'restart' ? 'Restart' : 'Stop'}
        variant="warning"
        onConfirm={() => {
          if (!interruptTarget) return;
          (interruptTarget.action === 'restart' ? restartMutation : stopMutation).mutate(interruptTarget.session.name);
          setInterruptTarget(null);
        }}
        onCancel={() => setInterruptTarget(null)}
      />

      <ConfirmDialog
        open={!!deleteTarget}
        title="Delete Session"
        message={
          <>
            Are you sure you want to delete session{' '}
            <DisplayName name={deleteTarget?.name ?? ''} displayName={deleteTarget?.displayName} />
            ? The repository of the session is deleted. Commits that were not pushed are lost.
          </>
        }
        confirmLabel="Delete"
        variant="danger"
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.name);
        }}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
