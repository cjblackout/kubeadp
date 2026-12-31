// Copyright Contributors to the kubeadp project

import fs from 'fs';
import path from 'path';
import { describe, expect, it } from 'vitest';
import { mockA2AAuditRows, mockA2ADirectory, mockA2APolicies } from '../../mocks/data';

// The A2A console reads exactly the JSON the server writes. This test parses
// the Go structs (their json tags) and the TypeScript interfaces in
// ui/src/api/client.ts and fails when a field is renamed on one side only, so
// a wrong field name can never reach the browser unnoticed.

const REPO_ROOT = path.resolve(__dirname, '../../../..');
const SERVER_TYPES = path.join(REPO_ROOT, 'internal/server/types/types.go');
const A2A_POLICIES_HANDLER = path.join(REPO_ROOT, 'internal/server/handlers/a2apolicies.go');
const A2A_POLICY_CRD = path.join(REPO_ROOT, 'api/v1alpha1/a2apolicy_types.go');
const CLIENT = path.join(REPO_ROOT, 'ui/src/api/client.ts');
const GENERATED = path.join(REPO_ROOT, 'ui/src/api/generated.ts');

/** JSON tag names of one Go struct, in declaration order. */
function goStructTags(src: string, name: string): string[] {
  const start = src.indexOf(`type ${name} struct {`);
  if (start < 0) throw new Error(`Go struct ${name} not found`);
  const end = src.indexOf('\n}', start);
  const body = src.slice(start, end);
  return [...body.matchAll(/json:"([^"]+)"/g)]
    .map((m) => m[1].split(',')[0])
    .filter((t) => t && t !== '-');
}

/** Field names of one TypeScript interface in ui/src/api/client.ts. */
function tsInterfaceKeys(src: string, name: string): string[] {
  const start = src.indexOf(`export interface ${name} {`);
  if (start < 0) throw new Error(`TypeScript interface ${name} not found`);
  const end = src.indexOf('\n}', start);
  const body = src.slice(start, end);
  return [...body.matchAll(/^\s{2}([A-Za-z0-9_]+)\??:/gm)].map((m) => m[1]);
}

const serverTypes = fs.readFileSync(SERVER_TYPES, 'utf8');
const policiesHandler = fs.readFileSync(A2A_POLICIES_HANDLER, 'utf8');
const policyCrd = fs.readFileSync(A2A_POLICY_CRD, 'utf8');
const client = fs.readFileSync(CLIENT, 'utf8') + '\n' + fs.readFileSync(GENERATED, 'utf8');

// [TypeScript interface, Go file, Go struct]
const PAIRS: Array<[string, string, string]> = [
  ['A2ADirectoryEntry', serverTypes, 'DirectoryEntry'],
  ['A2ADirectoryResponse', serverTypes, 'A2ADirectoryResponse'],
  ['A2ARunRef', serverTypes, 'A2ARunRef'],
  ['A2ACanMessageResponse', serverTypes, 'A2ACanMessageResponse'],
  ['A2AAuditEntry', serverTypes, 'A2AAuditEntry'],
  ['A2AAuditQueryResponse', serverTypes, 'A2AAuditQueryResponse'],
  ['A2APolicyItem', policiesHandler, 'A2APolicyItem'],
  ['A2APolicyRule', policyCrd, 'A2APolicyRule'],
  ['A2APrincipalSelector', policyCrd, 'A2APrincipalSelector'],
];

describe('A2A TypeScript types match the server JSON tags', () => {
  it.each(PAIRS)('%s has exactly the fields of Go struct %s', (tsName, goSrc, goName) => {
    const tsKeys = tsInterfaceKeys(client, tsName);
    const goTags = goStructTags(goSrc, goName);
    expect(tsKeys, `${tsName} is missing server fields`).toEqual(expect.arrayContaining(goTags));
    expect(goTags, `${tsName} has fields the server never sends`).toEqual(
      expect.arrayContaining(tsKeys)
    );
  });
});

describe('A2A mock data uses the server field names', () => {
  const directoryTags = goStructTags(serverTypes, 'DirectoryEntry');
  const auditTags = goStructTags(serverTypes, 'A2AAuditEntry');
  const policyItemTags = goStructTags(policiesHandler, 'A2APolicyItem');
  const ruleTags = goStructTags(policyCrd, 'A2APolicyRule');

  it('directory entries only use DirectoryEntry fields', () => {
    for (const entry of mockA2ADirectory) {
      for (const key of Object.keys(entry)) {
        expect(directoryTags, `directory entry key "${key}" is not a server field`).toContain(key);
      }
    }
  });

  it('audit rows only use A2AAuditEntry fields', () => {
    for (const row of mockA2AAuditRows) {
      for (const key of Object.keys(row)) {
        expect(auditTags, `audit row key "${key}" is not a server field`).toContain(key);
      }
    }
  });

  it('policies only use A2APolicyItem and A2APolicyRule fields', () => {
    for (const pol of mockA2APolicies) {
      for (const key of Object.keys(pol)) {
        expect(policyItemTags, `policy key "${key}" is not a server field`).toContain(key);
      }
      for (const rule of pol.spec.rules) {
        for (const key of Object.keys(rule)) {
          expect(ruleTags, `rule key "${key}" is not a server field`).toContain(key);
        }
      }
    }
  });

  it('mock responses carry the server response fields', () => {
    // Directory: entries + total (never "revision").
    const directoryResponse = { entries: mockA2ADirectory, total: mockA2ADirectory.length };
    for (const key of Object.keys(directoryResponse)) {
      expect(goStructTags(serverTypes, 'A2ADirectoryResponse')).toContain(key);
    }
    // Audit: rows + total + truncated + enabled.
    for (const key of ['rows', 'total', 'truncated', 'enabled']) {
      expect(
        goStructTags(serverTypes, 'A2AAuditQueryResponse'),
        `audit response key "${key}" is not a server field`
      ).toContain(key);
    }
  });
});
