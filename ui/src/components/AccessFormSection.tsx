import React, { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api, type AccessSpec } from '../api/client';
import AccessEditor, { hasHighPrivilegeChanges } from './AccessEditor';
import ConfirmDialog from './ConfirmDialog';
import { ErrorState } from './ErrorState';

/**
 * Shared confirmation hook for forms that create or update objects with
 * access rules. Call requestConfirm(access, namespace, previous, proceed) on
 * submit; it opens ConfirmDialog only when new or changed entries grant
 * cluster-admin, cluster-wide access, or access in another namespace.
 */
export function useAccessConfirm() {
  const [state, setState] = useState<{
    open: boolean;
    title: string;
    message: string;
    variant: 'warning' | 'danger';
    onProceed: (() => void) | null;
  }>({ open: false, title: '', message: '', variant: 'warning', onProceed: null });

  const requestConfirm = (
    next: AccessSpec,
    ownerNamespace: string,
    previous: AccessSpec | undefined,
    onProceed: () => void,
  ) => {
    const { clusterWide, otherNamespaces, clusterAdmin } = hasHighPrivilegeChanges(
      next,
      ownerNamespace,
      previous,
    );
    if (clusterAdmin) {
      setState({
        open: true,
        title: 'Grant Cluster Administrator Role',
        message:
          'You are granting cluster-admin, which gives full control over every resource in the cluster. Are you sure you want to continue?',
        variant: 'danger',
        onProceed,
      });
      return;
    }
    if (clusterWide.length > 0) {
      setState({
        open: true,
        title: 'Grant Cluster-Wide Access',
        message: `This grants cluster-wide access (${clusterWide.join(', ')}), which applies across all namespaces. Are you sure you want to continue?`,
        variant: 'warning',
        onProceed,
      });
      return;
    }
    if (otherNamespaces.length > 0) {
      setState({
        open: true,
        title: 'Grant Access in Another Namespace',
        message: `This grants access outside namespace ${ownerNamespace} (${otherNamespaces.join(', ')}). Are you sure you want to continue?`,
        variant: 'warning',
        onProceed,
      });
      return;
    }
    onProceed();
  };

  const dialog = (
    <ConfirmDialog
      open={state.open}
      title={state.title}
      message={state.message}
      confirmLabel="Continue"
      variant={state.variant}
      onConfirm={() => {
        const fn = state.onProceed;
        setState((prev) => ({ ...prev, open: false, onProceed: null }));
        fn?.();
      }}
      onCancel={() => setState((prev) => ({ ...prev, open: false, onProceed: null }))}
    />
  );

  return { requestConfirm, accessConfirmDialog: dialog };
}

export interface AccessFormSectionProps {
  namespace: string;
  value: AccessSpec;
  onChange: (next: AccessSpec) => void;
  idPrefix?: string;
}

export function AccessFormSection({
  namespace,
  value,
  onChange,
  idPrefix = 'form-access',
}: AccessFormSectionProps) {
  const rolesQuery = useQuery({
    queryKey: ['access-roles', namespace],
    queryFn: () => api.getAccessRoles(namespace),
    enabled: Boolean(namespace),
  });

  const discoveryQuery = useQuery({
    queryKey: ['access-discovery', namespace],
    queryFn: () => api.getAccessDiscovery(namespace),
    enabled: Boolean(namespace) && Boolean(rolesQuery.data?.operatorGrantAny),
  });

  if (!namespace) {
    return (
      <p className="text-sm text-stone-500">
        Select a namespace to choose available roles.
      </p>
    );
  }

  if (rolesQuery.isLoading) {
    return (
      <div className="space-y-2 animate-pulse" aria-busy="true">
        <div className="h-8 bg-stone-200 rounded-lg w-full max-w-sm" />
        <div className="h-20 bg-stone-200 rounded-lg w-full" />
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

  const data = rolesQuery.data!;

  return (
    <div className="space-y-3">
      <p className="text-xs text-stone-500">
        Rights apply to this object&apos;s own Service Account only. Sessions and jobs do not inherit an agent&apos;s access.
      </p>
      <AccessEditor
        namespace={namespace}
        value={value}
        onChange={onChange}
        roles={data.roles}
        discoveryGroups={discoveryQuery.data?.groups ?? []}
        operatorGrantAny={data.operatorGrantAny}
        canEscalateRole={data.canEscalateRole}
        canEscalateClusterRole={data.canEscalateClusterRole}
        idPrefix={idPrefix}
      />
    </div>
  );
}

export default AccessFormSection;
