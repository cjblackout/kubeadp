// Copyright Contributors to the kubeadp project

import { type MutationKey, useMutationState } from '@tanstack/react-query';

/**
 * Tells for which rows of a list a request is running, so that only the
 * buttons of these rows are disabled. The mutation needs the same key.
 */
export function usePendingRows<V>(mutationKey: MutationKey, rowOf: (variables: V) => string): (row: string) => boolean {
  const rows = useMutationState({
    filters: { mutationKey, exact: true, status: 'pending' },
    select: (mutation) => rowOf(mutation.state.variables as V),
  });
  return (row) => rows.includes(row);
}
