import React from 'react';
import { useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { DetailSkeleton } from './Skeleton';
import { ErrorState } from './ErrorState';

export interface ResourceEditPageProps<T> {
  queryKeyPrefix: string;
  resource: string;
  plural: string;
  basePath: string;
  notFoundNoun?: string;
  /** Route param name for the object identifier (default: 'name'). */
  nameParam?: string;
  fetchOne: (namespace: string, name: string) => Promise<T>;
  renderForm: (item: T, params: { namespace: string; name: string }) => React.ReactNode;
}

export default function ResourceEditPage<T>({
  queryKeyPrefix,
  resource,
  plural,
  basePath,
  notFoundNoun,
  nameParam = 'name',
  fetchOne,
  renderForm,
}: ResourceEditPageProps<T>) {
  const params = useParams<Record<string, string | undefined>>();
  const namespace = params.namespace ?? '';
  const name = params[nameParam] ?? '';

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: [queryKeyPrefix, namespace, name],
    queryFn: () => fetchOne(namespace, name),
    enabled: !!namespace && !!name,
  });

  if (isLoading) return <DetailSkeleton />;

  if (!data) {
    const noun = notFoundNoun ?? resource.toLowerCase();
    return (
      <ErrorState
        error={error}
        resource={resource}
        notFoundDetail={`The ${noun} "${name}" in namespace "${namespace}" does not exist.`}
        breadcrumbs={[{ label: plural, to: basePath }, { label: name }]}
        backTo={basePath}
        backLabel={plural}
        onRetry={() => refetch()}
      />
    );
  }

  return <>{renderForm(data, { namespace, name })}</>;
}
