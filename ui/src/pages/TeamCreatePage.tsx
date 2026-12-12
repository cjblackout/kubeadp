import React, { useState, useMemo } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useQuery, useMutation } from '@tanstack/react-query';
import api, { CreateTeamRequest, TeamSpec } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import Breadcrumbs from '../components/Breadcrumbs';
import Select from '../components/Select';
import { inputClass, labelClass } from '../components/ProjectSpecForm';
import TeamSpecForm, { cleanTeamSpec, validateTeamSpec } from '../components/TeamSpecForm';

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
  const [spec, setSpec] = useState<TeamSpec>({});
  const [validationErrors, setValidationErrors] = useState<string[]>([]);

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
  });

  const namespaces = useMemo(() => namespacesData?.namespaces || [], [namespacesData]);
  const namespace = selectedNamespace;

  const { data: templatesData } = useQuery({
    queryKey: ['agent-templates', namespace],
    queryFn: () => api.listAgentTemplates(namespace, { limit: 100 }),
    enabled: Boolean(namespace),
  });

  const templateOptions = useMemo(
    () => (templatesData?.templates || []).map((t) => t.name),
    [templatesData]
  );

  const createMutation = useMutation({
    mutationFn: (data: CreateTeamRequest) => api.createTeam(namespace, data),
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
    const errs = validateTeamSpec(spec);
    if (errs.length > 0) {
      setValidationErrors(errs);
      return;
    }
    setValidationErrors([]);
    const cleaned = cleanTeamSpec(spec);
    createMutation.mutate({ name, ...cleaned });
  };

  const isValid = Boolean(selectedNamespace && name);
  const missingReason = !selectedNamespace
    ? 'Select a namespace'
    : !name
      ? 'Enter a team name'
      : '';

  return (
    <div className="animate-fade-in">
      <Breadcrumbs
        items={[
          { label: 'Teams', to: '/teams' },
          { label: 'New Team' },
        ]}
      />

      <div className="bg-white dark:bg-stone-900 rounded-xl border border-stone-100 dark:border-stone-800 overflow-hidden shadow-card max-w-4xl">
        <div className="px-6 py-5 border-b border-stone-100 dark:border-stone-800">
          <h2 className="font-display text-xl font-bold text-stone-900 dark:text-stone-100">
            New Team
          </h2>
          <p className="text-sm text-stone-500 dark:text-stone-400 mt-0.5">
            Group Agents into a team with shared A2A policies, defaults and quota windows.
          </p>
        </div>

        <form onSubmit={handleSubmit} className="px-6 py-5 space-y-6">
          {isAllNamespaces && namespaces.length > 0 && (
            <div>
              <label htmlFor="namespace" className={labelClass}>
                Namespace
              </label>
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

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="name" className={labelClass}>
                Name *
              </label>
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
                value={spec.displayName || ''}
                onChange={(e) => setSpec({ ...spec, displayName: e.target.value })}
                placeholder="My Team"
                className={inputClass}
              />
            </div>
          </div>

          <TeamSpecForm
            value={spec}
            onChange={setSpec}
            showDisplayName={false}
            templateOptions={templateOptions}
          />

          {validationErrors.length > 0 && (
            <div className="bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-lg p-4 space-y-1">
              {validationErrors.map((err, i) => (
                <p key={i} className="text-red-700 dark:text-red-300 text-sm">
                  {err}
                </p>
              ))}
            </div>
          )}

          {createMutation.isError && (
            <div className="bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-lg p-4">
              <p className="text-red-700 dark:text-red-300 text-sm">
                {(createMutation.error as Error).message}
              </p>
            </div>
          )}

          <div className="pt-2 border-t border-stone-100 dark:border-stone-800">
            <div className="flex justify-end items-center space-x-3">
              {!isValid && (
                <span className="text-xs text-red-600 dark:text-red-400">
                  Required fields are missing
                </span>
              )}
              <Link
                to="/teams"
                className="px-4 py-2.5 text-sm font-medium text-stone-600 dark:text-stone-300 bg-white dark:bg-stone-800 shadow-ring rounded-lg hover:shadow-card transition-all"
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
              <p className="text-xs text-stone-500 dark:text-stone-400 text-right mt-1.5">
                {missingReason}
              </p>
            )}
          </div>
        </form>
      </div>
    </div>
  );
}

export default TeamCreatePage;
