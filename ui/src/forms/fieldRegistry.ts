import type { CrdKind } from './coverage';

export type FormMode = 'create' | 'edit';

/**
 * Prop contract for form controls that bind to a specific CRD YAML path.
 * Future form components should accept and export `fieldPath` alongside their
 * control definition so coverage can be audited statically.
 */
export interface FieldPathBinding {
  /** Dotted YAML path rooted at `spec` (e.g. `spec.engine`, `spec.contexts[].type`). */
  readonly fieldPath: string;
}

/**
 * Per-kind registry describing which CRD `.spec` YAML paths are configured
 * by the dashboard's create and edit forms.
 */
export interface FormFieldRegistry {
  readonly kind: CrdKind;
  readonly modes: Partial<Record<FormMode, readonly string[]>>;
  /**
   * Whole-subtree prefixes owned by a shared structured editor (for example
   * `spec.podSpec`). Every CRD path equal to or nested beneath a prefix is
   * considered covered; fields outside the subtree still fail coverage.
   */
  readonly coveredSubtrees?: readonly string[];
}

export function defineFormRegistry(registry: FormFieldRegistry): FormFieldRegistry {
  return registry;
}

/**
 * Returns the deduplicated, sorted union of all YAML paths covered by a kind's
 * registered form modes.
 */
export function getCoveredPathsForKind(registry: FormFieldRegistry): string[] {
  const seen = new Set<string>();
  for (const paths of Object.values(registry.modes)) {
    if (!paths) continue;
    for (const p of paths) {
      seen.add(p);
    }
  }
  return Array.from(seen).sort();
}

/**
 * Returns the deduplicated, sorted list of whole-subtree prefixes declared
 * by a kind's form registry.
 */
export function getCoveredSubtreesForKind(registry: FormFieldRegistry): string[] {
  if (!registry.coveredSubtrees) return [];
  return Array.from(new Set(registry.coveredSubtrees)).sort();
}
