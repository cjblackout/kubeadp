import React, { useEffect, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import YAML from 'yaml';
import api, { CreateAgentRequest, engineDisplayName } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import Breadcrumbs from '../components/Breadcrumbs';
import Checkbox from '../components/Checkbox';
import CollapsibleSection from '../components/CollapsibleSection';
import Select from '../components/Select';

const labelClass = 'block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass = 'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 shadow-sm text-sm text-stone-700 dark:text-stone-200';
const monoInputClass = `${inputClass} font-mono`;

export default function AgentEditPage() {
  const { namespace = '', name = '' } = useParams<{ namespace: string; name: string }>();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const { data: agent, isLoading, isError, error } = useQuery({
    queryKey: ['agent', namespace, name],
    queryFn: () => api.getAgent(namespace, name),
    enabled: !!namespace && !!name,
  });

  const { data: serviceAccountsData } = useQuery({
    queryKey: ['serviceaccounts', namespace],
    queryFn: () => api.listServiceAccounts(namespace),
    enabled: !!namespace,
  });

  const [engine, setEngine] = useState<'opencode' | 'antigravity' | 'claude-code' | ''>('');
  const [profile, setProfile] = useState('');
  const [workspaceDir, setWorkspaceDir] = useState('');
  const [serviceAccountName, setServiceAccountName] = useState('');
  const [webTerminalEnabled, setWebTerminalEnabled] = useState(true);
  const [webTerminalPort, setWebTerminalPort] = useState('');
  const [yamlText, setYamlText] = useState('');
  const [yamlError, setYamlError] = useState<string | null>(null);
  const [isDirty, setIsDirty] = useState(false);

  useEffect(() => {
    if (!agent) return;
    setEngine((agent.engine as any) || '');
    setProfile(agent.profile || '');
    setWorkspaceDir(agent.workspaceDir || '');
    setServiceAccountName(agent.serviceAccountName || '');
    setWebTerminalEnabled(agent.webTerminal?.enabled ?? agent.orchestrator?.webTerminal?.enabled ?? true);
    const port = agent.webTerminal?.port ?? agent.orchestrator?.webTerminal?.port;
    setWebTerminalPort(port ? String(port) : '');
    setIsDirty(false);
  }, [agent]);

  useEffect(() => {
    if (!agent) return;
    const obj: Record<string, any> = {
      name,
      namespace,
      role: agent.role || 'worker',
    };
    if (engine) obj.engine = engine;
    if (profile) obj.profile = profile;
    if (workspaceDir) obj.workspaceDir = workspaceDir;
    if (serviceAccountName) obj.serviceAccountName = serviceAccountName;
    obj.webTerminal = {
      enabled: webTerminalEnabled,
      ...(webTerminalPort ? { port: parseInt(webTerminalPort, 10) } : {}),
    };
    setYamlText(YAML.stringify(obj));
  }, [agent, name, namespace, engine, profile, workspaceDir, serviceAccountName, webTerminalEnabled, webTerminalPort]);

  useEffect(() => {
    if (!isDirty) return;
    const handler = (e: BeforeUnloadEvent) => {
      e.preventDefault();
      e.returnValue = '';
    };
    window.addEventListener('beforeunload', handler);
    return () => window.removeEventListener('beforeunload', handler);
  }, [isDirty]);

  const updateMutation = useMutation({
    mutationFn: (payload: CreateAgentRequest) => api.updateAgent(namespace, name, payload),
    onSuccess: () => {
      setIsDirty(false);
      queryClient.invalidateQueries({ queryKey: ['agent', namespace, name] });
      addToast(`Agent ${name} updated`, 'success');
      navigate(`/agents/${namespace}/${name}`);
    },
  });

  const handleApplyYaml = () => {
    try {
      const parsed = YAML.parse(yamlText) as Record<string, any> | null;
      if (!parsed || typeof parsed !== 'object') {
        setYamlError('YAML must be a mapping object.');
        return;
      }
      if (typeof parsed.engine === 'string') setEngine(parsed.engine as any);
      if (typeof parsed.profile === 'string') setProfile(parsed.profile);
      if (typeof parsed.workspaceDir === 'string') setWorkspaceDir(parsed.workspaceDir);
      if (typeof parsed.serviceAccountName === 'string') setServiceAccountName(parsed.serviceAccountName);
      if (parsed.webTerminal && typeof parsed.webTerminal === 'object') {
        if (typeof parsed.webTerminal.enabled === 'boolean') setWebTerminalEnabled(parsed.webTerminal.enabled);
        if (parsed.webTerminal.port !== undefined) setWebTerminalPort(String(parsed.webTerminal.port));
      }
      setYamlError(null);
      setIsDirty(true);
    } catch (err) {
      setYamlError((err as Error).message || 'Invalid YAML');
    }
  };

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!agent) return;
    const payload: CreateAgentRequest = {
      name,
      role: (agent.role as 'worker' | 'orchestrator') || 'worker',
      workspaceDir: workspaceDir.trim() || agent.workspaceDir,
      webTerminal: {
        enabled: webTerminalEnabled,
        ...(webTerminalPort ? { port: parseInt(webTerminalPort, 10) } : {}),
      },
    };
    if (engine) payload.engine = engine;
    if (profile.trim()) payload.profile = profile.trim();
    if (serviceAccountName.trim()) payload.serviceAccountName = serviceAccountName.trim();
    updateMutation.mutate(payload);
  };

  if (isLoading) {
    return <div className="p-6 text-sm text-stone-500">Loading agent...</div>;
  }

  if (isError || !agent) {
    return (
      <div className="p-6 text-sm text-red-600">
        {(error as Error)?.message || 'Failed to load agent.'}
      </div>
    );
  }

  const errStatus = (updateMutation.error as any)?.status;
  const errMsg =
    errStatus === 409
      ? 'The agent changed, reload'
      : (updateMutation.error as Error | undefined)?.message;

  return (
    <div>
      <Breadcrumbs
        items={[
          { label: 'Agents', to: '/agents' },
          { label: name, to: `/agents/${namespace}/${name}` },
          { label: 'Edit' },
        ]}
      />

      <div className="bg-white dark:bg-stone-900 rounded-xl border-0 overflow-hidden shadow-card max-w-3xl">
        <div className="px-6 py-5 border-b border-stone-100 dark:border-stone-800">
          <h2 className="font-display text-xl font-bold text-stone-900 dark:text-stone-100">Edit Agent</h2>
          <p className="text-sm text-stone-400 mt-0.5">
            Saving rolls the agent&apos;s pod when pod-affecting fields change.
          </p>
        </div>

        <form onSubmit={handleSubmit} className="px-6 py-5 space-y-5">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4 bg-stone-50 dark:bg-stone-800/60 p-4 rounded-lg border border-stone-200 dark:border-stone-700">
            <div>
              <span className={labelClass}>Namespace</span>
              <div className="text-sm font-mono text-stone-700 dark:text-stone-200">{namespace}</div>
            </div>
            <div>
              <span className={labelClass}>Name</span>
              <div className="text-sm font-mono text-stone-700 dark:text-stone-200">{name}</div>
            </div>
            <div>
              <span className={labelClass}>Role</span>
              <div className="text-sm font-mono text-stone-700 dark:text-stone-200">{agent.role || 'worker'}</div>
            </div>
            <p className="sm:col-span-3 text-xs text-stone-400">
              Name, namespace, and role are immutable after creation.
            </p>
          </div>

          <div>
            <label htmlFor="edit-engine" className={labelClass}>AI Engine</label>
            <Select
              id="edit-engine"
              value={engine || 'opencode'}
              onChange={(v) => {
                setEngine(v as any);
                setIsDirty(true);
              }}
              options={['opencode', 'antigravity', 'claude-code'].map((id) => ({
                value: id,
                label: engineDisplayName(id),
              }))}
            />
          </div>

          <div>
            <label htmlFor="edit-profile" className={labelClass}>Profile</label>
            <textarea
              id="edit-profile"
              value={profile}
              onChange={(e) => {
                setProfile(e.target.value);
                setIsDirty(true);
              }}
              rows={3}
              className={inputClass}
            />
          </div>

          <div className="grid grid-cols-2 gap-4">
            <div>
              <label htmlFor="edit-workspaceDir" className={labelClass}>Workspace Directory</label>
              <input
                id="edit-workspaceDir"
                type="text"
                value={workspaceDir}
                onChange={(e) => {
                  setWorkspaceDir(e.target.value);
                  setIsDirty(true);
                }}
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="edit-serviceAccountName" className={labelClass}>Service Account</label>
              <Select
                id="edit-serviceAccountName"
                value={serviceAccountName}
                onChange={(v) => {
                  setServiceAccountName(v);
                  setIsDirty(true);
                }}
                options={[
                  { value: '', label: 'default' },
                  ...(serviceAccountsData?.serviceAccounts || [])
                    .filter((sa) => sa.name !== 'default')
                    .map((sa) => ({ value: sa.name, label: sa.name })),
                ]}
                placeholder="default"
              />
              <Link to="/service-accounts" className="mt-1 inline-block text-xs text-primary-600 hover:underline">
                Create a service account
              </Link>
            </div>
          </div>

          <CollapsibleSection title="Dashboard terminal" description="Embedded terminal on the agent page">
            <div className="space-y-3">
              <Checkbox
                id="edit-webTerminalEnabled"
                checked={webTerminalEnabled}
                onChange={(checked) => {
                  setWebTerminalEnabled(checked);
                  setIsDirty(true);
                }}
                label="Dashboard terminal"
                hint="Show an embedded terminal on the agent page. Access follows your dashboard sign-in."
              />
            </div>
          </CollapsibleSection>

          <CollapsibleSection title="Edit as YAML" description="Edit agent configuration as YAML">
            <textarea
              aria-label="Agent YAML"
              value={yamlText}
              onChange={(e) => setYamlText(e.target.value)}
              rows={10}
              className={monoInputClass}
            />
            {yamlError && <p className="text-xs text-red-600">{yamlError}</p>}
            <div className="flex justify-end">
              <button
                type="button"
                onClick={handleApplyYaml}
                className="px-3 py-1.5 text-xs font-medium text-stone-700 dark:text-stone-200 bg-stone-100 dark:bg-stone-700 rounded-lg"
              >
                Apply YAML
              </button>
            </div>
          </CollapsibleSection>

          {updateMutation.isError && errMsg && (
            <div className="bg-red-50 border border-red-200 rounded-lg p-4">
              <p className="text-red-700 text-sm">{errMsg}</p>
            </div>
          )}

          <div className="flex justify-end space-x-3 pt-2">
            <Link
              to={`/agents/${namespace}/${name}`}
              className="px-4 py-2.5 text-sm font-medium text-stone-600 bg-white shadow-ring rounded-lg"
            >
              Cancel
            </Link>
            <button
              type="submit"
              disabled={updateMutation.isPending}
              className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40"
            >
              {updateMutation.isPending ? 'Saving...' : 'Save Changes'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
