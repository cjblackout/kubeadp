import React, { useState, useMemo, useEffect } from 'react';
import YAML from 'yaml';
import { Link, useNavigate } from 'react-router-dom';
import { useQuery, useMutation } from '@tanstack/react-query';
import api, { CreateAgentTemplateRequest, engineDisplayName } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import Breadcrumbs from '../components/Breadcrumbs';
import CollapsibleSection from '../components/CollapsibleSection';
import Select from '../components/Select';
import RegistryAssemblerBanner from '../components/RegistryAssemblerBanner';

function AgentTemplateCreatePage() {
  const navigate = useNavigate();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const [name, setName] = useState('');
  const [selectedNamespace, setSelectedNamespace] = useState(isAllNamespaces ? '' : globalNamespace);
  const [selectedTeam, setSelectedTeam] = useState('default');
  const [role, setRole] = useState<'worker' | 'orchestrator'>('worker');
  const [engine, setEngine] = useState<'opencode' | 'antigravity' | 'claude-code' | ''>('');
  const [workspaceDir, setWorkspaceDir] = useState('/workspace');
  const [serviceAccountName, setServiceAccountName] = useState('default');
  const [kubeadpImage, setKubeadpImage] = useState('');
  const [executorImage, setExecutorImage] = useState('');
  const [defaultModel, setDefaultModel] = useState('');
  const [maxParallel, setMaxParallel] = useState('');
  const [yamlText, setYamlText] = useState('');
  const [yamlError, setYamlError] = useState<string | null>(null);

  useEffect(() => {
    const obj: Record<string, any> = {};
    if (name) obj.name = name;
    if (selectedNamespace) obj.namespace = selectedNamespace;
    if (engine) obj.engine = engine;
    if (workspaceDir) obj.workspaceDir = workspaceDir;
    if (serviceAccountName) obj.serviceAccountName = serviceAccountName;
    if (kubeadpImage) obj.kubeadpImage = kubeadpImage;
    if (executorImage) obj.executorImage = executorImage;
    if (defaultModel) obj.defaultModel = defaultModel;
    if (maxParallel) obj.maxParallel = Number(maxParallel);
    setYamlText(YAML.stringify(obj));
  }, [name, selectedNamespace, engine, workspaceDir, serviceAccountName, kubeadpImage, executorImage, defaultModel, maxParallel]);

  const handleApplyYaml = () => {
    try {
      const parsed = YAML.parse(yamlText) as Record<string, any> | null;
      if (!parsed || typeof parsed !== 'object') {
        setYamlError('YAML must be a mapping object.');
        return;
      }
      if (typeof parsed.name === 'string') setName(parsed.name);
      if (typeof parsed.namespace === 'string') setSelectedNamespace(parsed.namespace);
      if (typeof parsed.engine === 'string') setEngine(parsed.engine as any);
      if (typeof parsed.workspaceDir === 'string') setWorkspaceDir(parsed.workspaceDir);
      if (typeof parsed.serviceAccountName === 'string') setServiceAccountName(parsed.serviceAccountName);
      if (typeof parsed.kubeadpImage === 'string') setKubeadpImage(parsed.kubeadpImage);
      if (typeof parsed.executorImage === 'string') setExecutorImage(parsed.executorImage);
      if (typeof parsed.defaultModel === 'string') setDefaultModel(parsed.defaultModel);
      if (parsed.maxParallel !== undefined) setMaxParallel(String(parsed.maxParallel));
      setYamlError(null);
    } catch (err) {
      setYamlError((err as Error).message || 'Invalid YAML');
    }
  };

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
  });

  const { data: serviceAccountsData } = useQuery({
    queryKey: ['serviceaccounts', selectedNamespace || 'default'],
    queryFn: () => api.listServiceAccounts(selectedNamespace || 'default'),
  });

  const namespaces = useMemo(
    () => namespacesData?.namespaces || [],
    [namespacesData]
  );

  const namespace = selectedNamespace;

  const createMutation = useMutation({
    mutationFn: (data: CreateAgentTemplateRequest) => api.createAgentTemplate(namespace, data),
    onSuccess: (tmpl) => {
      addToast(`Template "${tmpl.name}" created successfully`, 'success');
      navigate(`/templates/${tmpl.namespace}/${tmpl.name}`);
    },
    onError: (err: Error) => {
      addToast(`Failed to create template: ${err.message}`, 'error');
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();

    const data: CreateAgentTemplateRequest = { name };
    data.role = role;
    if (engine) data.engine = engine;
    if (workspaceDir) data.workspaceDir = workspaceDir;
    if (serviceAccountName) data.serviceAccountName = serviceAccountName;
    if (selectedTeam) data.teamRef = { name: selectedTeam };
    if (kubeadpImage) data.kubeadpImage = kubeadpImage;
    if (executorImage) data.executorImage = executorImage;
    if (role === 'worker' && (defaultModel || maxParallel)) {
      data.worker = {
        defaultModel: defaultModel || undefined,
        maxParallel: maxParallel ? parseInt(maxParallel, 10) : undefined,
      };
    }

    createMutation.mutate(data);
  };

  const isValid = Boolean(selectedNamespace && name);
  const missingReason = !selectedNamespace
    ? 'Select a namespace'
    : !name
      ? 'Enter a template name'
      : '';

  const labelClass = 'block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5';
  const inputClass = 'block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-300 dark:placeholder:text-stone-400';
  const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'Templates', to: '/templates' },
        { label: 'Create Template' },
      ]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card max-w-3xl">
        <div className="px-6 py-5 border-b border-stone-100">
          <h2 className="font-display text-xl font-bold text-stone-900">Create Agent Template</h2>
          <p className="text-sm text-stone-400 mt-0.5">Create a reusable base configuration for Agents</p>
        </div>

        <form onSubmit={handleSubmit} className="px-6 py-5 space-y-6">
          <RegistryAssemblerBanner outputKind="template" />

          {/* Namespace */}
          {isAllNamespaces && namespaces.length > 0 && (
            <div>
              <label htmlFor="namespace" className={labelClass}>Namespace</label>
              <Select
                id="namespace"
                value={selectedNamespace}
                onChange={setSelectedNamespace}
                options={namespaces.map((ns) => ({ value: ns, label: ns }))}
                placeholder="Select namespace..."
                required
              />
            </div>
          )}

          {/* Team */}
          <div>
            <label htmlFor="template-team" className={labelClass}>Team</label>
            <Select
              id="template-team"
              value={selectedTeam}
              onChange={setSelectedTeam}
              options={[{ value: 'default', label: 'default' }]}
              placeholder="Select team..."
            />
          </div>

          {/* Name & Engine */}
          <div className="grid grid-cols-2 gap-4">
            <div>
              <label htmlFor="name" className={labelClass}>Name</label>
              <input
                type="text"
                id="name"
                value={name}
                onChange={(e) => {
                  const sanitized = e.target.value
                    .toLowerCase()
                    .replace(/\s+/g, '-')
                    .replace(/[^a-z0-9\-.]/g, '');
                  setName(sanitized);
                }}
                required
                placeholder="my-template"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="role" className={labelClass}>
                Role
              </label>
              <Select
                id="role"
                value={role}
                onChange={(v) => {
                  const nextRole = v as 'worker' | 'orchestrator';
                  setRole(nextRole);
                  if (nextRole === 'orchestrator') {
                    setDefaultModel('');
                    setMaxParallel('');
                  }
                }}
                options={[
                  { value: 'worker', label: 'worker' },
                  { value: 'orchestrator', label: 'orchestrator' },
                ]}
              />
            </div>
            <div>
              <label htmlFor="engine" className={labelClass}>
                Default AI Engine
              </label>
              <Select
                id="engine"
                value={engine || 'opencode'}
                onChange={(v) => setEngine(v as any)}
                options={['opencode', 'antigravity', 'claude-code'].map((id) => ({
                  value: id,
                  label: engineDisplayName(id),
                }))}
              />
            </div>
          </div>

          <CollapsibleSection
            title="Resources and Runtime"
            description="Workspace directory, service account, and container images"
          >
          {/* Workspace & ServiceAccount */}
          <div className="grid grid-cols-2 gap-4">
            <div>
              <label htmlFor="workspaceDir" className={labelClass}>
                Workspace Directory
                <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400"> (optional)</span>
              </label>
              <input
                type="text"
                id="workspaceDir"
                value={workspaceDir}
                onChange={(e) => setWorkspaceDir(e.target.value)}
                placeholder="/workspace"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="serviceAccountName" className={labelClass}>
                Service Account
                <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400"> (optional)</span>
              </label>
              <Select
                id="serviceAccountName"
                value={serviceAccountName}
                onChange={setServiceAccountName}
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

          {/* Images */}
          <div className="grid grid-cols-2 gap-4">
            <div>
              <label htmlFor="kubeadpImage" className={labelClass}>
                KubeADP Image
              </label>
              <input
                type="text"
                id="kubeadpImage"
                value={kubeadpImage}
                onChange={(e) => setKubeadpImage(e.target.value)}
                placeholder="ghcr.io/cjblackout/kubeadp-agent:2026.12.4"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="executorImage" className={labelClass}>
                Executor Image
                <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400"> (worker container, optional)</span>
              </label>
              <input
                type="text"
                id="executorImage"
                value={executorImage}
                onChange={(e) => setExecutorImage(e.target.value)}
                placeholder="ghcr.io/cjblackout/kubeadp-devbox:latest"
                className={monoInputClass}
              />
            </div>
          </div>

          {/* Worker Defaults */}
          {role === 'worker' && (
          <div className="grid grid-cols-2 gap-4">
            <div>
              <label htmlFor="defaultModel" className={labelClass}>
                Default Model
                <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400"> (optional)</span>
              </label>
              <input
                type="text"
                id="defaultModel"
                value={defaultModel}
                onChange={(e) => setDefaultModel(e.target.value)}
                placeholder="claude-3-5-sonnet-20241022"
                className={monoInputClass}
              />
            </div>
            <div>
              <label htmlFor="maxParallel" className={labelClass}>
                Max Parallel Jobs
                <span className="normal-case tracking-normal text-stone-300 dark:text-stone-400"> (optional)</span>
              </label>
              <input
                type="number"
                id="maxParallel"
                value={maxParallel}
                onChange={(e) => setMaxParallel(e.target.value)}
                min="1"
                placeholder="4"
                className={inputClass}
              />
            </div>
          </div>
          )}

          </CollapsibleSection>

          <CollapsibleSection
            title="Advanced: edit as YAML"
            description="Edit the full template specification as YAML"
          >
            <textarea
              id="template-yaml-editor"
              aria-label="Template YAML"
              value={yamlText}
              onChange={(e) => setYamlText(e.target.value)}
              rows={10}
              className="block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 shadow-sm text-xs text-stone-700 dark:text-stone-200 font-mono"
            />
            {yamlError && <p className="text-xs text-red-600">{yamlError}</p>}
            <div className="flex justify-end">
              <button
                type="button"
                onClick={handleApplyYaml}
                className="px-3 py-1.5 text-xs font-medium text-stone-700 dark:text-stone-200 bg-stone-100 dark:bg-stone-700 rounded-lg hover:bg-stone-200 dark:hover:bg-stone-600 transition-colors"
              >
                Apply YAML
              </button>
            </div>
          </CollapsibleSection>

          {/* Error */}
          {createMutation.isError && (
            <div className="bg-red-50 border border-red-200 rounded-lg p-4">
              <p className="text-red-700 text-sm">
                {(createMutation.error as Error).message}
              </p>
            </div>
          )}

          {/* Actions */}
          <div className="pt-2">
            <div className="flex justify-end items-center space-x-3">
              {!isValid && (
                <span className="text-xs text-red-600">Required fields are missing</span>
              )}
              <Link
                to="/templates"
                className="px-4 py-2.5 text-sm font-medium text-stone-600 bg-white shadow-ring rounded-lg hover:shadow-card transition-all"
              >
                Cancel
              </Link>
              <button
                type="submit"
                disabled={createMutation.isPending}
                className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 disabled:cursor-not-allowed transition-colors"
              >
                {createMutation.isPending ? 'Creating...' : 'Create Template'}
              </button>
            </div>
            {!isValid && !createMutation.isPending && missingReason && (
              <p className="text-xs text-stone-500 text-right mt-1.5">{missingReason}</p>
            )}
          </div>
        </form>
      </div>
    </div>
  );
}

export default AgentTemplateCreatePage;
