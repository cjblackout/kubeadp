import React, { useState } from 'react';
import { useParams, Link, useNavigate } from 'react-router-dom';
import { useQuery, useMutation } from '@tanstack/react-query';
import api from '../api/client';
import type { AgentSessionSpec } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import Breadcrumbs from '../components/Breadcrumbs';
import ConfirmDialog from '../components/ConfirmDialog';
import SessionTerminal from '../components/SessionTerminal';

type CockpitTab = 'terminal' | 'log' | 'message' | 'config';

const TABS: Array<{ id: CockpitTab; label: string }> = [
  { id: 'terminal', label: 'Terminal' },
  { id: 'log', label: 'Log' },
  { id: 'message', label: 'Message' },
  { id: 'config', label: 'Config' },
];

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

function SessionConfigTab({ spec, configHash, conditions }: {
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
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Rendered Spec</h3>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
            <dt className="text-[11px] text-stone-400">Agent</dt>
            <SpecValue value={spec?.agentRef ?? '-'} />
          </div>
          <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
            <dt className="text-[11px] text-stone-400">Engine</dt>
            <SpecValue value={spec?.engine ?? '-'} />
          </div>
          <SpecRow label="Repo" value={spec?.repoURL ? `${spec.repoURL}${spec.repoRef ? ` @ ${spec.repoRef}` : ''}` : undefined} />
          <SpecRow label="Claude Args" value={claudeArgs || undefined} />
          <SpecRow label="Instructions" value={spec?.instructionsName ? `${spec.instructionsName}${spec.instructionsKey ? `:${spec.instructionsKey}` : ''}` : undefined} />
          <SpecRow label="Sandbox" value={spec?.sandbox !== undefined ? (spec.sandbox ? 'enabled' : 'disabled') : undefined} />
          <SpecRow label="Service Account" value={spec?.grantsServiceAccount ? 'enabled' : undefined} />
          <SpecRow label="Read-Only Paths" value={spec?.grantsROPaths?.length ? spec.grantsROPaths.join(', ') : undefined} />
          <SpecRow label="Read-Write Paths" value={spec?.grantsRWPaths?.length ? spec.grantsRWPaths.join(', ') : undefined} />
          <SpecRow label="Env" value={grantsEnv.length ? grantsEnv.join(', ') : undefined} />
          <SpecRow label="Readiness Poll" value={spec?.readinessPollSecs != null ? `${spec.readinessPollSecs}s` : undefined} />
          <SpecRow label="Hang Timeout" value={spec?.hangTimeoutSecs != null ? `${spec.hangTimeoutSecs}s` : undefined} />
          <SpecRow label="Kill Grace" value={spec?.killGraceSecs != null ? `${spec.killGraceSecs}s` : undefined} />
          <SpecRow label="Max Crashes" value={spec?.maxCrashes} />
          <SpecRow label="Crash Window" value={spec?.crashWindowSecs != null ? `${spec.crashWindowSecs}s` : undefined} />
          <SpecRow label="Failed Cooldown" value={spec?.failedCooldownSecs != null ? `${spec.failedCooldownSecs}s` : undefined} />
          <SpecRow label="Suspended" value={spec?.suspended ? 'yes' : undefined} />
        </div>
        {!spec && <p className="text-xs text-stone-400">No spec details reported by the server.</p>}
      </div>

      <div>
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Config Hash</h3>
        <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
          <dt className="text-[11px] text-stone-400">Config Hash</dt>
          <SpecValue value={configHash || 'pending-restart'} />
        </div>
      </div>

      <div>
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">Conditions</h3>
        {conditions && conditions.length > 0 ? (
          <div className="space-y-2">
            {conditions.map((c) => (
              <div key={c.type} className="flex flex-wrap items-baseline gap-x-3 gap-y-1 bg-stone-50 p-3 rounded-lg border border-stone-100">
                <span className={`px-1.5 py-0.5 rounded text-[10px] font-semibold font-mono ${c.status === 'True' ? 'bg-emerald-100 text-emerald-700' : 'bg-rose-100 text-rose-700'}`}>
                  {c.status}
                </span>
                <span className="text-xs font-mono font-medium text-stone-800">{c.type}</span>
                {c.reason && <span className="text-[11px] text-stone-500">{c.reason}</span>}
                {c.message && <span className="text-[11px] text-stone-400 w-full sm:w-auto">{c.message}</span>}
              </div>
            ))}
          </div>
        ) : (
          <p className="text-xs text-stone-400">No conditions reported.</p>
        )}
      </div>
    </div>
  );
}

function AgentSessionDetailPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();
  const { addToast } = useToast();
  const [inputText, setInputText] = useState('');
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);
  const [tab, setTab] = useState<CockpitTab>('terminal');

  const { data: session, isLoading, error, refetch } = useQuery({
    queryKey: ['agentsession', namespace, name],
    queryFn: () => api.getAgentSession(namespace!, name!),
    refetchInterval: 3000,
    enabled: !!namespace && !!name,
  });

  const { data: logText, refetch: refetchLog } = useQuery({
    queryKey: ['agentsession-log', namespace, name],
    queryFn: () => api.getAgentSessionLog(namespace!, name!, 200),
    refetchInterval: tab === 'log' ? 3000 : false,
    enabled: !!namespace && !!name && tab === 'log',
  });

  const startMutation = useMutation({
    mutationFn: () => api.startAgentSession(namespace!, name!),
    onSuccess: () => { addToast('Session started', 'success'); refetch(); },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });

  const stopMutation = useMutation({
    mutationFn: () => api.stopAgentSession(namespace!, name!),
    onSuccess: () => { addToast('Session stopped', 'info'); refetch(); },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });

  const restartMutation = useMutation({
    mutationFn: () => api.restartAgentSession(namespace!, name!),
    onSuccess: () => { addToast('Session restarted', 'success'); refetch(); },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.deleteAgentSession(namespace!, name!),
    onSuccess: () => {
      addToast('Session deleted', 'success');
      navigate('/sessions');
    },
    onError: (err: Error) => addToast(`Failed: ${err.message}`, 'error'),
  });

  const messageMutation = useMutation({
    mutationFn: (text: string) => api.messageAgentSession(namespace!, name!, text),
    onSuccess: () => {
      addToast('Message delivered to session', 'success');
      setInputText('');
      refetchLog();
    },
    onError: (err: Error) => addToast(`Message rejected: ${err.message}`, 'error'),
  });

  if (isLoading) {
    return <div className="p-8 text-center text-stone-400">Loading session...</div>;
  }

  if (error || !session) {
    return (
      <div className="p-8 text-center space-y-3">
        <p className="text-red-600 font-medium">Error loading session</p>
        <p className="text-xs text-stone-500">
          {error instanceof Error ? error.message : 'Session not found'}
        </p>
        <Link
          to="/sessions"
          className="inline-block px-3 py-1.5 text-xs font-medium text-primary-600 hover:underline"
        >
          Back to Sessions
        </Link>
      </div>
    );
  }

  return (
    <div className="space-y-6 animate-fade-in">
      <Breadcrumbs items={[
        { label: 'Sessions', to: '/sessions' },
        { label: namespace!, isNamespace: true },
        { label: name! },
      ]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        <div className="px-4 sm:px-6 py-4 sm:py-5 border-b border-stone-100 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0">
              <div className="flex items-center gap-3">
                <h2 className="font-display text-xl font-bold text-stone-900">{session.name}</h2>
                <span className={`px-2 py-0.5 rounded text-xs font-semibold uppercase font-mono ${
                  session.phase === 'Running' ? 'bg-emerald-100 text-emerald-700' :
                  session.phase === 'Stopped' ? 'bg-stone-100 text-stone-600' :
                  session.phase === 'Failed' ? 'bg-rose-100 text-rose-700' :
                  'bg-blue-100 text-blue-700'
                }`}>
                  {session.phase}
                </span>
                {session.lastExitReason && (
                  <span className="text-[11px] text-stone-400 font-mono">last exit: {session.lastExitReason}</span>
                )}
              </div>
              <p className="text-xs text-stone-400 mt-0.5 font-mono">
                Agent: <Link to={`/agents/${session.namespace}/${session.agentName}`} className="text-primary-600 hover:underline">{session.agentName}</Link>
              </p>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              {session.phase === 'Running' ? (
                <button
                  onClick={() => stopMutation.mutate()}
                  disabled={stopMutation.isPending}
                  className="px-3 py-1.5 text-xs font-medium text-amber-700 bg-amber-50 border border-amber-200 rounded-lg hover:bg-amber-100 disabled:opacity-50"
                >
                  Pause / Stop
                </button>
              ) : (
                <button
                  onClick={() => startMutation.mutate()}
                  disabled={startMutation.isPending}
                  className="px-3 py-1.5 text-xs font-medium text-white bg-emerald-600 rounded-lg hover:bg-emerald-700 disabled:opacity-50"
                >
                  Start / Resume
                </button>
              )}
              <button
                onClick={() => restartMutation.mutate()}
                disabled={restartMutation.isPending}
                className="px-3 py-1.5 text-xs font-medium text-stone-700 bg-stone-100 hover:bg-stone-200 rounded-lg disabled:opacity-50"
              >
                Restart Process
              </button>
              <button
                onClick={() => setShowDeleteDialog(true)}
                disabled={deleteMutation.isPending}
                className="px-3 py-1.5 text-xs font-medium text-rose-600 bg-rose-50 border border-rose-200 hover:bg-rose-100 rounded-lg disabled:opacity-50"
              >
                Delete
              </button>
            </div>
          </div>

          <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 sm:gap-4">
            <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
              <dt className="text-[11px] text-stone-400">Process PID</dt>
              <dd className="mt-1 text-xs font-mono font-semibold text-stone-800">{session.pid ?? '-'}</dd>
            </div>
            <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
              <dt className="text-[11px] text-stone-400">Engine</dt>
              <dd className="mt-1 text-xs font-mono font-semibold text-stone-800">{session.engine || '-'}</dd>
            </div>
            <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
              <dt className="text-[11px] text-stone-400">Uptime</dt>
              <dd className="mt-1 text-xs font-mono text-stone-800">{session.uptimeSecs ? `${session.uptimeSecs}s` : '-'}</dd>
            </div>
            <div className="bg-stone-50 p-3 rounded-lg border border-stone-100">
              <dt className="text-[11px] text-stone-400">Restarts</dt>
              <dd className="mt-1 text-xs font-mono text-stone-800">{session.restartCount ?? 0}</dd>
            </div>
          </div>
        </div>

        {/* Tabs */}
        <div className="px-4 sm:px-6 border-b border-stone-100">
          <div className="flex gap-1 overflow-x-auto">
            {TABS.map((t) => (
              <button
                key={t.id}
                onClick={() => setTab(t.id)}
                className={`px-3 py-2 text-xs font-medium border-b-2 whitespace-nowrap transition-colors ${
                  tab === t.id
                    ? 'border-primary-600 text-primary-700'
                    : 'border-transparent text-stone-500 hover:text-stone-800'
                }`}
              >
                {t.label}
              </button>
            ))}
          </div>
        </div>

        <div className="px-4 sm:px-6 py-5">
          {tab === 'terminal' && (
            <SessionTerminal
              namespace={session.namespace}
              sessionName={session.name}
              exists
              phase={session.phase}
              controlled={session.controlled}
              onViewLog={() => setTab('log')}
            />
          )}

          {tab === 'log' && (
            <div>
              <div className="flex items-center justify-between gap-3 mb-2">
                <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
                  Session Output Ring Log
                </h3>
                <button
                  onClick={() => refetchLog()}
                  className="text-xs text-stone-500 hover:text-stone-800 underline"
                >
                  Refresh Log
                </button>
              </div>
              <pre className="always-dark bg-stone-900 text-stone-200 p-4 rounded-lg font-mono text-xs overflow-x-auto max-h-96 whitespace-pre-wrap leading-relaxed">
                {logText || 'No log output captured yet.'}
              </pre>
            </div>
          )}

          {tab === 'message' && (
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-2">
                Inject Prompt / Interactive Message
              </h3>
              <div className="flex flex-wrap sm:flex-nowrap gap-2">
                <input
                  type="text"
                  placeholder="Type message to send into session stdin / server..."
                  value={inputText}
                  onChange={(e) => setInputText(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && inputText.trim()) {
                      messageMutation.mutate(inputText);
                    }
                  }}
                  className="flex-1 px-3 py-2 text-sm border border-stone-200 rounded-lg font-mono focus:border-primary-500"
                />
                <button
                  onClick={() => messageMutation.mutate(inputText)}
                  disabled={!inputText.trim() || messageMutation.isPending}
                  className="px-4 py-2 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-50"
                >
                  Send Message
                </button>
              </div>
            </div>
          )}

          {tab === 'config' && (
            <SessionConfigTab
              spec={session.spec}
              configHash={session.configHash}
              conditions={session.conditions}
            />
          )}
        </div>
      </div>

      <ConfirmDialog
        open={showDeleteDialog}
        title="Delete Session"
        message={`Are you sure you want to delete session "${session.name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={() => {
          setShowDeleteDialog(false);
          deleteMutation.mutate();
        }}
        onCancel={() => setShowDeleteDialog(false)}
      />
    </div>
  );
}

export default AgentSessionDetailPage;
