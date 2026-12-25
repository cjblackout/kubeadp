// Copyright Contributors to the kubeadp project
import { useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  isConflictError,
  type RoleItem,
  type RolePolicyRule,
  type RoleRequest,
} from '../api/client';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import FormShell, { type FormSectionConfig } from './FormShell';
import Select from './Select';
import { inputClass, labelClass } from './ProjectSpecForm';
import RulesEditor from './RulesEditor';
import ConfirmDialog from './ConfirmDialog';
import { RoleRuleRows } from './RoleRuleRows';

export interface RoleFormProps {
  mode: 'create' | 'edit';
  initial?: RoleItem;
  /** For create: preselected namespace (e.g. from the console namespace). */
  namespace?: string;
  onSuccess: (item: RoleItem) => void;
  onCancel: () => void;
  /** Called when an edit is rejected because the role changed meanwhile (409). */
  onConflict?: () => void;
}

const readOnlyClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-stone-50 text-sm text-stone-500 font-mono cursor-not-allowed';

function computePrivilegeWarnings(rules: RolePolicyRule[], isCluster: boolean): string[] {
  const w: string[] = [];
  for (const r of rules) {
    const verbs = r.verbs ?? [];
    const resources = r.resources ?? [];
    if (verbs.includes('*')) w.push('A rule grants every verb (*).');
    if (resources.includes('*')) w.push('A rule applies to every resource (*).');
    for (const v of ['escalate', 'bind', 'impersonate']) {
      if (verbs.includes(v)) w.push(`A rule grants the "${v}" verb.`);
    }
    if (isCluster && resources.includes('secrets')) {
      const reads = verbs.includes('*') || ['get', 'list', 'watch'].some((v) => verbs.includes(v));
      if (reads) w.push('A rule can read Secrets cluster-wide.');
    }
  }
  return Array.from(new Set(w));
}

export default function RoleForm({ mode, initial, namespace: propNamespace, onSuccess, onCancel, onConflict }: RoleFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const { namespace: globalNamespace, isAllNamespaces } = useNamespace();

  const isEdit = mode === 'edit';
  const isSystem = isEdit && initial?.system === true;

  const [name, setName] = useState(initial?.name ?? '');
  const [scope, setScope] = useState<'namespace' | 'cluster'>(initial?.scope ?? 'namespace');
  const [selectedNamespace, setSelectedNamespace] = useState(
    initial?.namespace || propNamespace || (isAllNamespaces ? 'default' : globalNamespace || 'default'),
  );
  const [availableForAccess, setAvailableForAccess] = useState(initial?.availableForAccess === true);
  // The full ordered rule list. Every rule stays at its original position:
  // non-resource-URL rules are rendered read-only in place, so saving a freshly
  // opened role sends the rules back in the exact order they were read.
  const [rules, setRules] = useState<RolePolicyRule[]>(() => [...(initial?.rules ?? [])]);
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [pendingWarnings, setPendingWarnings] = useState<string[] | null>(null);

  // A ClusterRole's aggregationRule sits at the top level of the raw object
  // (not under `spec`). Aggregated roles are read-only for their rules, while
  // the "available for access" switch stays editable.
  const isAggregated =
    isEdit &&
    scope === 'cluster' &&
    (initial?.object as { aggregationRule?: unknown } | undefined)?.aggregationRule != null;

  const rulesReadOnly = isAggregated;

  const { data: namespacesData } = useQuery({
    queryKey: ['namespaces'],
    queryFn: () => api.getNamespaces(),
    enabled: !isEdit,
  });
  const namespaces = useMemo(() => namespacesData?.namespaces || [], [namespacesData]);

  const discoveryNs = scope === 'namespace' ? selectedNamespace || 'default' : globalNamespace || 'default';
  const { data: discovery } = useQuery({
    queryKey: ['access-discovery', discoveryNs],
    queryFn: () => api.getAccessDiscovery(discoveryNs),
  });

  const canToggleAvailable = !(isEdit && initial && initial.releasedHere === false && initial.availableForAccess === true);

  const finalRules = rules;

  const mutation = useMutation({
    mutationFn: (body: RoleRequest) => {
      if (isEdit && initial) {
        return initial.scope === 'cluster'
          ? api.updateClusterRole(initial.name, body)
          : api.updateRole(initial.namespace!, initial.name, body);
      }
      return scope === 'cluster' ? api.createClusterRole(body) : api.createRole(selectedNamespace, body);
    },
    onSuccess: (res) => {
      const created = res.item;
      queryClient.invalidateQueries({ queryKey: ['roles'] });
      queryClient.invalidateQueries({ queryKey: ['clusterroles'] });
      queryClient.invalidateQueries({ queryKey: ['role'] });
      if (res.warning) addToast(res.warning, 'info');
      addToast(
        isEdit ? `Role "${created.name}" updated` : `Role "${created.name}" created`,
        'success',
      );
      onSuccess(created);
    },
    onError: (e: Error) => {
      if (isConflictError(e)) {
        onConflict?.();
        return;
      }
      addToast(`Failed to ${isEdit ? 'update' : 'create'} role: ${e.message}`, 'error');
    },
  });

  const changes = useMemo(() => {
    if (!isEdit || !initial) return [];
    const list: string[] = [];
    if (JSON.stringify(finalRules) !== JSON.stringify(initial.rules)) list.push('Rules changed');
    if (availableForAccess !== initial.availableForAccess) list.push('Availability changed');
    return list;
  }, [isEdit, initial, finalRules, availableForAccess]);

  const isDirty = isEdit ? changes.length > 0 : Boolean(name || rules.length > 0 || availableForAccess);

  const doSubmit = () => {
    const body: RoleRequest = {
      name: isEdit ? initial!.name : name.trim(),
      rules: finalRules,
      availableForAccess,
      resourceVersion: isEdit ? initial!.resourceVersion : '',
    };
    mutation.mutate(body);
  };

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const errs: string[] = [];
    if (!isEdit && !name.trim()) errs.push('Enter a role name');
    if (scope === 'namespace' && !selectedNamespace) errs.push('Select a namespace');
    if (errs.length > 0) {
      setValidationErrors(errs);
      return;
    }
    setValidationErrors([]);
    const warnings = computePrivilegeWarnings(finalRules, scope === 'cluster');
    if (warnings.length > 0) {
      setPendingWarnings(warnings);
      return;
    }
    doSubmit();
  };

  if (isSystem && initial) {
    return (
      <FormShell
        kind="role"
        mode="edit"
        title={`Edit ${initial.name}`}
        subtitle="This role is read-only."
        breadcrumbs={[{ label: 'Roles', to: '/roles' }, { label: initial.name }]}
        sections={[
          {
            id: 'section-system',
            title: 'System Role',
            description: 'This role is managed by the cluster and cannot be edited from the console.',
            render: () => (
              <div className="space-y-4">
                <p className="text-sm text-stone-600">
                  "{initial.name}" is a system role. Its rules are managed by the cluster and are
                  read-only in the console.
                </p>
                <div className="border border-stone-200 rounded-lg p-2">
                  <RoleRuleRows rules={initial.rules} />
                </div>
              </div>
            ),
          },
        ]}
        onSubmit={(e) => e.preventDefault()}
        onCancel={onCancel}
        submitLabel="Close"
        isSubmitting={false}
        isDirty={false}
        changes={[]}
      />
    );
  }

  const sections: FormSectionConfig[] = [
    {
      id: 'section-identity',
      title: 'Identity',
      description: 'Name, scope, and namespace.',
      hasError: validationErrors.some((e) => e.includes('role name') || e.includes('namespace')),
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <div>
              <label htmlFor="role-name" className={labelClass}>
                Name {!isEdit && '*'}
              </label>
              {isEdit ? (
                <input type="text" id="role-name" value={name} readOnly disabled className={readOnlyClass} />
              ) : (
                <input
                  type="text"
                  id="role-name"
                  value={name}
                  onChange={(e) => {
                    const sanitized = e.target.value
                      .toLowerCase()
                      .replace(/\s+/g, '-')
                      .replace(/[^a-z0-9\-.]/g, '');
                    setName(sanitized);
                  }}
                  required
                  placeholder="editor"
                  className={inputClass}
                />
              )}
              {isEdit && <p className="mt-1 text-xs text-stone-400">Immutable after creation.</p>}
            </div>
            <div>
              <span className={labelClass}>Scope</span>
              <div className="flex gap-4 mt-2">
                {(['namespace', 'cluster'] as const).map((s) => (
                  <label key={s} className="inline-flex items-center gap-2 text-sm text-stone-700">
                    <input
                      type="radio"
                      name="role-scope"
                      value={s}
                      checked={scope === s}
                      disabled={isEdit}
                      onChange={() => setScope(s)}
                      className="text-brand-600 focus:ring-brand-500"
                    />
                    {s === 'namespace' ? 'Namespace' : 'Cluster'}
                  </label>
                ))}
              </div>
              {isEdit && <p className="mt-1 text-xs text-stone-400">Scope cannot be changed after creation.</p>}
            </div>
          </div>

          {scope === 'namespace' && (
            <div>
              <label htmlFor="role-namespace" className={labelClass}>Namespace</label>
              {isEdit || !isAllNamespaces || namespaces.length === 0 ? (
                <input type="text" id="role-namespace" value={isEdit ? initial?.namespace ?? '' : selectedNamespace} readOnly disabled className={readOnlyClass} />
              ) : (
                <Select
                  id="role-namespace"
                  value={selectedNamespace}
                  onChange={setSelectedNamespace}
                  options={namespaces.map((ns) => ({ value: ns, label: ns }))}
                  placeholder="Select namespace..."
                  required
                />
              )}
            </div>
          )}
        </div>
      ),
    },
    {
      id: 'section-rules',
      title: 'Rules',
      description: 'What this role allows, grouped by API group, resource, and verb.',
      hasError: false,
      render: () => (
        <div className="space-y-4">
          {isAggregated && (
            <div className="bg-amber-50 border border-amber-200 rounded-lg p-4">
              <p className="text-sm text-amber-800">
                This Cluster Role aggregates its rules from the control plane. Its rules cannot be
                edited here and are shown for reference only.
              </p>
            </div>
          )}
          <RulesEditor
            idPrefix="role-form-rules"
            title={isAggregated ? 'Rules (read-only)' : 'Rules'}
            rules={rules}
            onChange={(next) => setRules(next)}
            discoveryGroups={discovery?.groups ?? []}
            readOnly={rulesReadOnly}
          />
        </div>
      ),
    },
    {
      id: 'section-available',
      title: 'Available for Access',
      description: 'Let sessions, jobs and cron jobs request this role.',
      hasError: false,
      render: () => (
        <div className="space-y-2">
          <label className="inline-flex items-center gap-3">
            <input
              type="checkbox"
              checked={availableForAccess}
              disabled={!canToggleAvailable}
              onChange={(e) => setAvailableForAccess(e.target.checked)}
              className="text-brand-600 focus:ring-brand-500"
            />
            <span className="text-sm font-medium text-stone-700">Available for access</span>
          </label>
          {!canToggleAvailable && (
            <p className="text-xs text-amber-700">
              This release was created outside the console and cannot be removed here.
            </p>
          )}
        </div>
      ),
    },
  ];

  const breadcrumbs = isEdit && initial
    ? [
        { label: 'Roles', to: '/roles' },
        ...(initial.scope === 'cluster' ? [] : [{ label: initial.namespace || globalNamespace, isNamespace: true }]),
        { label: initial.name, to: initial.scope === 'cluster' ? `/roles/cluster/${initial.name}` : `/roles/${initial.namespace}/${initial.name}` },
        { label: 'Edit' },
      ]
    : [{ label: 'Roles', to: '/roles' }, { label: 'New Role' }];

  return (
    <>
      <FormShell
        kind="role"
        mode={mode}
        title={isEdit && initial ? `Edit ${initial.name}` : 'New Role'}
        subtitle="A role defines what sessions, jobs and cron jobs may do when granted access to it."
        breadcrumbs={breadcrumbs}
        sections={sections}
        onSubmit={handleSubmit}
        onCancel={onCancel}
        submitLabel={isEdit ? 'Save Changes' : 'Create Role'}
        isSubmitting={mutation.isPending}
        isDirty={isDirty}
        changes={changes}
        validationSummary={validationErrors}
      />
      <ConfirmDialog
        open={pendingWarnings !== null}
        title="Confirm Privileged Rules"
        variant="warning"
        confirmLabel="Save Anyway"
        message={
          <div className="space-y-2">
            <p>This role grants elevated privileges:</p>
            <ul className="list-disc pl-5 space-y-1 text-sm">
              {(pendingWarnings ?? []).map((w, i) => (
                <li key={i}>{w}</li>
              ))}
            </ul>
          </div>
        }
        onConfirm={() => {
          setPendingWarnings(null);
          doSubmit();
        }}
        onCancel={() => setPendingWarnings(null)}
      />
    </>
  );
}
