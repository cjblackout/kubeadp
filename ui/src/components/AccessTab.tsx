import React, { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  api,
  ApiError,
  type AccessBinding,
  type AccessBindingState,
  type AccessRoleRef,
  type AccessRule,
  type AccessSpec,
  type AccessStatus,
} from '../api/client';
import ConfirmDialog from './ConfirmDialog';
import CopyButton from './CopyButton';
import EmptyState from './EmptyState';
import { ErrorState } from './ErrorState';
import {
  AccessEditor,
  formatPolicyRulesSummary,
  hasHighPrivilegeChanges,
} from './AccessEditor';

export type AccessOwnerKind = 'agents' | 'agentsessions' | 'jobs';

export interface AccessTabProps {
  ownerKind: AccessOwnerKind;
  namespace: string;
  name: string;
  access?: AccessSpec;
  accessStatus?: AccessStatus;
  generation?: number;
  /** True when the owning job has finished (Completed or Failed). */
  finished?: boolean;
  /** Optional callback after a successful save or reload. */
  onUpdated?: () => void;
}

const STATE_STYLES: Record<AccessBindingState, { dot: string; text: string; label: string }> = {
  granted: { dot: 'bg-emerald-500', text: 'text-emerald-700', label: 'Granted' },
  pending: { dot: 'bg-amber-500', text: 'text-amber-700', label: 'Pending' },
  refused: { dot: 'bg-red-500', text: 'text-red-700', label: 'Refused' },
};

function BindingStateIndicator({ state, reason }: { state: AccessBindingState; reason?: string }) {
  const style = STATE_STYLES[state];
  return (
    <div>
      <span className={`inline-flex items-center text-xs font-medium ${style.text}`}>
        <span className={`mr-1.5 inline-flex rounded-full h-1.5 w-1.5 ${style.dot}`} />
        {style.label}
      </span>
      {reason && <p className="text-xs text-stone-500 mt-1 break-words">{reason}</p>}
    </div>
  );
}

function ShieldIcon() {
  return (
    <svg
      className="w-7 h-7 text-stone-400"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
    </svg>
  );
}

function findRoleBinding(
  bindings: AccessBinding[] | undefined,
  role: AccessRoleRef,
): AccessBinding | undefined {
  if (!bindings) return undefined;
  return bindings.find(
    (b) =>
      !b.name.startsWith('kubeadp-ao-') &&
      b.kind === role.kind &&
      b.name === role.name &&
      (b.namespace ?? '') === (role.namespace ?? ''),
  );
}

/**
 * The controller creates one deterministic Role/ClusterRole per own rule
 * (prefixed with "kubeadp-ao-") and appends one AccessBinding per rule to
 * status.bindings in the same order as spec.rules. Match each rule by consuming
 * the next unassigned binding with matching (kind, namespace).
 */
function matchRuleBindings(
  bindings: AccessBinding[] | undefined,
  rules: AccessRule[],
): Array<AccessBinding | undefined> {
  if (!bindings || rules.length === 0) return rules.map(() => undefined);
  const pool = bindings.filter((b) => b.name.startsWith('kubeadp-ao-'));
  const used = new Set<number>();

  return rules.map((rule) => {
    const expectedKind = rule.namespace ? 'Role' : 'ClusterRole';
    const expectedNs = rule.namespace ?? '';
    for (let i = 0; i < pool.length; i++) {
      if (used.has(i)) continue;
      const b = pool[i];
      if (b.kind === expectedKind && (b.namespace ?? '') === expectedNs) {
        used.add(i);
        return b;
      }
    }
    return undefined;
  });
}

function normalizeSpec(spec?: AccessSpec): AccessSpec {
  return {
    roles: spec?.roles ? spec.roles.map((r) => ({ ...r })) : [],
    rules: spec?.rules ? spec.rules.map((r) => ({ ...r })) : [],
  };
}

function specsEqual(a: AccessSpec, b: AccessSpec): boolean {
  return JSON.stringify(normalizeSpec(a)) === JSON.stringify(normalizeSpec(b));
}

function ownerWord(ownerKind: AccessOwnerKind): string {
  switch (ownerKind) {
    case 'agents':
      return 'agent';
    case 'agentsessions':
      return 'session';
    case 'jobs':
      return 'job';
  }
}

function ownerEffectText(ownerKind: AccessOwnerKind): string {
  switch (ownerKind) {
    case 'agents':
      return 'Changes take effect within a few seconds and apply to new API calls made by this agent. Sessions and jobs do not inherit these rights.';
    case 'agentsessions':
      return 'Changes take effect within a few seconds and apply to new API calls made by this session.';
    case 'jobs':
      return 'Changes take effect within a few seconds. A job waiting for access starts only after all entries are granted.';
  }
}

export function AccessTab({
  ownerKind,
  namespace,
  name,
  access,
  accessStatus,
  generation,
  finished = false,
  onUpdated,
}: AccessTabProps) {
  const queryClient = useQueryClient();
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState<AccessSpec>(() => normalizeSpec(access));
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [conflict, setConflict] = useState(false);
  const [confirmState, setConfirmState] = useState<{
    open: boolean;
    title: string;
    message: string;
    variant: 'warning' | 'danger';
  }>({ open: false, title: '', message: '', variant: 'warning' });

  const noun = ownerWord(ownerKind);

  useEffect(() => {
    if (!editing) {
      setDraft(normalizeSpec(access));
    }
  }, [access, editing]);

  const rolesQuery = useQuery({
    queryKey: ['access-roles', namespace, ownerKind, name],
    queryFn: () => api.getAccessRoles(namespace, { resource: ownerKind, name }),
    enabled: Boolean(namespace),
  });

  const discoveryQuery = useQuery({
    queryKey: ['access-discovery', namespace],
    queryFn: () => api.getAccessDiscovery(namespace),
    enabled: Boolean(namespace) && editing,
  });

  const saveMutation = useMutation({
    mutationFn: async (next: AccessSpec) => {
      const payload =
        (next.roles?.length ?? 0) === 0 && (next.rules?.length ?? 0) === 0
          ? null
          : next;
      const gen = generation ?? 0;
      switch (ownerKind) {
        case 'agents':
          return api.updateAgentAccess(namespace, name, payload, gen);
        case 'agentsessions':
          return api.updateSessionAccess(namespace, name, payload, gen);
        case 'jobs':
          return api.updateJobAccess(namespace, name, payload, gen);
      }
    },
    onSuccess: () => {
      setEditing(false);
      setErrorMessage(null);
      setConflict(false);
      const itemKey = ownerKind === 'agents' ? 'agent' : ownerKind === 'jobs' ? 'job' : 'session';
      queryClient.invalidateQueries({ queryKey: [itemKey, namespace, name] });
      queryClient.invalidateQueries({ queryKey: [ownerKind === 'agents' ? 'agents' : ownerKind === 'jobs' ? 'jobs' : 'sessions'] });
      onUpdated?.();
    },
    onError: (err: unknown) => {
      if (err instanceof ApiError && err.status === 409) {
        setConflict(true);
        setErrorMessage(
          `This ${noun} was changed by someone else. Your changes were not saved so nothing was overwritten. Reload to see the latest version.`,
        );
        return;
      }
      const message = err instanceof Error ? err.message : 'Unable to save access settings.';
      setErrorMessage(message);
    },
  });

  const canUpdate = rolesQuery.data?.canUpdate !== false;
  const readOnlyReason = useMemo(() => {
    if (finished) {
      return 'This job has finished, so its access settings are read-only.';
    }
    if (!canUpdate) {
      return `You do not have permission to change access settings for this ${noun}.`;
    }
    return null;
  }, [finished, canUpdate, noun]);

  const isDirty = useMemo(
    () => !specsEqual(draft, normalizeSpec(access)),
    [draft, access],
  );

  const preSaveWarnings = useMemo(() => {
    const warnings: string[] = [];
    const rolesData = rolesQuery.data;
    if (!rolesData) return warnings;
    if (!rolesData.operatorGrantAny && (draft.rules?.length ?? 0) > 0) {
      warnings.push(
        'The operator does not allow custom rules. Remove them or ask a cluster administrator to enable custom rules.',
      );
    } else if ((draft.rules?.length ?? 0) > 0) {
      const hasNamespaced = draft.rules?.some((r) => Boolean(r.namespace));
      const hasCluster = draft.rules?.some((r) => !r.namespace);
      if (hasNamespaced && !rolesData.canEscalateRole) {
        warnings.push('You lack permission to create namespaced custom rules.');
      }
      if (hasCluster && !rolesData.canEscalateClusterRole) {
        warnings.push('You lack permission to create cluster-wide custom rules.');
      }
    }
    return warnings;
  }, [draft, rolesQuery.data]);

  const executeSave = () => {
    setConfirmState((prev) => ({ ...prev, open: false }));
    setErrorMessage(null);
    setConflict(false);
    saveMutation.mutate(draft);
  };

  const handleRequestSave = () => {
    const { clusterWide, otherNamespaces, clusterAdmin } = hasHighPrivilegeChanges(
      draft,
      namespace,
      access,
    );
    if (clusterAdmin) {
      setConfirmState({
        open: true,
        title: 'Grant Cluster Administrator Role',
        message:
          'You are granting cluster-admin, which gives full control over every resource in the cluster. Are you sure you want to save this change?',
        variant: 'danger',
      });
      return;
    }
    if (clusterWide.length > 0) {
      setConfirmState({
        open: true,
        title: 'Grant Cluster-Wide Access',
        message: `This change grants cluster-wide access (${clusterWide.join(', ')}), which applies across all namespaces. Are you sure you want to save this change?`,
        variant: 'warning',
      });
      return;
    }
    if (otherNamespaces.length > 0) {
      setConfirmState({
        open: true,
        title: 'Grant Access in Another Namespace',
        message: `This change grants access outside namespace ${namespace} (${otherNamespaces.join(', ')}). Are you sure you want to save this change?`,
        variant: 'warning',
      });
      return;
    }
    executeSave();
  };

  const handleReload = () => {
    setConflict(false);
    setErrorMessage(null);
    setEditing(false);
    const itemKey = ownerKind === 'agents' ? 'agent' : ownerKind === 'jobs' ? 'job' : 'session';
    queryClient.invalidateQueries({ queryKey: [itemKey, namespace, name] });
    rolesQuery.refetch();
    onUpdated?.();
  };

  const currentRoles = access?.roles ?? [];
  const currentRules = access?.rules ?? [];
  const bindings = accessStatus?.bindings ?? [];
  const ruleBindings = useMemo(() => matchRuleBindings(bindings, currentRules), [bindings, currentRules]);
  const hasEntries = currentRoles.length > 0 || currentRules.length > 0;
  const serviceAccountName = accessStatus?.serviceAccountName;

  if (rolesQuery.isLoading) {
    return (
      <div className="space-y-4 animate-pulse" aria-busy="true" aria-label="Loading access settings">
        <div className="h-10 bg-stone-200 rounded-lg w-full max-w-md" />
        <div className="h-32 bg-stone-200 rounded-lg w-full" />
      </div>
    );
  }

  if (rolesQuery.isError) {
    return (
      <ErrorState
        error={rolesQuery.error}
        resource="Access Roles"
        onRetry={() => rolesQuery.refetch()}
      />
    );
  }

  const rolesData = rolesQuery.data!;

  return (
    <div className="space-y-6">
      {/* Service Account identity */}
      <div className="flex flex-wrap items-center justify-between gap-3 pb-4 border-b border-stone-200">
        <div className="min-w-0">
          <div className="text-xs font-medium text-stone-500">Service Account</div>
          {serviceAccountName ? (
            <div className="flex items-center gap-2 mt-0.5 min-w-0">
              <code className="text-sm font-mono text-stone-900 break-all">
                {serviceAccountName}
              </code>
              <CopyButton text={serviceAccountName} label="Copy Service Account name" />
            </div>
          ) : (
            <div className="text-sm text-stone-500 mt-0.5">Not created yet.</div>
          )}
        </div>

        {!readOnlyReason && !editing && (
          <button
            type="button"
            onClick={() => {
              setDraft(normalizeSpec(access));
              setErrorMessage(null);
              setConflict(false);
              setEditing(true);
            }}
            className="min-h-[40px] px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 focus:outline-none focus:ring-2 focus:ring-primary-500"
          >
            Edit Access
          </button>
        )}
      </div>

      {/* Read-only explanation */}
      {readOnlyReason && (
        <div
          role="note"
          className="rounded-lg border border-stone-200 bg-stone-50 px-3 py-2 text-sm text-stone-600"
        >
          {readOnlyReason}
        </div>
      )}

      {/* When changes take effect */}
      <p className="text-sm text-stone-600">{ownerEffectText(ownerKind)}</p>

      {/* Conflict / error banner */}
      {errorMessage && (
        <div
          role="alert"
          className="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-800 flex flex-wrap items-center justify-between gap-3"
        >
          <span>{errorMessage}</span>
          {conflict && (
            <button
              type="button"
              onClick={handleReload}
              className="min-h-[40px] px-3 py-1.5 text-xs font-medium rounded-lg bg-white border border-red-300 text-red-700 hover:bg-red-100 focus:outline-none focus:ring-2 focus:ring-red-500"
            >
              Reload
            </button>
          )}
        </div>
      )}

      {/* View mode */}
      {!editing && (
        <>
          {!hasEntries ? (
            <EmptyState
              icon={<ShieldIcon />}
              title="No Access Granted"
              description={`This ${noun} uses its Service Account with no extra roles or custom rules.`}
            />
          ) : (
            <div className="border border-stone-200 rounded-lg overflow-hidden">
              {/* Desktop table */}
              <table className="hidden md:table min-w-full divide-y divide-stone-200 text-sm">
                <thead className="bg-stone-50">
                  <tr>
                    <th className="px-3 py-2 text-left font-medium text-stone-600">Entry</th>
                    <th className="px-3 py-2 text-left font-medium text-stone-600">Scope</th>
                    <th className="px-3 py-2 text-left font-medium text-stone-600">Allows</th>
                    <th className="px-3 py-2 text-left font-medium text-stone-600">State</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-stone-200 bg-white">
                  {currentRoles.map((role, idx) => {
                    const binding = findRoleBinding(bindings, role);
                    const state: AccessBindingState = binding?.state ?? 'pending';
                    const matchedDef = rolesData.roles.find(
                      (r) =>
                        r.kind === role.kind &&
                        r.name === role.name &&
                        (role.kind === 'ClusterRole' || r.namespace === role.namespace),
                    );
                    return (
                      <tr key={`role-${role.kind}-${role.namespace ?? ''}-${role.name}-${idx}`}>
                        <td className="px-3 py-2.5 text-stone-900 break-all">
                          <span className="font-medium">{role.name}</span>{' '}
                          <span className="text-xs text-stone-500">({role.kind})</span>
                        </td>
                        <td className="px-3 py-2.5 text-stone-600 whitespace-nowrap">
                          {role.namespace ? `Namespace ${role.namespace}` : 'Whole Cluster'}
                        </td>
                        <td className="px-3 py-2.5 text-stone-600 break-words">
                          {matchedDef
                            ? formatPolicyRulesSummary(matchedDef.rules)
                            : 'Permissions defined by this role.'}
                        </td>
                        <td className="px-3 py-2.5">
                          <BindingStateIndicator state={state} reason={binding?.reason} />
                        </td>
                      </tr>
                    );
                  })}

                  {currentRules.map((rule, idx) => {
                    const binding = ruleBindings[idx];
                    const state: AccessBindingState = binding?.state ?? 'pending';
                    return (
                      <tr key={`rule-${rule.namespace ?? 'cluster'}-${idx}`}>
                        <td className="px-3 py-2.5 text-stone-900">
                          <span className="font-medium">Custom Rule</span>
                        </td>
                        <td className="px-3 py-2.5 text-stone-600 whitespace-nowrap">
                          {rule.namespace ? `Namespace ${rule.namespace}` : 'Whole Cluster'}
                        </td>
                        <td className="px-3 py-2.5 text-stone-600 break-words">
                          {formatPolicyRulesSummary([rule])}
                        </td>
                        <td className="px-3 py-2.5">
                          <BindingStateIndicator state={state} reason={binding?.reason} />
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>

              {/* Mobile stacked rows */}
              <ul className="md:hidden divide-y divide-stone-200 bg-white">
                {currentRoles.map((role, idx) => {
                  const binding = findRoleBinding(bindings, role);
                  const state: AccessBindingState = binding?.state ?? 'pending';
                  const matchedDef = rolesData.roles.find(
                    (r) =>
                      r.kind === role.kind &&
                      r.name === role.name &&
                      (role.kind === 'ClusterRole' || r.namespace === role.namespace),
                  );
                  return (
                    <li
                      key={`m-role-${role.kind}-${role.namespace ?? ''}-${role.name}-${idx}`}
                      className="p-3.5 space-y-1.5 text-sm"
                    >
                      <div className="flex flex-wrap items-baseline justify-between gap-2">
                        <span className="font-medium text-stone-900 break-all">
                          {role.name}{' '}
                          <span className="text-xs font-normal text-stone-500">({role.kind})</span>
                        </span>
                        <BindingStateIndicator state={state} />
                      </div>
                      <div className="text-xs text-stone-600">
                        Scope: {role.namespace ? `Namespace ${role.namespace}` : 'Whole Cluster'}
                      </div>
                      <div className="text-xs text-stone-600 break-words">
                        Allows:{' '}
                        {matchedDef
                          ? formatPolicyRulesSummary(matchedDef.rules)
                          : 'Permissions defined by this role.'}
                      </div>
                      {binding?.reason && (
                        <div className="text-xs text-stone-500 break-words">{binding.reason}</div>
                      )}
                    </li>
                  );
                })}

                {currentRules.map((rule, idx) => {
                  const binding = ruleBindings[idx];
                  const state: AccessBindingState = binding?.state ?? 'pending';
                  return (
                    <li
                      key={`m-rule-${rule.namespace ?? 'cluster'}-${idx}`}
                      className="p-3.5 space-y-1.5 text-sm"
                    >
                      <div className="flex flex-wrap items-baseline justify-between gap-2">
                        <span className="font-medium text-stone-900">Custom Rule</span>
                        <BindingStateIndicator state={state} />
                      </div>
                      <div className="text-xs text-stone-600">
                        Scope: {rule.namespace ? `Namespace ${rule.namespace}` : 'Whole Cluster'}
                      </div>
                      <div className="text-xs text-stone-600 break-words">
                        Allows: {formatPolicyRulesSummary([rule])}
                      </div>
                      {binding?.reason && (
                        <div className="text-xs text-stone-500 break-words">{binding.reason}</div>
                      )}
                    </li>
                  );
                })}
              </ul>
            </div>
          )}
        </>
      )}

      {/* Edit mode */}
      {editing && !readOnlyReason && (
        <div className="space-y-5">
          <AccessEditor
            namespace={namespace}
            value={draft}
            onChange={setDraft}
            roles={rolesData.roles}
            discoveryGroups={discoveryQuery.data?.groups ?? []}
            operatorGrantAny={rolesData.operatorGrantAny}
            canEscalateRole={rolesData.canEscalateRole}
            canEscalateClusterRole={rolesData.canEscalateClusterRole}
            idPrefix={`access-${ownerKind}-${name}`}
          />

          {preSaveWarnings.length > 0 && (
            <div
              role="alert"
              className="rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-sm text-amber-800 space-y-1"
            >
              {preSaveWarnings.map((w) => (
                <p key={w}>{w}</p>
              ))}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-end gap-2 pt-3 border-t border-stone-200">
            <button
              type="button"
              disabled={saveMutation.isPending}
              onClick={() => {
                setDraft(normalizeSpec(access));
                setErrorMessage(null);
                setConflict(false);
                setEditing(false);
              }}
              className="min-h-[40px] px-4 py-2 text-sm font-medium rounded-lg border border-stone-300 bg-white text-stone-700 hover:bg-stone-50 focus:outline-none focus:ring-2 focus:ring-stone-400"
            >
              Cancel
            </button>
            <button
              type="button"
              disabled={saveMutation.isPending || !isDirty || preSaveWarnings.length > 0}
              onClick={handleRequestSave}
              className="min-h-[40px] px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 disabled:opacity-50 disabled:cursor-not-allowed focus:outline-none focus:ring-2 focus:ring-primary-500"
            >
              {saveMutation.isPending ? 'Saving...' : 'Save Access'}
            </button>
          </div>
        </div>
      )}

      <ConfirmDialog
        open={confirmState.open}
        title={confirmState.title}
        message={confirmState.message}
        confirmLabel="Save Access"
        variant={confirmState.variant}
        onConfirm={executeSave}
        onCancel={() => setConfirmState((prev) => ({ ...prev, open: false }))}
      />
    </div>
  );
}

export default AccessTab;
