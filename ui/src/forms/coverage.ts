import { parse as parseYaml } from 'yaml';

export const CRD_KINDS = [
  'A2APolicy',
  'Agent',
  'AgentSession',
  'AgentTemplate',
  'CronJob',
  'Job',
  'KubeadpConfig',
  'Project',
  'Registry',
  'Team',
] as const;

export type CrdKind = (typeof CRD_KINDS)[number];

export type CrdFieldKind = 'leaf' | 'list' | 'map';

export interface CrdFieldEntry {
  /** Dotted YAML path rooted at `spec` (items as `[]`, maps as `{}`). */
  path: string;
  fieldKind: CrdFieldKind;
  description: string;
}

export interface OpenAPISchema {
  type?: string;
  description?: string;
  properties?: Record<string, OpenAPISchema>;
  items?: OpenAPISchema;
  additionalProperties?: boolean | OpenAPISchema;
  'x-kubernetes-preserve-unknown-fields'?: boolean;
  'x-kubernetes-int-or-string'?: boolean;
}

interface CrdVersion {
  name?: string;
  schema?: {
    openAPIV3Schema?: OpenAPISchema;
  };
}

interface CrdDocument {
  kind?: string;
  spec?: {
    names?: {
      kind?: string;
    };
    versions?: CrdVersion[];
  };
}

/**
 * Recursively enumerates every leaf, list (`[]`), and map (`{}`) field path
 * under an OpenAPI v3 schema node.
 */
export function enumerateSchemaPaths(
  schema: OpenAPISchema,
  prefix = 'spec',
): CrdFieldEntry[] {
  const out: CrdFieldEntry[] = [];
  walkSchema(schema, prefix, out);
  return out;
}

function walkSchema(
  node: OpenAPISchema | undefined,
  path: string,
  out: CrdFieldEntry[],
): void {
  if (!node || typeof node !== 'object') {
    return;
  }

  const description = typeof node.description === 'string' ? node.description : '';
  const type = node.type;
  const props = node.properties;
  const addProps = node.additionalProperties;

  if (type === 'array') {
    const arrPath = `${path}[]`;
    out.push({ path: arrPath, fieldKind: 'list', description });
    const items = node.items;
    if (items && typeof items === 'object') {
      if (items.properties && Object.keys(items.properties).length > 0) {
        for (const key of Object.keys(items.properties).sort()) {
          walkSchema(items.properties[key], `${arrPath}.${key}`, out);
        }
      } else if (items.type === 'array') {
        walkSchema(items, arrPath, out);
      } else if (
        items.additionalProperties &&
        typeof items.additionalProperties === 'object'
      ) {
        walkSchema(items, arrPath, out);
      }
    }
    return;
  }

  if (type === 'object' || (props && Object.keys(props).length > 0)) {
    if (props && Object.keys(props).length > 0) {
      for (const key of Object.keys(props).sort()) {
        walkSchema(props[key], `${path}.${key}`, out);
      }
      return;
    }

    if (addProps && typeof addProps === 'object') {
      const mapPath = `${path}{}`;
      out.push({ path: mapPath, fieldKind: 'map', description });
      if (addProps.properties && Object.keys(addProps.properties).length > 0) {
        for (const key of Object.keys(addProps.properties).sort()) {
          walkSchema(addProps.properties[key], `${mapPath}.${key}`, out);
        }
      }
      return;
    }

    // Free-form object leaf (e.g. x-kubernetes-preserve-unknown-fields or empty struct)
    out.push({ path, fieldKind: 'leaf', description });
    return;
  }

  out.push({ path, fieldKind: 'leaf', description });
}

/**
 * Parses a Kubernetes CustomResourceDefinition YAML document and returns its
 * kind and enumerated `.spec` field paths.
 */
export function parseCrdSpecPaths(yamlContent: string): {
  kind: string;
  fields: CrdFieldEntry[];
} {
  const doc = parseYaml(yamlContent) as CrdDocument | null;
  const kind = doc?.spec?.names?.kind;
  if (!kind) {
    throw new Error('CRD YAML is missing spec.names.kind');
  }
  const versions = doc?.spec?.versions;
  if (!Array.isArray(versions) || versions.length === 0) {
    throw new Error(`CRD ${kind} has no spec.versions`);
  }
  const specSchema = versions[0]?.schema?.openAPIV3Schema?.properties?.spec;
  if (!specSchema) {
    throw new Error(`CRD ${kind} has no openAPIV3Schema.properties.spec`);
  }
  return {
    kind,
    fields: enumerateSchemaPaths(specSchema, 'spec'),
  };
}

export interface KindCoverageResult {
  kind: CrdKind;
  totalPaths: number;
  coveredCount: number;
  gapsCount: number;
  ignoredCount: number;
  /** CRD paths that are neither covered, allow-listed as known gaps, nor ignored. */
  uncovered: string[];
  /** Paths that appear in more than one of {covered, knownGaps, ignored}. */
  overlap: Array<{ path: string; buckets: string[] }>;
  /** Covered paths that do not exist in the CRD schema. */
  unknownCovered: string[];
  /** Known gap paths that do not exist in the CRD schema. */
  unknownGaps: string[];
  /** Ignored paths that do not exist in the CRD schema. */
  unknownIgnored: string[];
}

/**
 * Returns true when `fieldPath` equals `prefix` or lies inside its subtree
 * (separated by `.`, `[`, or `{`).
 */
export function matchesSubtree(fieldPath: string, prefix: string): boolean {
  return (
    fieldPath === prefix ||
    fieldPath.startsWith(`${prefix}.`) ||
    fieldPath.startsWith(`${prefix}[`) ||
    fieldPath.startsWith(`${prefix}{`)
  );
}

/**
 * Compares a CRD's enumerated `.spec` paths against the form registry,
 * the known-gaps allow-list, and the not-user-configurable ignore list.
 * Optional `coveredSubtrees` entries declare whole-subtree ownership (for
 * example `spec.podSpec`) without enumerating every nested Kubernetes field.
 */
export function auditKindCoverage(
  kind: CrdKind,
  crdFields: readonly CrdFieldEntry[],
  coveredPaths: readonly string[],
  knownGaps: Readonly<Record<string, string>>,
  ignoredFields: Readonly<Record<string, string>>,
  coveredSubtrees: readonly string[] = [],
): KindCoverageResult {
  const crdSet = new Set(crdFields.map((f) => f.path));
  const coveredSet = new Set(coveredPaths);
  const gapSet = new Set(Object.keys(knownGaps));
  const ignoredSet = new Set(Object.keys(ignoredFields));

  const isCoveredBySubtree = (p: string) =>
    coveredSubtrees.some((prefix) => matchesSubtree(p, prefix));

  // A gap may name a whole block, for example a pod spec that no form shows yet.
  const isGap = (p: string) => gapSet.has(p) || Array.from(gapSet).some((gap) => matchesSubtree(p, gap));

  const uncovered: string[] = [];
  let coveredCount = 0;
  for (const field of crdFields) {
    const exactCovered = coveredSet.has(field.path);
    const subtreeCovered = !exactCovered && isCoveredBySubtree(field.path);
    if (exactCovered || subtreeCovered) {
      coveredCount += 1;
      continue;
    }
    if (!isGap(field.path) && !ignoredSet.has(field.path)) {
      uncovered.push(field.path);
    }
  }

  const allDeclared = new Set<string>([
    ...coveredSet,
    ...gapSet,
    ...ignoredSet,
  ]);
  const overlap: Array<{ path: string; buckets: string[] }> = [];
  for (const path of Array.from(allDeclared).sort()) {
    const buckets: string[] = [];
    if (coveredSet.has(path) || isCoveredBySubtree(path)) buckets.push('covered');
    if (gapSet.has(path)) buckets.push('knownGaps');
    if (ignoredSet.has(path)) buckets.push('ignored');
    if (buckets.length > 1) {
      overlap.push({ path, buckets });
    }
  }

  const unknownCovered = Array.from(coveredSet)
    .filter((p) => !crdSet.has(p))
    .sort();
  for (const prefix of coveredSubtrees) {
    const matchesAny = crdFields.some((f) => matchesSubtree(f.path, prefix));
    if (!matchesAny && !unknownCovered.includes(prefix)) {
      unknownCovered.push(prefix);
    }
  }
  unknownCovered.sort();

  const unknownGaps = Array.from(gapSet)
    .filter((p) => !crdFields.some((f) => matchesSubtree(f.path, p)))
    .sort();
  const unknownIgnored = Array.from(ignoredSet)
    .filter((p) => !crdSet.has(p))
    .sort();

  const gapsCount = Array.from(gapSet).filter((p) => crdSet.has(p)).length;
  const ignoredCount = Array.from(ignoredSet).filter((p) => crdSet.has(p)).length;

  return {
    kind,
    totalPaths: crdFields.length,
    coveredCount,
    gapsCount,
    ignoredCount,
    uncovered,
    overlap,
    unknownCovered,
    unknownGaps,
    unknownIgnored,
  };
}
