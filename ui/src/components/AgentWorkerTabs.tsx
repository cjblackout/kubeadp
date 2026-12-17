import React, { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import Select from './Select';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import api, { Agent, Job, WorkerJob, ProjectEntry, QuotaResponse, AuthStatusResponse, AuthStartResponse, CapabilitiesResponse, RemoteControlStatusResponse, capabilitiesFor, engineDisplayName } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { AgentQuotaPanel } from './QuotaPanel';

interface Props {
  agent: Agent;
  tab: string;
}

interface WorkerErrorBannerProps {
  error: unknown;
  agent: Agent;
  onRetry: () => void;
}

const WorkerErrorBanner: React.FC<WorkerErrorBannerProps> = ({ error, agent, onRetry }) => {
  const message = error instanceof Error ? error.message : String(error);
  const suspended = Boolean(agent.serverStatus?.suspended);
  const notReady = suspended || (agent.serverStatus != null && !agent.serverStatus.ready);
  return (
    <div role="alert" className="bg-red-50 border border-red-200 rounded-lg p-3 text-xs text-red-700 flex items-start justify-between gap-3">
      <div className="space-y-1">
        <p className="font-medium">Failed to query worker: {message}</p>
        {notReady && (
          <p className="text-red-600">
            This Agent is currently {suspended ? 'suspended' : 'not ready'}. Resume or wait for it to become ready and retry.
          </p>
        )}
      </div>
      <button
        type="button"
        onClick={onRetry}
        className="px-2.5 py-1 text-xs font-medium text-red-700 bg-white border border-red-200 rounded hover:bg-red-100 flex-shrink-0"
      >
        Retry
      </button>
    </div>
  );
};

function getAgentNotReadyReason(agent: Agent): string {
  if (agent.serverStatus?.suspended) {
    return 'Agent is suspended';
  }
  const blocking = (agent.conditions ?? []).find(
    (c) =>
      c.status === 'False' &&
      !(c.type === 'TeamValid' && c.reason === 'NoOrchestrator') &&
      (c.type === 'TeamValid' ||
        c.type === 'ConfigValid' ||
        c.type === 'WorkerReachable' ||
        c.type === 'ServerReady' ||
        c.type === 'Ready')
  );
  if (blocking) {
    return blocking.message || blocking.reason || `${blocking.type} is False`;
  }
  if (!agent.serverStatus?.url) {
    return 'Agent server URL is not available yet';
  }
  return 'Agent is still starting';
}

export const AgentWorkerTabs: React.FC<Props> = ({ agent, tab }) => {
  const { addToast } = useToast();
  const queryClient = useQueryClient();

  const workerReady =
    Boolean(agent.serverStatus?.ready) &&
    !agent.serverStatus?.suspended &&
    agent.serverStatus?.url !== '';

  // Models Query. A 503 (code: not_ready) means the worker is still warming its
  // model list, not that it has no models: keep polling automatically until it
  // answers, and render a dedicated "not ready yet" notice instead of a hard
  // failure.
  const { data: models, isLoading: loadingModels, error: modelsError, refetch: refetchModels } = useQuery({
    queryKey: ['agent-models', agent.namespace, agent.name],
    queryFn: () => api.getAgentWorkerModels(agent.namespace, agent.name),
    enabled: workerReady && tab === 'models',
    refetchInterval: (query) => {
      const err = query.state.error as { status?: number } | null;
      return err && err.status === 503 ? 5000 : false;
    },
  });

  // Legacy worker quota buckets — only used as a fallback when the agent has
  // no provider snapshot. Not polled; loaded once when the tab is open.
  const { data: quota, isLoading: loadingQuota } = useQuery({
    queryKey: ['agent-quota', agent.namespace, agent.name],
    queryFn: () => api.getAgentWorkerQuota(agent.namespace, agent.name, false),
    enabled: workerReady && tab === 'quota',
    refetchOnWindowFocus: false,
  });

  // Projects Query
  const { data: projects, isLoading: loadingProjects, error: projectsError, refetch: refetchProjects } = useQuery({
    queryKey: ['agent-projects', agent.namespace, agent.name],
    queryFn: () => api.getAgentWorkerProjects(agent.namespace, agent.name),
    enabled: workerReady && tab === 'projects',
  });

  // Jobs Query
  const [jobEngineFilter, setJobEngineFilter] = useState('');
  const [jobStatusFilter, setJobStatusFilter] = useState('');
  const { data: jobs, isLoading: loadingJobs, error: jobsError, refetch: refetchJobs } = useQuery({
    queryKey: ['agent-jobs', agent.namespace, agent.name, jobEngineFilter, jobStatusFilter],
    queryFn: () => api.getAgentWorkerJobs(agent.namespace, agent.name, {
      engine: jobEngineFilter || undefined,
      status: jobStatusFilter || undefined,
    }),
    enabled: workerReady && tab === 'jobs',
  });

  // Namespace Jobs list to resolve worker job_id -> kubeadp Job CR
  const { data: namespaceJobs } = useQuery({
    queryKey: ['jobs', agent.namespace, 'worker-join'],
    queryFn: () => api.listJobs(agent.namespace, { limit: 200 }),
    enabled: workerReady && tab === 'jobs',
  });

  const jobByWorkerId = useMemo(() => {
    const map = new Map<string, Job>();
    for (const j of namespaceJobs?.jobs ?? []) {
      if (j.jobId) map.set(j.jobId, j);
    }
    return map;
  }, [namespaceJobs]);

  // Auth Query & Mutations
  const [authCode, setAuthCode] = useState('');
  const [authApiKey, setAuthApiKey] = useState('');
  const [authProvider, setAuthProvider] = useState('');
  const [authMethod, setAuthMethod] = useState('');
  const [authStartResult, setAuthStartResult] = useState<AuthStartResponse | null>(null);
  const [authInProgress, setAuthInProgress] = useState(false);

  const isPollingOAuthAuto = Boolean(
    tab === 'auth' &&
      authStartResult &&
      !authStartResult.authenticated &&
      (authStartResult.flow_type === 'auto' || (!authStartResult.flow_type && Boolean(authStartResult.code)))
  );

  const { data: authStatus, isLoading: loadingAuth, error: authError, refetch: refetchAuth } = useQuery({
    queryKey: ['agent-auth', agent.namespace, agent.name],
    queryFn: () => api.getAgentWorkerAuthStatus(agent.namespace, agent.name),
    enabled: workerReady && tab === 'auth',
    refetchInterval: (query) => (isPollingOAuthAuto && !query.state.data?.authenticated ? 3000 : false),
  });

  const { data: authMethodsData, isLoading: loadingAuthMethods, error: authMethodsError, refetch: refetchAuthMethods } = useQuery({
    queryKey: ['agent-auth-methods', agent.namespace, agent.name],
    queryFn: () => api.getAgentWorkerAuthMethods(agent.namespace, agent.name),
    enabled: workerReady && tab === 'auth',
  });

  const authProviders = authMethodsData?.providers ?? [];
  const effectiveProviderId =
    authProvider && authProviders.some((p) => p.id === authProvider)
      ? authProvider
      : authProviders[0]?.id ?? '';
  const selectedProvider = authProviders.find((p) => p.id === effectiveProviderId);
  const availableMethods = selectedProvider?.methods ?? [];
  const effectiveMethodId =
    authMethod && availableMethods.some((m) => m.id === authMethod)
      ? authMethod
      : availableMethods[0]?.id ?? '';
  const selectedMethod = availableMethods.find((m) => m.id === effectiveMethodId);

  const startAuthMutation = useMutation({
    mutationFn: () =>
      api.startAgentWorkerAuth(agent.namespace, agent.name, {
        provider: effectiveProviderId || undefined,
        method: effectiveMethodId || undefined,
      }),
    onSuccess: (res) => {
      setAuthInProgress(false);
      setAuthStartResult(res);
      if (res.authenticated) {
        addToast('Already authenticated', 'success');
        refetchAuth();
        refetchAuthMethods();
        return;
      }
      const engine = res.engine ? ` (${engineDisplayName(res.engine)})` : '';
      addToast(`Auth session initiated${engine}`, 'info');
    },
    onError: (err: Error) => {
      if (err.message.includes('auth_in_progress')) {
        setAuthInProgress(true);
        addToast('An auth flow is already in progress. Cancel it to start a new one.', 'info');
        return;
      }
      addToast(`Failed to start auth: ${err.message}`, 'error');
    },
  });

  const saveCredentialsMutation = useMutation({
    mutationFn: () =>
      api.setAgentWorkerAuthCredentials(agent.namespace, agent.name, {
        provider: effectiveProviderId,
        method: effectiveMethodId || undefined,
        api_key: authApiKey,
      }),
    onSuccess: () => {
      addToast(`Credentials saved for ${selectedProvider?.name || effectiveProviderId}`, 'success');
      setAuthApiKey('');
      refetchAuth();
      refetchAuthMethods();
    },
    onError: (err: Error) => addToast(`Failed to save credentials: ${err.message}`, 'error'),
  });

  const deleteCredentialsMutation = useMutation({
    mutationFn: (providerId: string) => api.deleteAgentWorkerAuthCredentials(agent.namespace, agent.name, providerId),
    onSuccess: (_res, providerId) => {
      addToast(`Removed credentials for ${providerId}`, 'info');
      refetchAuth();
      refetchAuthMethods();
    },
    onError: (err: Error) => addToast(`Failed to remove credentials: ${err.message}`, 'error'),
  });

  const submitCodeMutation = useMutation({
    mutationFn: (code: string) => api.submitAgentWorkerAuthCode(agent.namespace, agent.name, code),
    onSuccess: () => {
      addToast('Auth code submitted successfully', 'success');
      setAuthCode('');
      setAuthStartResult(null);
      refetchAuth();
      refetchAuthMethods();
    },
    onError: (err: Error) => addToast(`Failed to submit code: ${err.message}`, 'error'),
  });

  const cancelAuthMutation = useMutation({
    mutationFn: () => api.cancelAgentWorkerAuth(agent.namespace, agent.name),
    onSuccess: () => {
      addToast('Auth flow cancelled', 'info');
      setAuthStartResult(null);
      setAuthInProgress(false);
      refetchAuth();
      refetchAuthMethods();
    },
    onError: (err: Error) => addToast(`Failed to cancel auth: ${err.message}`, 'error'),
  });

  // Capabilities Query
  const { data: caps, isLoading: loadingCaps, error: capsError, refetch: refetchCaps } = useQuery({
    queryKey: ['agent-caps', agent.namespace, agent.name],
    queryFn: () => api.getAgentWorkerCapabilities(agent.namespace, agent.name),
    enabled: workerReady && tab === 'capabilities',
  });

  // Remote Control Query & Mutations
  const { data: rcStatus, isLoading: loadingRC, error: rcError, refetch: refetchRC } = useQuery({
    queryKey: ['agent-rc', agent.namespace, agent.name],
    queryFn: () => api.getAgentWorkerRemoteControlStatus(agent.namespace, agent.name),
    enabled: workerReady && tab === 'maintenance',
  });

  const enableRCMutation = useMutation({
    mutationFn: () => api.enableAgentWorkerRemoteControl(agent.namespace, agent.name),
    onSuccess: () => { addToast('Remote control enabled', 'success'); refetchRC(); },
    onError: (err: Error) => addToast(`Failed to enable remote control: ${err.message}`, 'error'),
  });

  const disableRCMutation = useMutation({
    mutationFn: () => api.disableAgentWorkerRemoteControl(agent.namespace, agent.name),
    onSuccess: () => { addToast('Remote control disabled', 'info'); refetchRC(); },
    onError: (err: Error) => addToast(`Failed to disable remote control: ${err.message}`, 'error'),
  });

  // Maintenance Actions
  const gcMutation = useMutation({
    mutationFn: (dryRun: boolean) => api.runAgentWorkerGC(agent.namespace, agent.name, { dry_run: dryRun }),
    onSuccess: (res, dryRun) => {
      addToast(
        `${dryRun ? '[Dry-run] ' : ''}GC completed: ${res.removed_jobs ?? 0} jobs, ${((res.freed_bytes ?? 0) / 1024 / 1024).toFixed(1)} MB freed`,
        'success'
      );
    },
    onError: (err: Error) => addToast(`GC failed: ${err.message}`, 'error'),
  });

  const repairMutation = useMutation({
    mutationFn: () => api.repairAgentWorkerJobs(agent.namespace, agent.name),
    onSuccess: () => addToast('Worker jobs repair completed', 'success'),
    onError: (err: Error) => addToast(`Repair failed: ${err.message}`, 'error'),
  });

  const initMutation = useMutation({
    mutationFn: () => api.initAgentWorker(agent.namespace, agent.name),
    onSuccess: () => addToast('Worker workspace re-initialized', 'success'),
    onError: (err: Error) => addToast(`Init failed: ${err.message}`, 'error'),
  });

  if (!workerReady) {
    const reason = getAgentNotReadyReason(agent);
    return (
      <div
        role="status"
        data-testid="agent-worker-not-ready"
        className="rounded-lg border border-amber-200 dark:border-amber-800 bg-amber-50 dark:bg-amber-950/30 p-4 text-sm text-amber-800 dark:text-amber-200"
      >
        <p className="font-medium">Agent is not ready: {reason}</p>
        <p className="mt-1 text-xs text-amber-700 dark:text-amber-300">
          Worker details will load automatically once the agent is ready.
        </p>
      </div>
    );
  }

  if (tab === 'models') {
    const modelsNotReady = (modelsError as { status?: number } | null)?.status === 503;
    return (
      <div className="px-6 py-5 space-y-4">
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
          Available Models {models ? `(${models.length})` : ''}
        </h3>
        {loadingModels && !modelsNotReady ? (
          <p className="text-xs text-stone-400">Loading models...</p>
        ) : modelsNotReady ? (
          <div role="alert" className="bg-amber-50 border border-amber-200 rounded-lg p-3 text-xs text-amber-800 flex items-start justify-between gap-3">
            <div className="space-y-1">
              <p className="font-medium">Model list not ready yet</p>
              <p className="text-amber-700">
                The worker is still warming up its model list. Retrying automatically — no action needed.
              </p>
            </div>
            <button
              type="button"
              onClick={() => refetchModels()}
              className="px-2.5 py-1 text-xs font-medium text-amber-800 bg-white border border-amber-200 rounded hover:bg-amber-100 flex-shrink-0"
            >
              Retry now
            </button>
          </div>
        ) : modelsError ? (
          <WorkerErrorBanner error={modelsError} agent={agent} onRetry={() => refetchModels()} />
        ) : !models || models.length === 0 ? (
          <p className="text-xs text-stone-500 font-mono">No models reported by this engine</p>
        ) : (
          <div className="grid grid-cols-1 sm:grid-cols-2 md:grid-cols-3 gap-2">
            {models.map((m, idx) => (
              <div key={idx} className="bg-stone-50 border border-stone-200/80 rounded-lg px-3 py-2 text-xs font-mono text-stone-700 flex items-center justify-between gap-3">
                <span className="truncate">{m.id}</span>
                {m.provider && (
                  <span className="text-[10px] px-1.5 py-0.5 rounded bg-stone-200/60 text-stone-500 ml-2">
                    {m.provider}
                  </span>
                )}
              </div>
            ))}
          </div>
        )}
      </div>
    );
  }

  if (tab === 'quota') {
    // The provider quota panel is the primary view. The legacy worker buckets
    // are still fetched so they can be shown as a fallback when the agent has
    // no provider snapshot. The panel loads once and refreshes only on click.
    return (
      <AgentQuotaPanel
        agent={agent}
        legacyQuota={quota}
        legacyLoading={loadingQuota}
      />
    );
  }

  if (tab === 'projects') {
    return (
      <div className="px-6 py-5 space-y-4">
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
          Projects
        </h3>
        {loadingProjects ? (
          <p className="text-xs text-stone-400">Loading projects...</p>
        ) : projectsError ? (
          <WorkerErrorBanner error={projectsError} agent={agent} onRetry={() => refetchProjects()} />
        ) : !projects || projects.length === 0 ? (
          <p className="text-xs text-stone-400 font-mono">No tracked projects found on worker.</p>
        ) : (
          <div className="space-y-2">
            {projects.map((proj) => (
              <div key={proj.name} className="bg-stone-50 border border-stone-200 rounded-lg p-3 flex items-center justify-between gap-3">
                <div>
                  <h4 className="text-xs font-semibold text-stone-800 font-mono">{proj.name}</h4>
                  {proj.source && (
                    <p className="text-[11px] text-stone-500 mt-0.5" title={proj.source}>
                      <span className="text-stone-400">source: </span>
                      <span className="font-mono">{proj.source}</span>
                    </p>
                  )}
                  {proj.path && (
                    <p className="text-[11px] text-stone-400 font-mono mt-0.5 break-all" title={proj.path}>
                      <span className="text-stone-300">path: </span>
                      {proj.path}
                    </p>
                  )}
                  {proj.branch && (
                    <p className="text-[11px] text-stone-400 font-mono mt-0.5">
                      {proj.branch}
                      {proj.head ? ` @ ${proj.head.slice(0, 8)}` : ''}
                    </p>
                  )}
                </div>
                {proj.jobs_count !== undefined && (
                  <span className="text-xs text-stone-500 font-mono bg-stone-100 px-2 py-1 rounded">
                    {proj.jobs_count} {proj.jobs_count === 1 ? 'job' : 'jobs'}
                  </span>
                )}
              </div>
            ))}
          </div>
        )}
      </div>
    );
  }

  if (tab === 'jobs') {
    return (
      <div className="px-6 py-5 space-y-4">
        <div className="flex items-center justify-between gap-4">
          <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
            Worker Jobs ({jobs?.length ?? 0})
          </h3>
          <div className="flex flex-wrap items-center gap-2">
            <Select
              size="sm"
              aria-label="Filter by engine"
              value={jobEngineFilter}
              onChange={setJobEngineFilter}
              options={[
                { value: '', label: 'All Engines' },
                { value: 'opencode', label: engineDisplayName('opencode') },
                { value: 'antigravity', label: engineDisplayName('antigravity') },
                { value: 'claude-code', label: engineDisplayName('claude-code') },
              ]}
            />
            <Select
              size="sm"
              aria-label="Filter by status"
              value={jobStatusFilter}
              onChange={setJobStatusFilter}
              options={[
                { value: '', label: 'All Statuses' },
                { value: 'running', label: 'running' },
                { value: 'done', label: 'done' },
                { value: 'failed', label: 'failed' },
              ]}
            />
            <button
              onClick={() => refetchJobs()}
              className="px-2.5 py-1 text-xs text-stone-600 bg-stone-100 hover:bg-stone-200 rounded font-medium transition-colors"
            >
              Refresh
            </button>
          </div>
        </div>

        {loadingJobs ? (
          <p className="text-xs text-stone-400">Loading jobs...</p>
        ) : jobsError ? (
          <WorkerErrorBanner error={jobsError} agent={agent} onRetry={() => refetchJobs()} />
        ) : !jobs || jobs.length === 0 ? (
          <p className="text-xs text-stone-400 font-mono">No jobs found on worker storage.</p>
        ) : (
          <div className="border border-stone-200 dark:border-stone-800 rounded-lg overflow-x-auto bg-white dark:bg-stone-900">
            <table className="min-w-full divide-y divide-stone-200 dark:divide-stone-800 text-xs">
              <thead className="bg-stone-50 dark:bg-stone-800/60">
                <tr>
                  <th className="px-3 py-2 text-left font-display font-semibold text-stone-500 uppercase tracking-wider">Job</th>
                  <th className="px-3 py-2 text-left font-display font-semibold text-stone-500 uppercase tracking-wider">Local Job ID</th>
                  <th className="px-3 py-2 text-left font-display font-semibold text-stone-500 uppercase tracking-wider">Status</th>
                  <th className="px-3 py-2 text-left font-display font-semibold text-stone-500 uppercase tracking-wider">Model / Engine</th>
                  <th className="px-3 py-2 text-left font-display font-semibold text-stone-500 uppercase tracking-wider">Started</th>
                  <th className="px-3 py-2 text-left font-display font-semibold text-stone-500 uppercase tracking-wider">Duration</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-stone-100 dark:divide-stone-800">
                {jobs.map((job) => {
                  const crJob = jobByWorkerId.get(job.job_id);
                  const startedAt = job.started_at || job.created_at;
                  const durationStr = (() => {
                    if (!startedAt) return '-';
                    const startMs = new Date(startedAt).getTime();
                    const endMs = job.completed_at ? new Date(job.completed_at).getTime() : Date.now();
                    if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs < startMs) return '-';
                    const totalSecs = Math.floor((endMs - startMs) / 1000);
                    if (totalSecs < 60) return `${totalSecs}s`;
                    const mins = Math.floor(totalSecs / 60);
                    const secs = totalSecs % 60;
                    if (mins < 60) return `${mins}m ${secs}s`;
                    const hrs = Math.floor(mins / 60);
                    return `${hrs}h ${mins % 60}m`;
                  })();
                  return (
                    <tr key={job.job_id} className="hover:bg-stone-50/60 dark:hover:bg-stone-800/40">
                      <td className="px-3 py-2.5 whitespace-nowrap">
                        {crJob ? (
                          <Link
                            to={`/jobs/${agent.namespace}/${crJob.name}`}
                            className="font-medium text-primary-600 hover:text-primary-700 hover:underline"
                          >
                            {crJob.name}
                          </Link>
                        ) : (
                          <span className="text-stone-400">Direct</span>
                        )}
                      </td>
                      <td className="px-3 py-2.5 whitespace-nowrap font-mono text-stone-800 dark:text-stone-200">
                        {job.job_id}
                      </td>
                      <td className="px-3 py-2.5 whitespace-nowrap">
                        <span className={`text-[10px] uppercase font-mono px-1.5 py-0.5 rounded font-semibold ${
                          job.status === 'running' ? 'bg-blue-100 text-blue-700' :
                          job.status === 'done' ? 'bg-emerald-100 text-emerald-700' :
                          'bg-rose-100 text-rose-700'
                        }`}>
                          {job.status}
                        </span>
                      </td>
                      <td className="px-3 py-2.5 whitespace-nowrap font-mono text-stone-600 dark:text-stone-300">
                        {job.engine ? engineDisplayName(job.engine) : '-'}
                      </td>
                      <td className="px-3 py-2.5 whitespace-nowrap font-mono text-stone-500">
                        {startedAt ? new Date(startedAt).toLocaleString() : '-'}
                      </td>
                      <td className="px-3 py-2.5 whitespace-nowrap font-mono text-stone-500">
                        {durationStr}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </div>
    );
  }

  if (tab === 'auth') {
    const configuredProviders = authStatus?.providers?.filter((p) => p.authenticated) ?? [];
    const flowType =
      authStartResult?.flow_type ||
      (authStartResult?.code ? 'auto' : selectedMethod?.type === 'oauth_auto' ? 'auto' : 'code');
    const apiFieldLabel = selectedMethod?.fields?.[0]?.label || 'API Key';

    return (
      <div className="px-6 py-5 space-y-5">
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
          Worker Authentication &amp; OAuth
        </h3>

        {loadingAuth || loadingAuthMethods ? (
          <p className="text-xs text-stone-400">Loading auth state...</p>
        ) : authError ? (
          <WorkerErrorBanner error={authError} agent={agent} onRetry={() => { refetchAuth(); refetchAuthMethods(); }} />
        ) : (
          <div className="space-y-4">
            <div className="bg-stone-50 dark:bg-stone-900/50 border border-stone-200 dark:border-stone-700 rounded-lg p-4 space-y-3">
              <div className="flex items-center justify-between gap-3">
                <span className="text-xs font-medium text-stone-700 dark:text-stone-300">Overall Status:</span>
                <span className={`text-xs font-semibold px-2 py-0.5 rounded ${
                  authStatus?.authenticated ? 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300' : 'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300'
                }`}>
                  {authStatus?.authenticated ? 'Authenticated' : 'Unauthenticated'}
                </span>
              </div>
              {authStatus?.user && (
                <p className="text-xs text-stone-600 dark:text-stone-300">User: <span className="font-mono">{authStatus.user}</span></p>
              )}
              {configuredProviders.length > 0 && (
                <div className="pt-2 border-t border-stone-200/80 dark:border-stone-700/80 space-y-1.5">
                  <span className="text-[11px] text-stone-400 uppercase font-semibold">Configured Credentials</span>
                  {configuredProviders.map((prov) => (
                    <div key={prov.id} className="flex items-center justify-between gap-2 text-xs font-mono bg-white dark:bg-stone-800 border border-stone-200/80 dark:border-stone-700 rounded px-3 py-1.5">
                      <div className="flex items-center gap-2">
                        <span className="font-semibold text-stone-800 dark:text-stone-200">{prov.id}</span>
                        {prov.auth_type && (
                          <span className="text-[10px] uppercase px-1.5 py-0.5 rounded bg-stone-100 dark:bg-stone-700 text-stone-600 dark:text-stone-300">
                            {prov.auth_type}
                          </span>
                        )}
                      </div>
                      <button
                        type="button"
                        onClick={() => deleteCredentialsMutation.mutate(prov.id)}
                        disabled={deleteCredentialsMutation.isPending}
                        className="text-[11px] font-sans font-medium text-red-600 hover:text-red-700 disabled:opacity-50"
                      >
                        Remove
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>

            {authMethodsError ? (
              <WorkerErrorBanner error={authMethodsError} agent={agent} onRetry={() => refetchAuthMethods()} />
            ) : (
              <div className="border border-stone-200 dark:border-stone-700 rounded-lg p-4 bg-white dark:bg-stone-900 space-y-4">
                <h4 className="text-xs font-display font-semibold text-stone-700 dark:text-stone-200">
                  Configure Authentication
                </h4>

                {!authStartResult ? (
                  <div className="space-y-3">
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div className="space-y-1">
                        <label htmlFor="auth-provider-select" className="block text-[11px] font-medium text-stone-600 dark:text-stone-400">
                          Provider
                        </label>
                        <Select
                          id="auth-provider-select"
                          aria-label="Provider"
                          value={effectiveProviderId}
                          onChange={(val) => {
                            setAuthProvider(val);
                            setAuthMethod('');
                            setAuthApiKey('');
                          }}
                          options={authProviders.map((p) => ({
                            value: p.id,
                            label: p.configured ? `${p.name} (configured)` : p.name,
                          }))}
                          placeholder="Select provider"
                        />
                      </div>

                      <div className="space-y-1">
                        <label htmlFor="auth-method-select" className="block text-[11px] font-medium text-stone-600 dark:text-stone-400">
                          Auth Method
                        </label>
                        <Select
                          id="auth-method-select"
                          aria-label="Auth Method"
                          value={effectiveMethodId}
                          onChange={(val) => {
                            setAuthMethod(val);
                            setAuthApiKey('');
                          }}
                          options={availableMethods.map((m) => ({
                            value: m.id,
                            label: m.label,
                          }))}
                          placeholder="Select method"
                        />
                      </div>
                    </div>

                    {authInProgress && (
                      <div className="p-3 bg-amber-50 border border-amber-200 rounded text-xs text-amber-800 flex items-center justify-between gap-2">
                        <span>An authentication flow is already in progress. Cancel it before starting a new flow.</span>
                        <button
                          type="button"
                          onClick={() => cancelAuthMutation.mutate()}
                          disabled={cancelAuthMutation.isPending}
                          className="px-3 py-1.5 text-xs font-medium text-amber-900 bg-amber-100 rounded hover:bg-amber-200 shrink-0"
                        >
                          {cancelAuthMutation.isPending ? 'Cancelling...' : 'Cancel In-Progress Flow'}
                        </button>
                      </div>
                    )}

                    {selectedMethod?.type === 'api' ? (
                      <form
                        onSubmit={(e) => {
                          e.preventDefault();
                          if (authApiKey.trim()) saveCredentialsMutation.mutate();
                        }}
                        className="space-y-2 pt-1"
                      >
                        <label htmlFor="auth-api-key-input" className="block text-[11px] font-medium text-stone-600 dark:text-stone-400">
                          {apiFieldLabel}
                        </label>
                        <div className="flex items-center gap-2">
                          <input
                            id="auth-api-key-input"
                            type="password"
                            autoComplete="off"
                            placeholder={`Enter ${apiFieldLabel} (write-only)...`}
                            value={authApiKey}
                            onChange={(e) => setAuthApiKey(e.target.value)}
                            className="text-xs border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-800 rounded px-3 py-1.5 flex-1 font-mono"
                          />
                          <button
                            type="submit"
                            disabled={!effectiveProviderId || !authApiKey.trim() || saveCredentialsMutation.isPending}
                            className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-50 transition-colors"
                          >
                            {saveCredentialsMutation.isPending ? 'Saving...' : 'Save API Key'}
                          </button>
                        </div>
                        <p className="text-[11px] text-stone-400">
                          Stored write-only (mode 0600) on the worker home volume; never echoed back.
                        </p>
                      </form>
                    ) : (
                      <div className="pt-1">
                        <button
                          type="button"
                          onClick={() => startAuthMutation.mutate()}
                          disabled={!effectiveProviderId || !effectiveMethodId || startAuthMutation.isPending}
                          className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-50 transition-colors"
                        >
                          {startAuthMutation.isPending ? 'Starting...' : 'Start OAuth Flow'}
                        </button>
                      </div>
                    )}
                  </div>
                ) : (
                  <div className="space-y-3">
                    {authStartResult.engine && (
                      <p className="text-[11px] text-stone-500">
                        Engine: <span className="font-mono font-semibold text-stone-700 dark:text-stone-300">{engineDisplayName(authStartResult.engine)}</span>
                      </p>
                    )}
                    {authStartResult.prompt && (
                      <div className="p-3 bg-stone-50 dark:bg-stone-800 border border-stone-200 dark:border-stone-700 rounded text-[11px] text-stone-600 dark:text-stone-300 whitespace-pre-wrap font-mono">
                        {authStartResult.prompt}
                      </div>
                    )}
                    {authStartResult.url && (
                      <div className="p-3 bg-blue-50 border border-blue-200 rounded text-xs text-blue-800">
                        <p className="font-semibold mb-1">Open this URL in your browser to authorize:</p>
                        <a href={authStartResult.url} target="_blank" rel="noreferrer" className="underline break-all font-mono">
                          {authStartResult.url}
                        </a>
                      </div>
                    )}
                    {authStartResult.code && (
                      <p className="text-xs font-mono text-stone-600 dark:text-stone-300">
                        Verification Code: <span className="font-bold text-stone-900 dark:text-stone-100">{authStartResult.code}</span>
                      </p>
                    )}
                    {flowType === 'auto' ? (
                      <div className="flex items-center gap-2">
                        <p className="text-[11px] text-stone-500 flex-1">
                          Waiting for browser authorization (polling status automatically). Cancel below to abort.
                        </p>
                        <button
                          type="button"
                          onClick={() => cancelAuthMutation.mutate()}
                          disabled={cancelAuthMutation.isPending}
                          className="px-3 py-1.5 text-xs font-medium text-stone-600 bg-stone-100 rounded hover:bg-stone-200"
                        >
                          Cancel
                        </button>
                      </div>
                    ) : (
                      <div className="flex items-center gap-2">
                        <input
                          type="text"
                          placeholder="Paste callback / auth code here..."
                          value={authCode}
                          onChange={(e) => setAuthCode(e.target.value)}
                          className="text-xs border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-800 rounded px-3 py-1.5 flex-1 font-mono"
                        />
                        <button
                          type="button"
                          onClick={() => submitCodeMutation.mutate(authCode)}
                          disabled={!authCode || submitCodeMutation.isPending}
                          className="px-3 py-1.5 text-xs font-medium text-white bg-emerald-600 rounded hover:bg-emerald-700 disabled:opacity-50"
                        >
                          Submit Code
                        </button>
                        <button
                          type="button"
                          onClick={() => cancelAuthMutation.mutate()}
                          disabled={cancelAuthMutation.isPending}
                          className="px-3 py-1.5 text-xs font-medium text-stone-600 bg-stone-100 rounded hover:bg-stone-200"
                        >
                          Cancel
                        </button>
                      </div>
                    )}
                  </div>
                )}
              </div>
            )}
          </div>
        )}
      </div>
    );
  }

  if (tab === 'capabilities') {
    // Only the engine of this agent (the worker reports every engine it knows).
    const own = capabilitiesFor(caps, agent.engine);
    const matrices = own ? [own] : [];
    return (
      <div className="px-6 py-5 space-y-4">
        <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider">
          Engine Capabilities Matrix
        </h3>
        {loadingCaps ? (
          <p className="text-xs text-stone-400">Loading capabilities...</p>
        ) : capsError ? (
          <WorkerErrorBanner error={capsError} agent={agent} onRetry={() => refetchCaps()} />
        ) : matrices.length === 0 ? (
          <p className="text-xs text-stone-400 font-mono">No capabilities reported.</p>
        ) : (
          matrices.map((m) => (
            <div key={m.engine} className="border border-stone-200 rounded-lg overflow-hidden bg-white">
              <div className="px-4 py-2 bg-stone-50 border-b border-stone-200 flex justify-between items-center text-xs font-mono">
                <span className="font-semibold text-stone-800">Engine: {engineDisplayName(m.engine)}</span>
              </div>
              <div className="divide-y divide-stone-100">
                {Object.entries(m.endpoints).map(([endpoint, support]) => (
                  <div key={endpoint} className="px-4 py-2 flex items-center justify-between gap-3 text-xs font-mono">
                    <span className="text-stone-700">{endpoint}</span>
                    <span className={`px-2 py-0.5 rounded text-[10px] font-semibold uppercase ${
                      support === 'native' ? 'bg-emerald-100 text-emerald-800' :
                      support === 'emulated' ? 'bg-blue-100 text-blue-800' :
                      'bg-stone-100 text-stone-500'
                    }`}>
                      {support}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          ))
        )}
      </div>
    );
  }

  if (tab === 'maintenance') {
    return (
      <div className="px-6 py-5 space-y-6">
        <div>
          <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">
            Remote Control
          </h3>
          {(rcError as { status?: number } | null)?.status === 501 ? (
            <p className="text-xs text-stone-400 font-mono">Not available for this engine</p>
          ) : rcError ? (
            <WorkerErrorBanner error={rcError} agent={agent} onRetry={() => refetchRC()} />
          ) : loadingRC ? (
            <p className="text-xs text-stone-400">Loading remote control status...</p>
          ) : (
          <div className="bg-stone-50 border border-stone-200 rounded-lg p-4 flex items-center justify-between gap-3">
            <div>
              <p className="text-xs font-medium text-stone-800">
                Status: <span className="font-mono font-semibold">{rcStatus?.enabled ? 'Active / Enabled' : 'Disabled'}</span>
              </p>
              <p className="text-[11px] text-stone-400 mt-0.5">Control autonomous job dispatch and telemetry</p>
            </div>
            <div>
              {rcStatus?.enabled ? (
                <button
                  onClick={() => disableRCMutation.mutate()}
                  disabled={disableRCMutation.isPending}
                  className="px-3 py-1.5 text-xs font-medium text-amber-700 bg-amber-50 border border-amber-200 rounded-lg hover:bg-amber-100 disabled:opacity-50"
                >
                  Disable
                </button>
              ) : (
                <button
                  onClick={() => enableRCMutation.mutate()}
                  disabled={enableRCMutation.isPending}
                  className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-50"
                >
                  Enable
                </button>
              )}
            </div>
          </div>
          )}
        </div>

        <div>
          <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">
            Worker Maintenance & Cleanup
          </h3>
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
            <div className="bg-stone-50 border border-stone-200 rounded-lg p-3 space-y-2">
              <h4 className="text-xs font-semibold text-stone-800">Garbage Collection</h4>
              <p className="text-[11px] text-stone-500 leading-tight">Remove stale completed jobs and prune workspace worktrees.</p>
              <div className="flex gap-2 pt-1">
                <button
                  onClick={() => gcMutation.mutate(true)}
                  disabled={gcMutation.isPending}
                  className="px-2.5 py-1 text-[11px] font-medium text-stone-600 bg-white border border-stone-200 rounded hover:bg-stone-100"
                >
                  Dry-Run
                </button>
                <button
                  onClick={() => gcMutation.mutate(false)}
                  disabled={gcMutation.isPending}
                  className="px-2.5 py-1 text-[11px] font-medium text-white bg-rose-600 rounded hover:bg-rose-700"
                >
                  Prune Now
                </button>
              </div>
            </div>

            <div className="bg-stone-50 border border-stone-200 rounded-lg p-3 space-y-2">
              <h4 className="text-xs font-semibold text-stone-800">Repair Jobs</h4>
              <p className="text-[11px] text-stone-500 leading-tight">Fix stuck lock files, recover aborted job trees, and clean corrupt worktrees.</p>
              <div className="pt-1">
                <button
                  onClick={() => repairMutation.mutate()}
                  disabled={repairMutation.isPending}
                  className="px-2.5 py-1 text-[11px] font-medium text-stone-700 bg-white border border-stone-200 rounded hover:bg-stone-100"
                >
                  Repair Jobs
                </button>
              </div>
            </div>

            <div className="bg-stone-50 border border-stone-200 rounded-lg p-3 space-y-2">
              <h4 className="text-xs font-semibold text-stone-800">Workspace Init</h4>
              <p className="text-[11px] text-stone-500 leading-tight">Verify directory structure and re-initialize worker runtime storage.</p>
              <div className="pt-1">
                <button
                  onClick={() => initMutation.mutate()}
                  disabled={initMutation.isPending}
                  className="px-2.5 py-1 text-[11px] font-medium text-stone-700 bg-white border border-stone-200 rounded hover:bg-stone-100"
                >
                  Run Init
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    );
  }

  return null;
};
