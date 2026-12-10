import React, { useState, useMemo } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useQuery, useMutation } from '@tanstack/react-query';
import api from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import Breadcrumbs from '../components/Breadcrumbs';
import Select from '../components/Select';

interface CreatedTeam {
  metadata?: { name?: string; namespace?: string };
  name?: string;
  namespace?: string;
}

function TeamCreatePage() {
  const navigate = useNavigate();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const [name, setName] = useState('');
  const [selectedNamespace, setSelectedNamespace] = useState(isAllNamespaces ? '' : globalNamespace);
  const [displayName, setDisplayName] = useState('');
  const [description, setDescription] = useState('');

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
    mutationFn: (data: { name: string; displayName?: string; description?: string }) =>
      api.createTeam(namespace, data),
    onSuccess: (created) => {
      const team = created as CreatedTeam;
      const teamName = team.metadata?.name || team.name || name;
      const teamNamespace = team.metadata?.namespace || namespace;
      addToast(`Team "${teamName}" created successfully`, 'success');
      navigate(`/teams/${teamNamespace}/${teamName}`);
    },
    onError: (err: Error) => {
      addToast(`Failed to create team: ${err.message}`, 'error');
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();

    const data: { name: string; displayName?: string; description?: string } = { name };
    if (displayName.trim()) data.displayName = displayName.trim();
    if (description.trim()) data.description = description.trim();

    createMutation.mutate(data);
  };

  const isValid = Boolean(selectedNamespace && name);
  const missingReason = !selectedNamespace
    ? 'Select a namespace'
    : !name
      ? 'Enter a team name'
      : '';

  const labelClass = 'block text-[11px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5';
  const inputClass = 'block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-300 dark:placeholder:text-stone-400';

  return (
    <div className="animate-fade-in">
      <Breadcrumbs items={[
        { label: 'Teams', to: '/teams' },
        { label: 'Create Team' },
      ]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card max-w-3xl">
        <div className="px-6 py-5 border-b border-stone-100">
          <h2 className="font-display text-xl font-bold text-stone-900">Create Team</h2>
          <p className="text-sm text-stone-400 mt-0.5">Group Agents into a team so they can collaborate on shared work</p>
        </div>

        <form onSubmit={handleSubmit} className="px-6 py-5 space-y-6">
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

          {/* Name & Display Name */}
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
                placeholder="my-team"
                className={inputClass}
              />
            </div>
            <div>
              <label htmlFor="displayName" className={labelClass}>
                Display Name
              </label>
              <input
                type="text"
                id="displayName"
                value={displayName}
                onChange={(e) => setDisplayName(e.target.value)}
                placeholder="My Team"
                className={inputClass}
              />
            </div>
          </div>

          {/* Description */}
          <div>
            <label htmlFor="description" className={labelClass}>
              Description
            </label>
            <textarea
              id="description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={4}
              placeholder="What does this team work on?"
              className={inputClass}
            />
          </div>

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
                to="/teams"
                className="px-4 py-2.5 text-sm font-medium text-stone-600 bg-white shadow-ring rounded-lg hover:shadow-card transition-all"
              >
                Cancel
              </Link>
              <button
                type="submit"
                disabled={createMutation.isPending}
                className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 disabled:cursor-not-allowed transition-colors"
              >
                {createMutation.isPending ? 'Creating...' : 'Create Team'}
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

export default TeamCreatePage;
