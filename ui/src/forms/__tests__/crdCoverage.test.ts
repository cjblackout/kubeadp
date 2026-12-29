import fs from 'fs';
import path from 'path';
import { describe, expect, it } from 'vitest';
import {
  CRD_KINDS,
  auditKindCoverage,
  parseCrdSpecPaths,
  type CrdFieldEntry,
  type CrdKind,
} from '../coverage';
import { getCoveredPathsForKind, getCoveredSubtreesForKind } from '../fieldRegistry';
import { FORM_REGISTRIES, IGNORED_FIELDS, KNOWN_GAPS } from '../registry';

const CRDS_DIR = path.resolve(__dirname, '../../../../charts/kubeadp/crds');

function loadAllCrdSpecs(): Map<CrdKind, CrdFieldEntry[]> {
  const files = fs
    .readdirSync(CRDS_DIR)
    .filter((f) => f.endsWith('.yaml') || f.endsWith('.yml'))
    .sort();

  const byKind = new Map<CrdKind, CrdFieldEntry[]>();
  const allowed = new Set<string>(CRD_KINDS);

  for (const file of files) {
    const raw = fs.readFileSync(path.join(CRDS_DIR, file), 'utf8');
    const { kind, fields } = parseCrdSpecPaths(raw);
    if (allowed.has(kind)) {
      byKind.set(kind as CrdKind, fields);
    }
  }

  return byKind;
}

describe('CRD form field coverage audit', () => {
  const crdSpecs = loadAllCrdSpecs();

  it('loads all expected CRD kinds from charts/kubeadp/crds', () => {
    for (const kind of CRD_KINDS) {
      expect(crdSpecs.has(kind), `Missing CRD file for kind ${kind}`).toBe(true);
      expect(
        crdSpecs.get(kind)?.length ?? 0,
        `CRD ${kind} should enumerate at least one .spec field`,
      ).toBeGreaterThan(0);
    }
  });

  for (const kind of CRD_KINDS) {
    it(`${kind}: every .spec path is covered, allow-listed, or ignored with no overlaps or stale paths`, () => {
      const fields = crdSpecs.get(kind) ?? [];
      const covered = getCoveredPathsForKind(FORM_REGISTRIES[kind]);
      const subtrees = getCoveredSubtreesForKind(FORM_REGISTRIES[kind]);
      const result = auditKindCoverage(
        kind,
        fields,
        covered,
        KNOWN_GAPS[kind],
        IGNORED_FIELDS[kind],
        subtrees,
      );

      expect(
        result.uncovered,
        `${kind} has CRD paths neither covered nor allow-listed in knownGaps/ignoredFields`,
      ).toEqual([]);
      expect(
        result.overlap,
        `${kind} has paths listed in more than one of covered/knownGaps/ignoredFields`,
      ).toEqual([]);
      expect(
        result.unknownCovered,
        `${kind} form registry references paths that do not exist in the CRD`,
      ).toEqual([]);
      expect(
        result.unknownGaps,
        `${kind} knownGaps references paths that do not exist in the CRD`,
      ).toEqual([]);
      expect(
        result.unknownIgnored,
        `${kind} ignoredFields references paths that do not exist in the CRD`,
      ).toEqual([]);
    });
  }

  it('auditKindCoverage detects uncovered, overlapping, and unknown paths', () => {
    const sampleFields: CrdFieldEntry[] = [
      { path: 'spec.a', fieldKind: 'leaf', description: '' },
      { path: 'spec.b', fieldKind: 'leaf', description: '' },
      { path: 'spec.c', fieldKind: 'leaf', description: '' },
    ];

    const result = auditKindCoverage(
      'Team',
      sampleFields,
      ['spec.a', 'spec.b', 'spec.nonexistent'],
      { 'spec.b': 'duplicate gap' },
      {},
    );

    expect(result.uncovered).toEqual(['spec.c']);
    expect(result.overlap).toEqual([
      { path: 'spec.b', buckets: ['covered', 'knownGaps'] },
    ]);
    expect(result.unknownCovered).toEqual(['spec.nonexistent']);
  });

  it('auditKindCoverage supports coveredSubtrees while still catching fields outside them', () => {
    const sampleFields: CrdFieldEntry[] = [
      { path: 'spec.podSpec.labels{}', fieldKind: 'map', description: '' },
      { path: 'spec.podSpec.extraVolumes[].name', fieldKind: 'leaf', description: '' },
      { path: 'spec.podSpecExtra.foo', fieldKind: 'leaf', description: '' },
      { path: 'spec.otherField', fieldKind: 'leaf', description: '' },
    ];

    const result = auditKindCoverage(
      'Agent',
      sampleFields,
      [],
      { 'spec.podSpec.labels{}': 'stale gap' },
      {},
      ['spec.podSpec', 'spec.missingSubtree'],
    );

    expect(result.coveredCount).toBe(2);
    expect(result.uncovered).toEqual(['spec.podSpecExtra.foo', 'spec.otherField']);
    expect(result.overlap).toEqual([
      { path: 'spec.podSpec.labels{}', buckets: ['covered', 'knownGaps'] },
    ]);
    expect(result.unknownCovered).toEqual(['spec.missingSubtree']);
  });
});
