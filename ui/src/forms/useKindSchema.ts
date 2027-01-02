import { useQuery } from '@tanstack/react-query';
import api from '../api/client';
import type { OpenAPISchemaNode } from '../components/pod/schemaValidator';

/**
 * The spec schema of the installed CRD of one kind, cached for the session.
 * It is the single source of type, minimum, maximum, pattern, default and
 * description for the schema-driven form fields of that kind. StructuredField
 * uses the same query key, so both share one cache entry per kind.
 */
export function useKindSchema(kind?: string): OpenAPISchemaNode | undefined {
  return useQuery({
    queryKey: ['crd-schema', kind],
    queryFn: () => api.getSchema(kind!).then((res) => res?.schema),
    enabled: !!kind,
    staleTime: 5 * 60 * 1000,
  }).data;
}
