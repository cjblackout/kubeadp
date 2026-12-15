import React, { useState, useMemo } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useQuery, useMutation } from '@tanstack/react-query';
import api, { CreateProjectRequest, ProjectSpec } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import { useNamespace } from '../contexts/NamespaceContext';
import Breadcrumbs from '../components/Breadcrumbs';
import Select from '../components/Select';
import ProjectSpecForm, {
  cleanProjectSpec,
  inputClass,
  labelClass,
  validateProjectSpec,
} from '../components/ProjectSpecForm';

function ProjectCreatePage() {
  const navigate = useNavigate();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const [name, setName] = useState('');
  const [selectedNamespace, setSelectedNamespace] = useState(isAllNamespaces ? '' : globalNamespace);
  const [spec, setSpec] = useState<ProjectSpec>({});
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [openDrafts, setOpenDrafts] = useState<string[]>([]);

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
  });

  const namespaces = useMemo(() => namespacesData?.namespaces || [], [namespacesData]);
  const namespace = selectedNamespace;

  const createMutation = useMutation({
    mutationFn: (data: CreateProjectRequest) => api.createProject(namespace, data),
    onSuccess: (proj) => {
      addToast(`Project "${proj.name}" created successfully`, 'success');
      navigate(`/projects/${namespace}/${proj.name}`);
    },
    onError: (err: Error) => {
      addToast(`Failed to create project: ${err.message}`, 'error');
    },
  });

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    if (openDrafts.length > 0) {
      setValidationErrors(
        openDrafts.map((label) => `You have an unfinished ${label} entry. Add or cancel it before creating the project.`),
      );
      return;
    }
    const errs = validateProjectSpec(spec);
    if (errs.length > 0) {
      setValidationErrors(errs);
      return;
    }
    setValidationErrors([]);
    const cleaned = cleanProjectSpec(spec);
    createMutation.mutate({ name, ...cleaned });
  };

  const isValid = Boolean(selectedNamespace && name);
  const missingReason = !selectedNamespace
    ? 'Select a namespace'
    : !name
      ? 'Enter a project name'
      : '';

  return (
    <div className="animate-fade-in">
      <Breadcrumbs
        items={[
          { label: 'Projects', to: '/projects' },
          { label: 'New Project' },
        ]}
      />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card max-w-4xl">
        <div className="px-6 py-5 border-b border-stone-100">
          <h2 className="font-display text-xl font-bold text-stone-900">
            New Project
          </h2>
          <p className="text-sm text-stone-500 mt-0.5">
            Group repositories, contexts, skills, plugins and credentials under one named project.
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
                placeholder="my-project"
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
                placeholder="My Project"
                className={inputClass}
              />
            </div>
          </div>

          <ProjectSpecForm
            value={spec}
            onChange={setSpec}
            showDisplayName={false}
            onDraftChange={setOpenDrafts}
          />

          {validationErrors.length > 0 && (
            <div className="bg-red-50 border border-red-200 rounded-lg p-4 space-y-1">
              {validationErrors.map((err, i) => (
                <p key={i} className="text-red-700 text-sm">
                  {err}
                </p>
              ))}
            </div>
          )}

          {createMutation.isError && (
            <div className="bg-red-50 border border-red-200 rounded-lg p-4">
              <p className="text-red-700 text-sm">
                {(createMutation.error as Error).message}
              </p>
            </div>
          )}

          <div className="pt-2 border-t border-stone-100">
            <div className="flex justify-end items-center space-x-3">
              {!isValid && (
                <span className="text-xs text-red-600">
                  Required fields are missing
                </span>
              )}
              <Link
                to="/projects"
                className="px-4 py-2.5 text-sm font-medium text-stone-600 bg-white shadow-ring rounded-lg hover:shadow-card transition-all"
              >
                Cancel
              </Link>
              <button
                type="submit"
                disabled={createMutation.isPending}
                className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 disabled:cursor-not-allowed transition-colors"
              >
                {createMutation.isPending ? 'Creating...' : 'Create Project'}
              </button>
            </div>
            {!isValid && !createMutation.isPending && missingReason && (
              <p className="text-xs text-stone-500 text-right mt-1.5">
                {missingReason}
              </p>
            )}
          </div>
        </form>
      </div>
    </div>
  );
}

export default ProjectCreatePage;
