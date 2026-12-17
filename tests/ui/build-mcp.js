#!/usr/bin/env node
// Generates self-contained MCP files in tests/ui/.generated/<section>.js
// Each file contains one async arrow function: async (page) => { ... }
// Usage: node build-mcp.js [--check]

const fs = require('fs');
const path = require('path');
const vm = require('vm');

const isCheck = process.argv.includes('--check');
const BASE_URL = process.env.BASE_URL || (isCheck ? 'http://127.0.0.1:2746' : '');
const TOKEN = process.env.TOKEN || (isCheck ? 'check-placeholder-token' : '');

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
    .replace(/module\.exports\s*=\s*runSection\s*;?/g, '');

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
  h.attachListeners(page);
  await runSection(page, h, { baseUrl: BASE_URL, token: TOKEN, ns: STRESS_NS });
  return JSON.stringify(h.result());
}`;

  const outPath = path.join(outDir, file);
  fs.writeFileSync(outPath, bundle, 'utf8');

  // Offline syntax check via vm.Script (parses the async arrow function)
  new vm.Script(`(${bundle})`, { filename: outPath });
}

console.log(`Generated ${files.length} MCP section(s) in ${outDir}`);
