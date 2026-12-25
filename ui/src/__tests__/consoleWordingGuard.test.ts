import { describe, expect, it } from 'vitest';
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join, relative, resolve } from 'node:path';

const ROOT = resolve(process.cwd(), 'src');
const SKIP_DIRS = new Set(['__tests__', 'mocks', '__fixtures__', 'node_modules']);

function collectFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    if (entry.isDirectory()) {
      if (!SKIP_DIRS.has(entry.name)) collectFiles(join(dir, entry.name), out);
    } else if (/\.(tsx|ts)$/.test(entry.name)) {
      out.push(join(dir, entry.name));
    }
  }
  return out;
}

const FILES = collectFiles(ROOT);

// Words that must never label what the console shows; an agent hosts jobs,
// sessions or both, without a worker/orchestrator prefix. The lookbehind keeps
// identifiers and member access (agent.worker, maxConcurrentJobs) out of scope.
const TERMS = '(?<![A-Za-z0-9_.])\\b(worker|orchestrator|daemon|supervisor|agy|scheduled jobs?)\\b';

// Comments (JSX, block, line) and import statements are code, not console
// text; drop them so the visible-text checks only see what renders.
function visibleSource(src: string): string {
  return src
    .replace(/\{\/\*[\s\S]*?\*\/\}/g, '')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|[^A-Za-z0-9_:'"./])\/\/[^\n]*/gm, '$1')
    .replace(/\bimport\b[^\n;]*;?/g, '');
}

function buildVisibleRegex(): RegExp {
  return new RegExp(
    `(>[^<>{]*${TERMS}[^<>{]*<)|((?:title|label|description|subtitle|header|placeholder|hint|help|aria-label)\\s*[:=]\\s*['"][^'"]*${TERMS}[^'"]*['"])`,
    'i',
  );
}

const VISIBLE_TEXT = buildVisibleRegex();

// Tailwind case-changing utilities must not be used on text.
const CASE_STYLES = /className="[^"]*\b(uppercase|capitalize)\b[^"]*"|(?:'|"|`)[^'"`]*\s(uppercase|capitalize)\s[^'"`]*(?:'|"|`)/;

describe('console wording guard', () => {
  it('collects a non-empty set of source files', () => {
    expect(FILES.length).toBeGreaterThan(50);
  });

  for (const file of FILES) {
    const rel = relative(resolve(process.cwd(), 'ui'), file).replace(/\\/g, '/');
    const content = statSync(file).size > 0 ? readFileSync(file, 'utf8') : '';

    it(`${rel} never forces a case with uppercase or capitalize`, () => {
      expect(content, `uppercase/capitalize class in ${rel}`).not.toMatch(CASE_STYLES);
    });

    it(`${rel} avoids internal role terms in visible text`, () => {
      const hit = visibleSource(content).match(VISIBLE_TEXT);
      expect(hit, `internal role term in visible text of ${rel}: ${hit?.[0] ?? ''}`).toBeNull();
    });

    it(`${rel} keeps all date formatting in the shared time utilities`, () => {
      if (rel.endsWith('/utils/time.ts')) return;
      const hit = content.match(/\btoLocale(Date|Time)?String\b/);
      expect(hit, `date formatting with toLocale in ${rel}: use utils/time.ts instead`).toBeNull();
    });
  }
});
