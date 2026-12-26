import { describe, expect, it } from 'vitest';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

const root = join(__dirname, '..', '..');
const files = (readdirSync(root, { recursive: true }) as string[]).filter(
  (f) => f.endsWith('.tsx') && !f.includes('__tests__') && !f.endsWith('/Checkbox.tsx')
);

describe('form controls', () => {
  it('uses the dropdown and checkbox of the console, never the ones of the browser', () => {
    expect(files.length).toBeGreaterThan(50);
    const native = files.filter((f) => /<select\b|type="(checkbox|radio)"/.test(readFileSync(join(root, f), 'utf8')));
    expect(native).toEqual([]);
  });
});
