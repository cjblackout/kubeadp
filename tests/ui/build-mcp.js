#!/usr/bin/env node
// Generates self-contained MCP files in tests/ui/.generated/<section>.js
// Each file contains one async arrow function: async (page) => { ... }
// Usage: node build-mcp.js [--check]
// Env: BASE_URL, TOKEN (required unless --check), and optionally WIDTH,
// HEIGHT and COLOR_SCHEME (light|dark) to target one of the four projects.

const fs = require('fs');
const path = require('path');
const vm = require('vm');

const isCheck = process.argv.includes('--check');
const BASE_URL = process.env.BASE_URL || (isCheck ? 'http://127.0.0.1:2746' : '');
const TOKEN = process.env.TOKEN || (isCheck ? 'check-placeholder-token' : '');
// One of the four Playwright projects: desktop (1440x900) or phone (390x844),
// light or dark. The dark scheme is emulated with the context colorScheme,
// which the dashboard follows through prefers-color-scheme.
const VIEWPORT_WIDTH = Number(process.env.WIDTH || 1440);
const VIEWPORT_HEIGHT = Number(process.env.HEIGHT || 900);
const COLOR_SCHEME = process.env.COLOR_SCHEME || 'light';
if (!['light', 'dark'].includes(COLOR_SCHEME)) {
  console.error('COLOR_SCHEME must be light or dark');
  process.exit(1);
}

if (!isCheck && (!BASE_URL || !TOKEN)) {
  console.error('BASE_URL and TOKEN env vars are required (or pass --check for offline syntax check)');
  process.exit(1);
}

const uiDir = __dirname;
const repoRoot = path.resolve(uiDir, '../..');
const defectsFile = path.join(repoRoot, 'tests/stress/known-defects.txt');
const knownDefects = {};
if (fs.existsSync(defectsFile)) {
  for (const raw of fs.readFileSync(defectsFile, 'utf8').split('\n')) {
    const line = raw.split('#')[0].trim();
    if (!line) continue;
    const [vid, cid] = line.split(/\s+/);
    if (vid && cid) knownDefects[cid] = vid;
  }
}

const harnessSrc = fs.readFileSync(path.join(uiDir, 'src/harness.js'), 'utf8')
  .replace(/if \(typeof module !== 'undefined'\)[\s\S]*$/m, '');

const waitsSrc = fs.readFileSync(path.join(uiDir, 'src/lib/waits.js'), 'utf8')
  .replace(/module\.exports\s*=\s*\{[\s\S]*?\};?/m, '');

const sectionsDir = path.join(uiDir, 'src/sections');
const outDir = path.join(uiDir, '.generated');
fs.mkdirSync(outDir, { recursive: true });

const files = fs.readdirSync(sectionsDir).filter((f) => f.endsWith('.js')).sort();
for (const file of files) {
  const sectionName = file.replace(/\.js$/, '');
  const secSrc = fs.readFileSync(path.join(sectionsDir, file), 'utf8')
    .replace(/^const\s+\{[^}]*\}\s*=\s*require\(['"]\.\.\/lib(?:\/waits)?['"]\);\s*\n?/gm, '')
    .replace(/module\.exports\s*=\s*(?:runSection|\{\s*runSection\s*\})\s*;?/g, '');
  if (/\bmodule\b|\brequire\(/.test(secSrc.replace(/\/\/.*$/gm, ''))) {
    console.error(`${file}: the export or an import is not in the form of the other sections`);
    process.exit(1);
  }

  const bundle = `async (page) => {
  const BASE_URL = ${JSON.stringify(BASE_URL)};
  const TOKEN = ${JSON.stringify(TOKEN)};
  const KNOWN_DEFECTS = ${JSON.stringify(knownDefects)};
  const STRESS_NS = "kubeadp-stress";
  async function capturePage() {}
  ${waitsSrc}
  ${harnessSrc}
  ${secSrc}
  const h = createHarness(${JSON.stringify(sectionName)}, KNOWN_DEFECTS);
  // A context of its own, as in Playwright Test: no login, storage or window size of the section before.
  const context = await page.context().browser().newContext({ viewport: { width: ${VIEWPORT_WIDTH}, height: ${VIEWPORT_HEIGHT} }, colorScheme: ${JSON.stringify(COLOR_SCHEME)} });
  try {
    const own = await context.newPage();
    h.attachListeners(own);
    await runSection(own, h, { baseUrl: BASE_URL, token: TOKEN, ns: STRESS_NS, fixtures: true });
  } finally {
    await context.close();
  }
  return JSON.stringify(h.result());
}`;

  const outPath = path.join(outDir, file);
  fs.writeFileSync(outPath, bundle, 'utf8');

  // Offline syntax check via vm.Script (parses the async arrow function)
  new vm.Script(`(${bundle})`, { filename: outPath });
}

console.log(`Generated ${files.length} MCP section(s) in ${outDir}`);
