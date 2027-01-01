import { describe, expect, it } from 'vitest';
import { cleanSpec, type RunInputsSpec } from '../runSections';

const CASES: Array<[string, RunInputsSpec, RunInputsSpec]> = [
  ['empty spec', {}, {}],
  [
    'session contract spec',
    { grants: { roPaths: ['/ro'], rwPaths: ['/rw'], env: ['FOO=bar'] } },
    { grants: { roPaths: ['/ro'], rwPaths: ['/rw'], env: ['FOO=bar'] } },
  ],
  [
    'full run inputs',
    {
      contexts: [
        { type: 'Text', name: 'notes', text: 'hello' },
        { type: 'Text', name: '  ', text: '   ' },
        { type: 'ConfigMap', configMap: { name: 'cfg', key: 'k' } },
        { type: 'Git', git: { repository: 'https://example.com/repo.git', ref: 'main' } },
      ],
      instructions: { name: '  inst-cm ', key: ' prompt.md ', optional: false },
      skills: [{ name: ' lint ', git: { repository: 'https://example.com/skills.git', path: 'lint' } }],
      mcpServers: [{ name: 'docs', package: '@example/mcp' }],
      credentials: [
        { name: 'tok', secretRef: { name: 'gh', key: 'token' }, env: 'GITHUB_TOKEN' },
        { name: 'ssh', secretRef: { name: 'ssh-key', key: 'id' }, mountPath: '/root/.ssh/id', fileMode: 0o600 },
        { name: 'all', secretRef: { name: 'env-all' } },
      ],
      grants: { roPaths: ['/a', '  '], rwPaths: ['/b'], env: ['X=1', ''] },
      access: { roles: [{ name: 'view', kind: 'ClusterRole' }], rules: [] },
    },
    {
      contexts: [
        { type: 'Text', name: 'notes', text: 'hello' },
        { type: 'ConfigMap', configMap: { name: 'cfg', key: 'k' } },
        { type: 'Git', git: { repository: 'https://example.com/repo.git', ref: 'main' } },
      ],
      instructions: { name: 'inst-cm', key: 'prompt.md' },
      skills: [{ name: 'lint', git: { repository: 'https://example.com/skills.git', path: 'lint' } }],
      mcpServers: [{ name: 'docs', package: '@example/mcp' }],
      credentials: [
        { name: 'tok', secretRef: { name: 'gh', key: 'token' }, env: 'GITHUB_TOKEN' },
        { name: 'ssh', secretRef: { name: 'ssh-key', key: 'id' }, mountPath: '/root/.ssh/id', fileMode: 0o600 },
        { name: 'all', secretRef: { name: 'env-all' } },
      ],
      grants: { roPaths: ['/a'], rwPaths: ['/b'], env: ['X=1'] },
      access: { roles: [{ name: 'view', kind: 'ClusterRole' }], rules: [] },
    },
  ],
  [
    'empty access and grants are dropped',
    {
      instructions: { name: '   ', key: '', optional: false },
      grants: { roPaths: [' '], rwPaths: [], env: [] },
      access: { roles: [], rules: [] },
    },
    {},
  ],
];

describe('cleanSpec', () => {
  for (const [name, spec, expected] of CASES) {
    it(`cleans ${name}`, () => {
      expect(cleanSpec(spec)).toEqual(expected);
    });
  }

  it('preserves unknown fields on the spec', () => {
    const spec = { grants: { roPaths: ['/ro'] }, extraField: { nested: 1 } };
    const result = cleanSpec(spec);
    expect(result.extraField).toEqual({ nested: 1 });
    expect(result.grants).toEqual({ roPaths: ['/ro'] });
  });
});
