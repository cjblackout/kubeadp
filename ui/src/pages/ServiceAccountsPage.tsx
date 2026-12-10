import React, { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { ServiceAccountItem } from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import ConfirmDialog from '../components/ConfirmDialog';
import EmptyState from '../components/EmptyState';
import TimeAgo from '../components/TimeAgo';

const DNS1123_REGEX = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

export default function ServiceAccountsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const effectiveNs = isAllNamespaces ? 'default' : namespace;
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [showCreate, setShowCreate] = useState(false);
  const [name, setName] = useState('');
  const [nameError, setNameError] = useState<string | null>(null);
  const [labelsInput, setLabelsInput] = useState('');
  const [deleteTarget, setDeleteTarget] = useState<ServiceAccountItem | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);

  const { data, isLoading, isError, error } = useQuery({
    queryKey: ['serviceaccounts', effectiveNs],
    queryFn: () => api.listServiceAccounts(effectiveNs),
    enabled: !!effectiveNs,
  });

  const createMutation = useMutation({
    mutationFn: (payload: { name: string; labels?: Record<string, string> }) =>
      api.createServiceAccount(effectiveNs, payload),
    onSuccess: (created) => {
      queryClient.invalidateQueries({ queryKey: ['serviceaccounts', effectiveNs] });
      addToast(`Service account ${created.name} created`, 'success');
      setShowCreate(false);
      setName('');
      setLabelsInput('');
      setNameError(null);
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (saName: string) => api.deleteServiceAccount(effectiveNs, saName),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['serviceaccounts', effectiveNs] });
      addToast(`Service account ${deleteTarget?.name} deleted`, 'success');
      setDeleteTarget(null);
      setDeleteError(null);
    },
    onError: (err: any) => {
      setDeleteError(err?.message || 'Failed to delete service account.');
    },
  });

  const handleCreate = (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || trimmed.length > 63 || !DNS1123_REGEX.test(trimmed)) {
      setNameError('Name must be a valid DNS-1123 label (lowercase alphanumeric or "-", max 63 chars).');
      return;
    }
    setNameError(null);
    const labels: Record<string, string> = {};
    labelsInput
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean)
      .forEach((pair) => {
        const [k, ...rest] = pair.split('=');
        if (k && rest.length > 0) labels[k.trim()] = rest.join('=').trim();
      });

    createMutation.mutate({
      name: trimmed,
      ...(Object.keys(labels).length > 0 ? { labels } : {}),
    });
  };

  const serviceAccounts = data?.serviceAccounts || [];

  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between">
        <div>
          <h1 className="font-display text-2xl font-bold text-stone-900 dark:text-stone-100">
            Service Accounts
          </h1>
          <p className="text-sm text-stone-400 mt-0.5">
            Kubernetes service accounts in namespace <span className="font-mono">{effectiveNs}</span>
          </p>
        </div>
        <button
          type="button"
          onClick={() => setShowCreate((v) => !v)}
          className="px-4 py-2 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors"
        >
          Create Service Account
        </button>
      </div>

      {showCreate && (
        <form
          onSubmit={handleCreate}
          className="bg-white dark:bg-stone-900 rounded-xl border border-stone-200 dark:border-stone-700 p-5 space-y-4 max-w-xl"
        >
          <h2 className="text-sm font-display font-semibold text-stone-800 dark:text-stone-100">
            New Service Account
          </h2>
          <div>
            <label htmlFor="sa-name" className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
              Name
            </label>
            <input
              id="sa-name"
              type="text"
              value={name}
              onChange={(e) => {
                setName(e.target.value);
                if (nameError) setNameError(null);
              }}
              placeholder="e.g. agent-runner"
              className={`block w-full px-3 py-2 rounded-lg border shadow-sm text-sm font-mono ${
                nameError ? 'border-red-500' : 'border-stone-200 dark:border-stone-700'
              }`}
            />
            {nameError && <p className="mt-1 text-xs text-red-600">{nameError}</p>}
          </div>
          <div>
            <label htmlFor="sa-labels" className="block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">
              Labels <span className="normal-case tracking-normal text-stone-300">(optional, key=value)</span>
            </label>
            <input
              id="sa-labels"
              type="text"
              value={labelsInput}
              onChange={(e) => setLabelsInput(e.target.value)}
              placeholder="team=platform, env=prod"
              className="block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 shadow-sm text-sm font-mono"
            />
          </div>
          {createMutation.isError && (
            <p className="text-xs text-red-600">{(createMutation.error as Error).message}</p>
          )}
          <div className="flex justify-end gap-2">
            <button
              type="button"
              onClick={() => setShowCreate(false)}
              className="px-3 py-1.5 text-xs font-medium text-stone-600 bg-white border border-stone-200 rounded-lg"
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={createMutation.isPending}
              className="px-4 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40"
            >
              {createMutation.isPending ? 'Creating...' : 'Create'}
            </button>
          </div>
        </form>
      )}

      {deleteError && (
        <div className="bg-red-50 border border-red-200 rounded-lg p-3 text-sm text-red-700">
          {deleteError}
        </div>
      )}

      {isLoading ? (
        <div className="text-sm text-stone-400">Loading service accounts...</div>
      ) : isError ? (
        <div className="text-sm text-red-600">{(error as Error).message}</div>
      ) : serviceAccounts.length === 0 ? (
        <EmptyState
          icon={
            <svg className="w-6 h-6" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5">
              <path d="M16 7a4 4 0 11-8 0 4 4 0 018 0zM12 14a7 7 0 00-7 7h14a7 7 0 00-7-7z" />
            </svg>
          }
          title="No service accounts"
          description="Create a service account to assign custom Kubernetes permissions to agents."
        />
      ) : (
        <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card overflow-hidden">
          <table className="min-w-full divide-y divide-stone-100 dark:divide-stone-800">
            <thead className="bg-stone-50/60 dark:bg-stone-800/60">
              <tr>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">Name</th>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">Age</th>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">Labels</th>
                <th className="px-5 py-3 text-left text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">Used by</th>
                <th className="px-5 py-3 text-right text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-stone-100 dark:divide-stone-800">
              {serviceAccounts.map((sa) => (
                <tr key={sa.name} className="hover:bg-stone-50/60 dark:hover:bg-stone-800/40">
                  <td className="px-5 py-3.5 text-sm font-mono font-medium text-stone-800 dark:text-stone-100">
                    {sa.name}
                  </td>
                  <td className="px-5 py-3.5 text-sm text-stone-500">
                    {sa.createdAt ? <TimeAgo date={sa.createdAt} /> : '—'}
                  </td>
                  <td className="px-5 py-3.5 text-xs font-mono text-stone-500">
                    {sa.labels && Object.keys(sa.labels).length > 0
                      ? Object.entries(sa.labels).map(([k, v]) => `${k}=${v}`).join(', ')
                      : '—'}
                  </td>
                  <td className="px-5 py-3.5 text-xs text-stone-600 dark:text-stone-300">
                    {sa.usedBy && sa.usedBy.length > 0
                      ? sa.usedBy.map((u) => `${u.kind}/${u.name}`).join(', ')
                      : '—'}
                  </td>
                  <td className="px-5 py-3.5 text-right">
                    <button
                      type="button"
                      onClick={() => {
                        setDeleteError(null);
                        setDeleteTarget(sa);
                      }}
                      className="text-xs font-medium text-red-600 hover:text-red-700"
                    >
                      Delete
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <ConfirmDialog
        open={!!deleteTarget}
        onCancel={() => setDeleteTarget(null)}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.name);
        }}
        title="Delete Service Account"
        message={`Are you sure you want to delete service account "${deleteTarget?.name}"?`}
        confirmLabel="Delete"
        variant="danger"
      />
    </div>
  );
}
