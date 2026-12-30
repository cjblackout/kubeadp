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
import FormShell, { openFields, type FormSectionConfig } from './FormShell';
import Select from './Select';
import NamespaceField from './NamespaceField';
import FormField from './FormField';
import { nameError } from './NameField';
import { invalidClass, monoInputClass } from '../lib/formStyles';
import RulesEditor from './RulesEditor';
import ConfirmDialog from './ConfirmDialog';
import { RoleRuleRows } from './RoleRuleRows';
import Checkbox from './Checkbox';
import { KUBEADP_ROLE_LABEL_SELECTOR } from '../utils/roleRoutes';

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
  const { formNamespace } = useNamespace();

  const isEdit = mode === 'edit';
  const isSystem = isEdit && initial?.system === true;

  const [name, setName] = useState(initial?.name ?? '');
  const [scope, setScope] = useState<'namespace' | 'cluster'>(initial?.scope ?? 'namespace');
  const [selectedNamespace, setSelectedNamespace] = useState(
    initial?.namespace || propNamespace || formNamespace,
  );
  const [availableForAccess, setAvailableForAccess] = useState(initial?.availableForAccess === true);
  // The full ordered rule list. Every rule stays at its original position:
  // non-resource-URL rules are rendered read-only in place, so saving a freshly
  // opened role sends the rules back in the exact order they were read.
  const [rules, setRules] = useState<RolePolicyRule[]>(() => [...(initial?.rules ?? [])]);
  const [showValidation, setShowValidation] = useState(false);
  const [pendingWarnings, setPendingWarnings] = useState<string[] | null>(null);

  // A ClusterRole's aggregationRule sits at the top level of the raw object
  // (not under `spec`). Aggregated roles are read-only for their rules, while
  // the "available for access" switch stays editable.
  const isAggregated =
    isEdit &&
    scope === 'cluster' &&
    (initial?.object as { aggregationRule?: unknown } | undefined)?.aggregationRule != null;

  const rulesReadOnly = isAggregated;


  const discoveryNs = scope === 'namespace' ? selectedNamespace || 'default' : formNamespace;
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
    if (JSON.stringify(finalRules) !== JSON.stringify(initial.rules)) list.push(`Rules: ${initial.rules.length} → ${finalRules.length} ${finalRules.length === 1 ? 'entry' : 'entries'}`);
    if (availableForAccess !== initial.availableForAccess) list.push(`Sessions, jobs and cron jobs can get this role: ${initial.availableForAccess ? 'on' : 'off'} → ${availableForAccess ? 'on' : 'off'}`);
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

  const errors: Record<string, string> = {};
  if (!isEdit && !name.trim()) errors.name = 'Name is required.';
  // A role name may contain dots: "app.reader".
  else if (!isEdit && name.split('.').some((part) => !part || nameError(part))) {
    errors.name = 'Lowercase letters, digits, hyphens and dots only.';
  }
  if (!isEdit && rules.length === 0) errors.rules = 'At least one rule is required.';
  const shown: Record<string, string> = showValidation ? errors : {};

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    setShowValidation(true);
    if (Object.keys(errors).length > 0) return;
    // The confirmation only guards a change to the privileged rules (or a new
    // role): re-saving a role whose rules already granted these privileges
    // (for example after only the availability switch changed) must not
    // re-ask.
    const warnings = computePrivilegeWarnings(finalRules, scope === 'cluster');
    const rulesChanged =
      !isEdit || JSON.stringify(finalRules) !== JSON.stringify(initial?.rules ?? []);
    if (warnings.length > 0 && rulesChanged) {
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
        breadcrumbs={[{ label: 'Roles', to: '/roles' }, { label: initial.name }]}
        sections={[
          {
            id: 'section-system',
            title: 'System Role',
            description: 'This role is managed by the cluster and is read-only.',
            render: () => (
              <div className="border border-stone-200 rounded-lg p-2">
                <RoleRuleRows rules={initial.rules} />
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
      title: 'Role',
      description: 'Name and scope.',
      hasError: !!shown.name,
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <FormField
              id="role-name"
              label="Name"
              required={!isEdit}
              error={shown.name}
              hint={isEdit ? 'Immutable after creation.' : 'Lowercase letters, digits and hyphens. Immutable after creation.'}
              className="sm:col-span-2"
            >
              <input
                type="text"
                id="role-name"
                value={name}
                disabled={isEdit}
                onChange={(e) => setName(e.target.value.toLowerCase().replace(/\s+/g, '-'))}
                placeholder="log-reader"
                className={shown.name ? `${monoInputClass} ${invalidClass}` : monoInputClass}
              />
            </FormField>
            <FormField
              id="role-scope"
              label="Scope"
              hint={
                isEdit
                  ? 'Immutable after creation.'
                  : scope === 'cluster'
                    ? 'ClusterRole. A binding can restrict it to one namespace.'
                    : 'Role in the selected namespace.'
              }
            >
              <Select
                id="role-scope"
                value={scope}
                onChange={(v) => setScope(v as typeof scope)}
                disabled={isEdit}
                options={[
                  { value: 'namespace', label: 'Namespaced' },
                  { value: 'cluster', label: 'Cluster-Wide' },
                ]}
              />
            </FormField>
            {scope === 'namespace' && (
              <NamespaceField id="role-namespace" value={selectedNamespace} onChange={setSelectedNamespace} isEdit={isEdit} />
            )}
          </div>
          <FormField id="role-label" label="Label">
            <input
              type="text"
              id="role-label"
              value={KUBEADP_ROLE_LABEL_SELECTOR}
              readOnly
              disabled
              className={monoInputClass}
            />
          </FormField>
          <Checkbox
            checked={availableForAccess}
            disabled={!canToggleAvailable}
            onChange={setAvailableForAccess}
            label="Assignable to Sessions, Jobs and Cron Jobs"
            hint={
              canToggleAvailable
                ? 'Listed in the Access section of their forms.'
                : 'Set outside the console. It cannot be changed here.'
            }
          />
        </div>
      ),
    },
    {
      id: 'section-rules',
      title: 'Rules',
      description: isAggregated ? undefined : 'Permissions granted by the role.',
      defaultOpen: true,
      hasError: !!shown.rules,
      render: () => (
        <div className="space-y-4" id="role-rules" tabIndex={-1}>
          {isAggregated && (
            <p className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800">
              Aggregated from other roles. The rules are read-only.
            </p>
          )}
          {shown.rules && (
            <p role="alert" className="text-sm text-red-600 dark:text-red-400">
              {shown.rules}
            </p>
          )}
          <RulesEditor
            idPrefix="role-form-rules"
            rules={rules}
            onChange={(next) => setRules(next)}
            discoveryGroups={discovery?.groups ?? []}
            readOnly={rulesReadOnly}
          />
        </div>
      ),
    },
  ];

  const breadcrumbs = isEdit && initial
    ? [
        { label: 'Roles', to: '/roles' },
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
        breadcrumbs={breadcrumbs}
        sections={sections}
        onSubmit={handleSubmit}
        onCancel={onCancel}
        submitLabel={isEdit ? 'Save Changes' : 'Create'}
        isSubmitting={mutation.isPending}
        isDirty={isDirty}
        changes={changes}
        subtitle="Kubernetes permissions for sessions, jobs and cron jobs."
        open={openFields(errors, { name: ['role-name', 'Name'], rules: ['role-rules', 'Rules'] })}
        formError={mutation.error && !isConflictError(mutation.error) ? mutation.error.message : null}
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
