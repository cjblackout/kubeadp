import React, { useState, useEffect, useMemo } from 'react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api, { AgentSession, AgentSessionSpec, engineDisplayName } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import SessionTerminal from './SessionTerminal';
import ConfirmDialog from './ConfirmDialog';
import Checkbox from './Checkbox';
import CollapsibleSection from './CollapsibleSection';
import RawButton from './RawButton';
import { resourceToYaml } from '../lib/yaml';
import { formatConditionType, formatReason, formatStatus, formatConditionMessage } from '../lib/conditions';
import { sessionPhaseBadgeClasses } from '../utils/jobStatus';

type View = 'terminal' | 'log' | 'message' | 'config';

const VIEWS: Array<{ id: View; label: string }> = [
  { id: 'terminal', label: 'Terminal' },
  { id: 'log', label: 'Log' },
  { id: 'config', label: 'Config' },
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

function SessionConfigView({ spec, configHash, conditions }: {
  spec?: AgentSessionSpec;
  configHash?: string;
  conditions?: Array<{ type: string; status: string; reason?: string; message?: string }>;
}) {
  const grantsEnv = Array.isArray(spec?.grantsEnv)
    ? spec.grantsEnv
    : spec?.grantsEnv
      ? Object.entries(spec.grantsEnv as Record<string, string>).map(([k, v]) => `${k}=${v}`)
      : [];
  const claudeArgs = Array.isArray(spec?.claudeArgs) ? spec.claudeArgs.join(' ') : spec?.claudeArgs;
  return (
    <div className="space-y-6">
      <div>
        <h4 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Session Settings</h4>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
            <dt className="text-[11px] text-stone-400">Agent</dt>
            <SpecValue value={spec?.agentRef ?? '-'} />
          </div>
          <SpecRow label="Repo" value={spec?.repoURL ? `${spec.repoURL}${spec.repoRef ? ` @ ${spec.repoRef}` : ''}` : undefined} />
          <SpecRow label="Engine Arguments" value={claudeArgs || undefined} />
          <SpecRow label="Instructions" value={spec?.instructionsName ? `${spec.instructionsName}${spec.instructionsKey ? `:${spec.instructionsKey}` : ''}` : undefined} />
          <SpecRow label="Sandbox" value={spec?.sandbox !== undefined ? (spec.sandbox ? 'enabled' : 'disabled') : undefined} />
          <SpecRow label="Service Account" value={spec?.grantsServiceAccount ? 'enabled' : undefined} />
          <SpecRow label="Read-Only Paths" value={spec?.grantsROPaths?.length ? spec.grantsROPaths.join(', ') : undefined} />
          <SpecRow label="Read-Write Paths" value={spec?.grantsRWPaths?.length ? spec.grantsRWPaths.join(', ') : undefined} />
          <SpecRow label="Environment" value={grantsEnv.length ? grantsEnv.join(', ') : undefined} />
          <SpecRow label="Readiness Poll" value={spec?.readinessPollSecs != null ? `${spec.readinessPollSecs}s` : undefined} />
          <SpecRow label="Hang Timeout" value={spec?.hangTimeoutSecs != null ? `${spec.hangTimeoutSecs}s` : undefined} />
          <SpecRow label="Stop Grace" value={spec?.killGraceSecs != null ? `${spec.killGraceSecs}s` : undefined} />
          <SpecRow label="Max Restarts" value={spec?.maxCrashes} />
          <SpecRow label="Restart Window" value={spec?.crashWindowSecs != null ? `${spec.crashWindowSecs}s` : undefined} />
          <SpecRow label="Failure Cooldown" value={spec?.failedCooldownSecs != null ? `${spec.failedCooldownSecs}s` : undefined} />
          <SpecRow label="Suspended" value={spec?.suspended ? 'yes' : undefined} />
        </div>
        {!spec && <p className="text-xs text-stone-400">No details reported yet.</p>}
      </div>

      <div>
        <h4 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Configuration</h4>
        <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
          <dt className="text-[11px] text-stone-400">Configuration Fingerprint</dt>
          <SpecValue value={configHash || 'pending-restart'} />
        </div>
      </div>

      <div>
        <h4 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Status</h4>
        {conditions && conditions.length > 0 ? (
          <div className="space-y-2">
            {conditions.map((c) => (
              <div key={c.type} className="flex flex-wrap items-baseline gap-x-3 gap-y-1 bg-stone-50 p-3 rounded-lg border border-stone-100">
                <span className={`px-1.5 py-0.5 rounded text-[10px] font-semibold font-mono ${c.status === 'True' ? 'bg-emerald-100 text-emerald-700' : 'bg-rose-100 text-rose-700'}`}>
                  {formatStatus(c.status)}
                </span>
                <span className="text-xs font-medium text-stone-800">{formatConditionType(c.type)}</span>
                {c.reason && <span className="text-[11px] text-stone-500">{formatReason(c.reason)}</span>}
                {c.message && <span className="text-[11px] text-stone-400 w-full sm:w-auto">{formatConditionMessage(c.message)}</span>}
              </div>
            ))}
          </div>
        ) : (
          <p className="text-xs text-stone-400">No status reported.</p>
        )}
      </div>
    </div>
  );
}

function SessionCreateForm({
  namespace,
  agentName,
  agentEngine,
  isOrchestrator,
  existingNames,
  onDone,
  onCancel,
}: {
  namespace: string;
  agentName: string;
  agentEngine?: string;
  isOrchestrator: boolean;
  existingNames: string[];
  onDone: () => void;
  onCancel: () => void;
}) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();
  const [name, setName] = useState('');
  const [sandbox, setSandbox] = useState(true);
  const [repoURL, setRepoURL] = useState('');
  const [repoRef, setRepoRef] = useState('');
  const [instructionsName, setInstructionsName] = useState('');
  const [instructionsKey, setInstructionsKey] = useState('');
  const [showValidation, setShowValidation] = useState(false);

  const isDuplicateName = !!name && existingNames.includes(name);
  const missingFields: string[] = [];
  if (!name.trim()) {
    missingFields.push('Session Name');
  } else if (isDuplicateName) {
    missingFields.push('Unique Session Name');
  }
  const isValid = missingFields.length === 0 && isOrchestrator;

  const createMutation = useMutation({
    mutationFn: () =>
      api.createAgentSession(namespace, {
        name,
        agentName,
        sandbox,
        ...(repoURL.trim() ? { repoURL: repoURL.trim() } : {}),
        ...(repoRef.trim() ? { repoRef: repoRef.trim() } : {}),
        ...(instructionsName.trim() ? { instructionsName: instructionsName.trim() } : {}),
        ...(instructionsKey.trim() ? { instructionsKey: instructionsKey.trim() } : {}),
      }),
    onSuccess: (session) => {
      addToast(`Session "${session.name}" created`, 'success');
      queryClient.invalidateQueries({ queryKey: ['agentsessions', namespace, 'by-agent', agentName] });
      onDone();
    },
    onError: (err: Error) => addToast(`Failed to create session: ${err.message}`, 'error'),
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!isValid) {
      setShowValidation(true);
      return;
    }
    createMutation.mutate();
  };

  if (!isOrchestrator) {
    return (
      <div className="bg-stone-50 rounded-lg border border-stone-200 p-4 space-y-3">
        <p className="text-xs text-stone-600">
          Sessions are only supported on orchestrator agents.
        </p>
        <div className="flex justify-end">
          <button
            type="button"
            onClick={onCancel}
            className="px-3 py-1.5 text-xs font-medium text-stone-600 bg-stone-100 hover:bg-stone-200 rounded-lg"
          >
            Close
          </button>
        </div>
      </div>
    );
  }

  return (
    <form
      onSubmit={handleSubmit}
      noValidate
      className="bg-stone-50 rounded-lg border border-stone-200 p-4 space-y-4"
    >
      <div className="flex items-center justify-between">
        <h4 className="text-sm font-medium text-stone-800">New session</h4>
        {agentEngine && (
          <span className="text-xs text-stone-500">
            Engine: <span className="font-medium text-stone-700">{engineDisplayName(agentEngine)}</span>
          </span>
        )}
      </div>

      <CollapsibleSection
        title="Session"
        description="Name, engine, and isolation settings"
        defaultOpen={true}
      >
        <div>
          <label htmlFor="new-session-name" className="block text-xs font-semibold uppercase text-stone-500 mb-1">
            Session Name <span className="text-red-500">*</span>
          </label>
          <input
            id="new-session-name"
            type="text"
            autoFocus
            value={name}
            onChange={(e) => setName(e.target.value.toLowerCase().replace(/[^a-z0-9\-]/g, ''))}
            placeholder="e.g. dev-session-1"
            className={`w-full px-3 py-2 border rounded-lg text-sm font-mono bg-white ${
              (showValidation && !name.trim()) || isDuplicateName
                ? 'border-red-500'
                : 'border-stone-200'
            }`}
          />
          {showValidation && !name.trim() && (
            <p className="mt-1 text-xs text-red-600">Session name is required.</p>
          )}
          {isDuplicateName && (
            <p className="mt-1 text-xs text-red-600">A session with this name already exists on this agent.</p>
          )}
          <p className="mt-1 text-xs text-stone-400">
            Lowercase letters, numbers, and hyphens; unique within this agent.
          </p>
        </div>

        <Checkbox
          id="new-session-sandbox"
          checked={sandbox}
          onChange={setSandbox}
          label="Run in an isolated environment"
        />
      </CollapsibleSection>

      <CollapsibleSection
        title="Repository & Instructions"
        description="Optional repository checkout and instructions override"
        defaultOpen={false}
      >
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label htmlFor="new-session-repo-url" className="block text-xs font-semibold uppercase text-stone-500 mb-1">
              Repository URL
            </label>
            <input
              id="new-session-repo-url"
              type="text"
              value={repoURL}
              onChange={(e) => setRepoURL(e.target.value)}
              placeholder="https://github.com/org/repo.git"
              className="w-full px-3 py-2 border border-stone-200 rounded-lg text-sm font-mono bg-white"
            />
          </div>
          <div>
            <label htmlFor="new-session-repo-ref" className="block text-xs font-semibold uppercase text-stone-500 mb-1">
              Branch / Ref
            </label>
            <input
              id="new-session-repo-ref"
              type="text"
              value={repoRef}
              onChange={(e) => setRepoRef(e.target.value)}
              placeholder="main"
              className="w-full px-3 py-2 border border-stone-200 rounded-lg text-sm font-mono bg-white"
            />
          </div>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div>
            <label htmlFor="new-session-instructions-name" className="block text-xs font-semibold uppercase text-stone-500 mb-1">
              Instructions ConfigMap
            </label>
            <input
              id="new-session-instructions-name"
              type="text"
              value={instructionsName}
              onChange={(e) => setInstructionsName(e.target.value)}
              placeholder="Optional ConfigMap name"
              className="w-full px-3 py-2 border border-stone-200 rounded-lg text-sm font-mono bg-white"
            />
          </div>
          <div>
            <label htmlFor="new-session-instructions-key" className="block text-xs font-semibold uppercase text-stone-500 mb-1">
              Instructions Key
            </label>
            <input
              id="new-session-instructions-key"
              type="text"
              value={instructionsKey}
              onChange={(e) => setInstructionsKey(e.target.value)}
              placeholder="e.g. session.md"
              className="w-full px-3 py-2 border border-stone-200 rounded-lg text-sm font-mono bg-white"
            />
          </div>
        </div>
      </CollapsibleSection>

      <div className="flex justify-end items-center gap-2 pt-1">
        {!isValid && showValidation && (
          <span className="text-xs text-red-600 mr-auto">
            Missing: {missingFields.join(', ')}
          </span>
        )}
        <button
          type="button"
          onClick={onCancel}
          className="px-3 py-1.5 text-xs font-medium text-stone-600 bg-stone-100 hover:bg-stone-200 rounded-lg"
        >
          Cancel
        </button>
        <button
          type="submit"
          disabled={createMutation.isPending}
          className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-50"
        >
          {createMutation.isPending ? 'Creating…' : 'Create Session'}
        </button>
      </div>
    </form>
  );
}

interface SessionDrawerProps {
  namespace: string;
  agentName: string;
  /** Session to expand on first render (e.g. arriving from an old link). */
  initialOpenSession?: string | null;
  /** Incrementing counter: when it changes to a non-zero value the create form opens. */
  createSignal?: number;
  /** Whether to render the top "Sessions" header + "New session" button (default true). */
  showHeader?: boolean;
}

export default function SessionDrawer({
  namespace,
  agentName,
  initialOpenSession = null,
  createSignal = 0,
  showHeader = true,
}: SessionDrawerProps) {
  const { addToast } = useToast();
  const queryClient = useQueryClient();

  const [openSession, setOpenSession] = useState<string | null>(initialOpenSession);
  const [view, setView] = useState<View>('terminal');
  const [creating, setCreating] = useState(false);
  const [messageText, setMessageText] = useState('');
  const [deleteTarget, setDeleteTarget] = useState<AgentSession | null>(null);

  const { data: agentData } = useQuery({
    queryKey: ['agent', namespace, agentName],
    queryFn: () => api.getAgent(namespace, agentName),
    enabled: !!namespace && !!agentName,
  });

  const isOrchestrator = agentData ? agentData.role === 'orchestrator' : true;

  const { data, isLoading, error } = useQuery({
    queryKey: ['agentsessions', namespace, 'by-agent', agentName],
    queryFn: () => api.listAgentSessions(namespace, { limit: 200 }),
    enabled: !!namespace && !!agentName,
    refetchInterval: 3000,
  });

  const sessions: AgentSession[] = useMemo(
    () => (data?.sessions ?? []).filter((s) => s.agentName === agentName),
    [data, agentName]
  );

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

  const logQuery = useQuery({
    queryKey: ['agentsession-log', namespace, openSession],
    queryFn: () => api.getAgentSessionLog(namespace, openSession!, 200),
    enabled: !!openSession && view === 'log',
    refetchInterval: view === 'log' && openSession ? 3000 : false,
  });

  const startMutation = useMutation({
    mutationFn: (name: string) => api.startAgentSession(namespace, name),
    onSuccess: () => { addToast('Session started', 'success'); },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });
  const stopMutation = useMutation({
    mutationFn: (name: string) => api.stopAgentSession(namespace, name),
    onSuccess: () => { addToast('Session stopped', 'info'); },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });
  const restartMutation = useMutation({
    mutationFn: (name: string) => api.restartAgentSession(namespace, name),
    onSuccess: () => { addToast('Session restarted', 'success'); },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });
  const messageMutation = useMutation({
    mutationFn: (text: string) => api.messageAgentSession(namespace, openSession!, text),
    onSuccess: () => { addToast('Message delivered to session', 'success'); setMessageText(''); logQuery.refetch(); },
    onError: (err: Error) => addToast(`Message rejected: ${err.message}`, 'error'),
  });
  const deleteMutation = useMutation({
    mutationFn: (name: string) => api.deleteAgentSession(namespace, name),
    onSuccess: (_d, name) => {
      addToast(`Session "${name}" deleted`, 'success');
      setOpenSession((cur) => (cur === name ? null : cur));
      setDeleteTarget(null);
      queryClient.invalidateQueries({ queryKey: ['agentsessions', namespace, 'by-agent', agentName] });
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
      {showHeader && (
        <div className="flex items-center justify-between gap-3">
          <h3 className="text-sm font-medium text-stone-800">Sessions</h3>
          <button
            type="button"
            onClick={() => setCreating((c) => !c)}
            aria-expanded={creating}
            className="inline-flex items-center gap-1.5 px-3 py-1.5 text-xs font-medium text-primary-700 bg-primary-50 border border-primary-200 rounded-lg hover:bg-primary-100 transition-colors"
          >
            <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
              <path d="M12 5v14M5 12h14" strokeLinecap="round" />
            </svg>
            New session
          </button>
        </div>
      )}

      {showHeader && creating && (
        <SessionCreateForm
          namespace={namespace}
          agentName={agentName}
          agentEngine={agentData?.engine}
          isOrchestrator={isOrchestrator}
          existingNames={sessions.map((s) => s.name)}
          onDone={() => setCreating(false)}
          onCancel={() => setCreating(false)}
        />
      )}

      {error ? (
        <div className="bg-red-50 border border-red-200 rounded-lg p-4">
          <p className="text-red-700 text-sm">Could not load sessions: {(error as Error).message}</p>
        </div>
      ) : sessions.length === 0 ? (
        <div className="border border-dashed border-stone-200 rounded-lg p-6 text-center">
          <p className="text-sm text-stone-500">No sessions for this agent yet.</p>
          <p className="text-xs text-stone-400 mt-1">Start a session to get a live terminal.</p>
        </div>
      ) : (
        <div className="space-y-2">
          {sessions.map((s) => {
            const isOpen = openSession === s.name;
            const bodyId = `session-body-${s.name}`;
            return (
              <div
                key={s.name}
                className={`rounded-lg border overflow-hidden transition-colors ${
                  isOpen ? 'border-primary-300' : 'border-stone-200'
                }`}
              >
                <div className={`flex items-center gap-2 sm:gap-3 px-3 py-2 ${isOpen ? 'bg-primary-50/50' : 'bg-stone-50'}`}>
                  <button
                    type="button"
                    onClick={() => toggle(s.name)}
                    aria-expanded={isOpen}
                    aria-controls={bodyId}
                    aria-label={`${phaseLabel(s.phase)} session ${s.name}`}
                    className="flex items-center gap-2 sm:gap-3 flex-1 min-w-0 text-left rounded focus:outline-none focus:ring-2 focus:ring-primary-500"
                  >
                    <svg
                      className={`w-3.5 h-3.5 shrink-0 text-stone-400 transition-transform ${isOpen ? 'rotate-90' : ''}`}
                      viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"
                    >
                      <path d="M9 5l7 7-7 7" />
                    </svg>
                    <span className={`shrink-0 text-xs px-2 py-0.5 rounded font-medium ${sessionPhaseBadgeClasses(s.phase)}`}>
                      {phaseLabel(s.phase)}
                    </span>
                    <span className="text-sm text-stone-800 font-mono truncate">{s.name}</span>
                    <span className="hidden sm:inline text-xs text-stone-500 font-mono truncate">
                      {s.engine ? engineDisplayName(s.engine) : 'default engine'}
                    </span>
                    {s.uptimeSecs != null && (
                      <span className="hidden md:inline text-xs text-stone-400 whitespace-nowrap">
                        up {s.uptimeSecs}s
                      </span>
                    )}
                  </button>

                  <div className="flex items-center gap-1 shrink-0">
                    {s.phase === 'Running' ? (
                      <button
                        type="button"
                        onClick={() => stopMutation.mutate(s.name)}
                        disabled={stopMutation.isPending}
                        title="Stop session"
                        aria-label={`Stop session ${s.name}`}
                        className="px-2 py-1 text-xs font-medium text-amber-700 bg-amber-50 border border-amber-200 rounded-lg hover:bg-amber-100 disabled:opacity-50"
                      >
                        Stop
                      </button>
                    ) : (
                      <button
                        type="button"
                        onClick={() => startMutation.mutate(s.name)}
                        disabled={startMutation.isPending}
                        title="Start session"
                        aria-label={`Start session ${s.name}`}
                        className="px-2 py-1 text-xs font-medium text-white bg-emerald-600 rounded-lg hover:bg-emerald-700 disabled:opacity-50"
                      >
                        Start
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => restartMutation.mutate(s.name)}
                      disabled={restartMutation.isPending}
                      title="Restart session"
                      aria-label={`Restart session ${s.name}`}
                      className="p-1.5 text-stone-500 hover:text-stone-700 hover:bg-stone-100 rounded-lg disabled:opacity-50"
                    >
                      <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                        <path d="M23 4v6h-6M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />
                      </svg>
                    </button>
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
                      className="px-2 py-1 text-xs font-medium text-stone-700 dark:text-stone-200 bg-white dark:bg-stone-800 border border-stone-300 dark:border-stone-600 rounded-lg hover:bg-stone-50 dark:hover:bg-stone-700 transition-colors"
                    />
                    <button
                      type="button"
                      onClick={() => setDeleteTarget(s)}
                      title="Delete session"
                      aria-label={`Delete session ${s.name}`}
                      className="p-1.5 text-rose-500 hover:text-rose-700 hover:bg-rose-50 rounded-lg"
                    >
                      <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
                        <path d="M3 6h18M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2m3 0v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6" />
                      </svg>
                    </button>
                  </div>
                </div>

                {isOpen && (
                  <div id={bodyId} className="px-3 sm:px-4 py-4 bg-white space-y-3">
                    <div className="flex gap-1 overflow-x-auto border-b border-stone-100 -mx-3 sm:-mx-4 px-3 sm:px-4">
                      {VIEWS.map((v) => (
                        <button
                          key={v.id}
                          type="button"
                          onClick={() => setView(v.id)}
                          className={`px-3 py-2 text-xs font-medium border-b-2 whitespace-nowrap transition-colors ${
                            view === v.id
                              ? 'border-primary-600 text-primary-700'
                              : 'border-transparent text-stone-500 hover:text-stone-800'
                          }`}
                        >
                          {v.label}
                        </button>
                      ))}
                    </div>

                    {view === 'terminal' && (
                      <SessionTerminal
                        namespace={s.namespace}
                        sessionName={s.name}
                        exists
                        phase={s.phase}
                        controlled={s.controlled}
                        onViewLog={() => setView('log')}
                      />
                    )}

                    {view === 'log' && (
                      <div>
                        <div className="flex items-center justify-between gap-3 mb-2">
                          <h4 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
                            Session Output
                          </h4>
                          <button
                            type="button"
                            onClick={() => logQuery.refetch()}
                            className="text-xs text-stone-500 hover:text-stone-800 underline"
                          >
                            Refresh
                          </button>
                        </div>
                        <pre className="always-dark bg-stone-900 text-stone-200 p-4 rounded-lg font-mono text-xs overflow-x-auto max-h-96 whitespace-pre-wrap leading-relaxed">
                          {logQuery.isLoading ? 'Loading…' : logQuery.data || 'No output captured yet.'}
                        </pre>
                      </div>
                    )}

                    {view === 'message' && (
                      <div>
                        <h4 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">
                          Send a message
                        </h4>
                        <div className="flex flex-wrap sm:flex-nowrap gap-2">
                          <input
                            type="text"
                            placeholder="Type a message to send to the session…"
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

                    {view === 'config' && (
                      <SessionConfigView
                        spec={s.spec}
                        configHash={s.configHash}
                        conditions={s.conditions}
                      />
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      <ConfirmDialog
        open={!!deleteTarget}
        title="Delete Session"
        message={`Are you sure you want to delete session "${deleteTarget?.name}"? This action cannot be undone.`}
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
