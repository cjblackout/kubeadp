import React, { useState, useMemo } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useQuery, useMutation } from '@tanstack/react-query';
import api, { CreateAgentTemplateRequest } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import Breadcrumbs from '../components/Breadcrumbs';
import Select from '../components/Select';
import RegistryAssemblerBanner from '../components/RegistryAssemblerBanner';

function AgentTemplateCreatePage() {
  const navigate = useNavigate();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const [name, setName] = useState('');
  const [selectedNamespace, setSelectedNamespace] = useState(isAllNamespaces ? '' : globalNamespace);
  const [role, setRole] = useState<'worker' | 'orchestrator'>('worker');
  const [engine, setEngine] = useState<'opencode' | 'antigravity' | 'claude-code' | ''>('');
  const [workspaceDir, setWorkspaceDir] = useState('/workspace');
  const [serviceAccountName, setServiceAccountName] = useState('default');
  const [kubeadpImage, setKubeadpImage] = useState('');
  const [executorImage, setExecutorImage] = useState('');
  const [defaultModel, setDefaultModel] = useState('');
  const [maxParallel, setMaxParallel] = useState('');

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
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
                value={engine}
                onChange={(v) => setEngine(v as any)}
                placeholder="Default (OpenCode)"
                options={[
                  { value: '', label: 'Default (OpenCode)' },
                  { value: 'opencode', label: 'OpenCode' },
                  { value: 'antigravity', label: 'Antigravity' },
                  { value: 'claude-code', label: 'Claude Code' },
                ]}
              />
            </div>
          </div>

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
              <input
                type="text"
                id="serviceAccountName"
                value={serviceAccountName}
                onChange={(e) => setServiceAccountName(e.target.value)}
                placeholder="default"
                className={monoInputClass}
              />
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

          <p className="text-xs text-stone-400">
            Additional configuration (contexts, credentials, skills) can be added later via YAML editing.
          </p>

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
            <div className="flex justify-end space-x-3">
              <Link
                to="/templates"
                className="px-4 py-2.5 text-sm font-medium text-stone-600 bg-white shadow-ring rounded-lg hover:shadow-card transition-all"
              >
                Cancel
              </Link>
              <button
                type="submit"
                disabled={createMutation.isPending || !isValid}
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
