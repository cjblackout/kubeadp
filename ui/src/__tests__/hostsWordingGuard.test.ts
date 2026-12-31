import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

const UI_FILES = [
  'src/pages/kinds/agents.tsx',
  'src/pages/AgentDetailPage.tsx',
  'src/pages/kinds/teams.tsx',
  'src/pages/TeamDetailPage.tsx',
  'src/components/AgentForm.tsx',
  'src/components/AgentTemplateForm.tsx',
  'src/components/messaging/RuleForm.tsx',
];

const FORBIDDEN_PATTERNS = [
  /Role is immutable/i,
  /worker or orchestrator/i,
  /label:\s*'Orchestrators'/,
  /label:\s*'worker'/,
  /label:\s*'orchestrator'/,
  />Worker Settings</,
  />Orchestrator Settings</,
  />Worker Live State</,
  />Worker Version</,
];

describe('Agent hosts wording guard', () => {
  for (const rel of UI_FILES) {
    it(`${rel} avoids legacy worker/orchestrator agent role labels`, () => {
      const content = readFileSync(resolve(process.cwd(), rel), 'utf8');
      for (const re of FORBIDDEN_PATTERNS) {
        expect(content, `${rel} matched ${re}`).not.toMatch(re);
      }
    });
  }
});
