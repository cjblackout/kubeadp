import { describe, it, expect } from 'vitest';
import fs from 'node:fs';
import path from 'node:path';

const COMPONENTS_DIR = path.resolve(__dirname, '..');

const FORM_FILES = [
  'AgentForm.tsx',
  'AgentTemplateForm.tsx',
  'JobForm.tsx',
  'JobOptionsForm.tsx',
  'JobSpecForm.tsx',
  'SessionForm.tsx',
  'AgentSettings.tsx',
  'RunInputs.tsx',
  'CronJobForm.tsx',
  'ProjectForm.tsx',
  'TeamForm.tsx',
  'ConfigForm.tsx',
  'RoleForm.tsx',
  'messaging/RuleForm.tsx',
  'pod/PodSpecEditor.tsx',
  'pod/SystemContainersSection.tsx',
];

describe('form collapsible discipline', () => {
  it('uses CollapsibleSection instead of custom <details> or aria-expanded toggles', () => {
    const violations: string[] = [];
    for (const rel of FORM_FILES) {
      const full = path.join(COMPONENTS_DIR, rel);
      if (!fs.existsSync(full)) continue;
      const src = fs.readFileSync(full, 'utf8');
      if (/<details[\s>]/.test(src)) {
        violations.push(`${rel}: contains <details> element`);
      }
      if (/aria-expanded\s*=/.test(src)) {
        violations.push(`${rel}: contains custom aria-expanded toggle (use CollapsibleSection)`);
      }
    }
    expect(violations).toEqual([]);
  });

  it('has no section for leftovers: rare settings stand in the Advanced part of their section', () => {
    const violations = FORM_FILES.filter((rel) =>
      /title(?:: |=)["'{]*Advanced/.test(fs.readFileSync(path.join(COMPONENTS_DIR, rel), 'utf8')),
    ).filter((rel) => rel !== 'pod/PodSpecEditor.tsx');
    expect(violations).toEqual([]);
  });
});
