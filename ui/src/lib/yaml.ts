import { stringify } from 'yaml';

export interface ResourceYamlDefaults {
  apiVersion?: string;
  kind?: string;
}

/**
 * Serializes a Kubernetes resource object to deterministic YAML.
 * Strips metadata.managedFields and orders standard top-level fields
 * (apiVersion, kind, metadata, spec, status) first.
 */
export function resourceToYaml(
  resource: unknown,
  defaults?: ResourceYamlDefaults
): string {
  if (!resource || typeof resource !== 'object' || Array.isArray(resource)) {
    return stringify(resource ?? {}, { indent: 2, lineWidth: 0 });
  }

  const src = resource as Record<string, unknown>;
  const ordered: Record<string, unknown> = {};

  const apiVersion = src.apiVersion ?? defaults?.apiVersion;
  if (apiVersion !== undefined) {
    ordered.apiVersion = apiVersion;
  }

  const kind = src.kind ?? defaults?.kind;
  if (kind !== undefined) {
    ordered.kind = kind;
  }

  if (src.metadata && typeof src.metadata === 'object' && !Array.isArray(src.metadata)) {
    const meta = { ...(src.metadata as Record<string, unknown>) };
    delete meta.managedFields;
    ordered.metadata = meta;
  } else if (src.metadata !== undefined) {
    ordered.metadata = src.metadata;
  }

  if (src.spec !== undefined) {
    ordered.spec = src.spec;
  }

  if (src.status !== undefined) {
    ordered.status = src.status;
  }

  const standardKeys = new Set(['apiVersion', 'kind', 'metadata', 'spec', 'status']);
  const extraKeys = Object.keys(src)
    .filter((k) => !standardKeys.has(k) && src[k] !== undefined)
    .sort();
  for (const key of extraKeys) {
    ordered[key] = src[key];
  }

  return stringify(ordered, { indent: 2, lineWidth: 0 });
}
