import { describe, expect, it } from 'vitest';
import { inheritedLabel, templateMismatch, templateScope } from '../templates';

describe('templates', () => {
  it('names who can use a template', () => {
    expect(templateScope({})).toBe('Every Agent');
    expect(templateScope({ teamRef: { name: 'a' } })).toBe('Team a');
    expect(templateScope({ projectRef: { name: 'p' } })).toBe('Project p');
  });

  it.each([
    [{}, { engine: 'antigravity' }, 'is for OpenCode'],
    [{}, { engine: '' }, null],
    [{ role: 'orchestrator' as const }, { role: 'worker' }, 'is for orchestrators'],
    [{ teamRef: { name: 'a' } }, { team: 'b' }, 'is only for the team a'],
    [{ teamRef: { name: 'a' } }, { team: 'a' }, null],
    [{ projectRef: { name: 'p' } }, { projects: ['x'] }, 'is only for the project p'],
    [{ projectRef: { name: 'p' } }, { projects: ['x', 'p'] }, null],
  ])('%o for %o: %s', (template, agent, expected) => {
    expect(templateMismatch(template, agent)).toBe(expected);
  });

  it.each([
    ['credentials/github', 'Credential: github'],
    ['podSpec.extraEnv/REGION', 'Variable: REGION'],
    ['podSpec.runtimeClassName', 'Pod Runtime Class Name'],
    ['workspaceDir', 'Workspace Directory'],
    ['config', 'Engine Configuration'],
  ])('%s is shown as %s', (field, expected) => {
    expect(inheritedLabel(field)).toBe(expected);
  });
});
