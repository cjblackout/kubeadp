'use strict';
// lint-matrix.js — validates matrix.yaml against the coverage rules.
//
// Rules enforced (a hole fails the run):
//  1. structural: version/engine/surfaces, cases -> spec files bijection
//     with tests/*.spec.js (no orphan spec, no dangling case id).
//  2. every key in routes/detail_tabs/crd_fields/controls carries a case id
//     or `unsupported`; required keys (below) must all be present.
//  3. rows: unique capabilities, exactly 4 surface cells, each a case id or
//     `unsupported`; an `unsupported` cell must carry a `#` reason comment;
//     no capability may be unsupported on every surface (a capability with
//     no case is a hole).
//  4. every case id must be used at least once.
//
// The parser is deliberately a minimal line parser for the exact matrix
// format above — no YAML dependency.

const fs = require('fs');
const path = require('path');
const { execFileSync } = require('child_process');

function loadSurfaces() {
  const envPath = process.env.KUBEADP_SURFACES_JSON;
  if (envPath) {
    if (!fs.existsSync(envPath)) {
      throw new Error(`KUBEADP_SURFACES_JSON points to missing file: ${envPath}`);
    }
    return JSON.parse(fs.readFileSync(envPath, 'utf8'));
  }

  const surfacesPy = path.resolve(__dirname, '..', '..', 'coverage', 'surfaces.py');
  if (fs.existsSync(surfacesPy)) {
    const raw = execFileSync('python3', ['-B', '-I', surfacesPy, '--json'], { encoding: 'utf8' });
    return JSON.parse(raw);
  }

  const bundledPath = path.join(__dirname, 'lib', 'surfaces.generated.json');
  if (fs.existsSync(bundledPath)) {
    return JSON.parse(fs.readFileSync(bundledPath, 'utf8'));
  }

  throw new Error(
    `Cannot load UI route surfaces: neither ${surfacesPy} (repo checkout) nor ` +
      `${bundledPath} / env KUBEADP_SURFACES_JSON (packaged mode) is available. ` +
      `Generate it with: python3 -B -I tests/coverage/surfaces.py --json > tests/system/ui/lib/surfaces.generated.json`
  );
}

function normalizeRoutePattern(route) {
  return String(route || '')
    .replace(/\{[^}]+\}/g, ':param')
    .replace(/:[^/]+/g, ':param')
    .replace(/\/+$/, '') || '/';
}

const SUITES = ['dashboard', 'rest', 'crd', 'fs'];
const REQUIRED_ROUTES = ['/jobs', '/jobs/create', '/jobs/{ns}/{name}'];
const REQUIRED_TABS = ['overview', 'diff', 'files', 'todo', 'logs', 'yaml'];
const REQUIRED_CRD_FIELDS = [
  'metadata.name',
  'metadata.namespace',
  'spec.description',
  'spec.agentRef.name',
  'status.phase',
  'status.jobId',
  'status.podName',
  'status.worker.status',
  'status.worker.commit',
];
const REQUIRED_CONTROLS = [
  'tab-nav',
  'create-form-namespace',
  'create-form-name',
  'create-form-agent',
  'create-form-description',
  'create-form-submit',
  'create-form-timeout',
  'job-stop',
  'job-delete',
  'jobs-filter',
  'action-retry',
  'action-message',
  'action-interrupt',
  'action-kill',
  'action-commit',
  'action-discard',
  'action-review',
  'action-compact',
  'action-fork',
  'action-pause',
  'action-resume',
  'action-unrevert',
  'action-clean',
  'action-export',
  'theme-toggle',
];

const errors = [];
function err(msg) {
  errors.push(msg);
}

function parseMatrix(file) {
  const text = fs.readFileSync(file, 'utf8');
  const lines = text.split('\n');
  const doc = {
    version: null,
    engine: null,
    surfaces: [],
    cases: {},
    routes: {},
    detail_tabs: {},
    crd_fields: {},
    controls: {},
    rows: [],
  };
  let section = null;

  for (let i = 0; i < lines.length; i += 1) {
    const raw = lines[i];
    const line = raw.replace(/\t/g, '  ');
    if (!line.trim() || line.trim().startsWith('#')) continue;

    if (line.startsWith('version:')) {
      doc.version = line.slice(8).trim();
      section = null;
      continue;
    }
    if (line.startsWith('engine:')) {
      doc.engine = line.slice(7).trim();
      section = null;
      continue;
    }
    if (line.startsWith('surfaces:')) {
      const inner = line.slice(9).trim().replace(/^\[|\]$/g, '');
      doc.surfaces = inner.split(',').map((s) => s.trim()).filter(Boolean);
      section = null;
      continue;
    }
    if (/^  [a-z_]+:$/.test(line) || /^[a-z_]+:$/.test(line)) {
      section = line.trim().replace(':', '');
      continue;
    }
    if (section && line.startsWith('  - ')) {
      const body = line.slice(4);
      const commentIdx = commentStart(body);
      const objText = (commentIdx === -1 ? body : body.slice(0, commentIdx))
        .trim()
        .replace(/^\{/, '')
        .replace(/\}$/, '')
        .trim();
      const comment = commentIdx === -1 ? '' : body.slice(commentIdx + 1).trim();
      const row = { capability: null, cells: {}, comment, raw: line };
      for (const part of objText.split(',')) {
        const kv = part.split(':');
        if (kv.length < 2) {
          err(`matrix row is not key:value pairs: ${line.trim()}`);
          continue;
        }
        const k = kv[0].trim();
        const v = kv.slice(1).join(':').trim();
        if (k === 'capability') row.capability = v;
        else if (SUITES.includes(k)) row.cells[k] = v;
        else err(`matrix row has unknown key '${k}': ${line.trim()}`);
      }
      doc.rows.push(row);
      continue;
    }
    if (section && line.startsWith('  ') && line.includes(':')) {
      const idx = line.indexOf(':');
      const k = line.slice(2, idx).trim();
      const rest = line.slice(idx + 1);
      const commentIdx = commentStart(rest);
      const v = (commentIdx === -1 ? rest : rest.slice(0, commentIdx)).trim();
      const comment = commentIdx === -1 ? '' : rest.slice(commentIdx + 1).trim();
      if (section === 'cases') doc.cases[k] = v;
      else if (section === 'routes') doc.routes[k] = v;
      else if (section === 'detail_tabs') doc.detail_tabs[k] = v;
      else if (section === 'crd_fields') doc.crd_fields[k] = v;
      else if (section === 'controls') doc.controls[k] = v;
      else err(`unknown matrix section '${section}' (line ${i + 1})`);
      if (v === 'unsupported' && !comment) {
        err(`matrix ${section} key '${k}' is unsupported without a # reason`);
      }
      continue;
    }
    if (!section && !line.startsWith(' ')) {
      // stray top-level token
      err(`unexpected matrix line: ${line.trim()}`);
    }
  }
  return doc;
}

// First '#' that starts a comment (not inside a quoted string).
function commentStart(s) {
  let inQuote = false;
  for (let i = 0; i < s.length; i += 1) {
    const c = s[i];
    if (c === "'" || c === '"') inQuote = !inQuote;
    if (c === '#' && !inQuote) return i;
  }
  return -1;
}

function main() {
  const dir = path.join(__dirname);
  const doc = parseMatrix(path.join(dir, 'matrix.yaml'));

  if (String(doc.version) !== '1') err(`version must be 1, got '${doc.version}'`);
  if (doc.engine !== 'dashboard') err(`engine must be 'dashboard', got '${doc.engine}'`);
  if (JSON.stringify(doc.surfaces) !== JSON.stringify(SUITES)) {
    err(`surfaces must be exactly [${SUITES.join(', ')}]`);
  }

  // cases -> spec files bijection
  const caseIds = Object.keys(doc.cases).sort();
  const specFiles = fs
    .readdirSync(path.join(dir, 'tests'))
    .filter((f) => f.endsWith('.spec.js'))
    .sort();
  const caseFiles = Object.values(doc.cases).map((f) => path.basename(f)).sort();
  for (const f of specFiles) {
    if (!caseFiles.includes(f)) err(`spec file with no matrix case entry: ${f}`);
  }
  for (const f of caseFiles) {
    if (!fs.existsSync(path.join(dir, 'tests', f))) err(`matrix case points to missing spec: ${f}`);
    if (!specFiles.includes(f)) err(`matrix case points to non-spec file: ${f}`);
  }
  if (caseFiles.length !== caseIds.length) err('duplicate case file entries');

  const known = new Set([...caseIds, 'unsupported']);
  const usedCases = new Set();

  function checkMap(section, obj, required) {
    for (const key of required) {
      if (!(key in obj)) err(`${section} is missing required key '${key}'`);
    }
    for (const [key, val] of Object.entries(obj)) {
      if (!known.has(val)) err(`${section} key '${key}' has invalid value '${val}'`);
      if (val !== 'unsupported') usedCases.add(val);
    }
  }
  checkMap('routes', doc.routes, REQUIRED_ROUTES);
  // Cross-check routes against the single surface registry (tests/coverage/surfaces.py --json).
  const surfaces = loadSurfaces();
  const knownUiRoutes = new Set(
    (surfaces.ui_routes || []).map((r) => normalizeRoutePattern(r.route))
  );
  for (const route of Object.keys(doc.routes)) {
    const norm = normalizeRoutePattern(route);
    if (!knownUiRoutes.has(norm)) {
      err(`routes key '${route}' does not match any route in ui/src/App.tsx (via surfaces.py)`);
    }
  }
  checkMap('detail_tabs', doc.detail_tabs, REQUIRED_TABS);
  checkMap('crd_fields', doc.crd_fields, REQUIRED_CRD_FIELDS);
  checkMap('controls', doc.controls, REQUIRED_CONTROLS);

  // rows
  const seenCaps = new Set();
  for (const row of doc.rows) {
    if (!row.capability || row.capability === 'unsupported') {
      err(`row without a capability: ${row.raw.trim()}`);
      continue;
    }
    if (seenCaps.has(row.capability)) err(`duplicate capability '${row.capability}'`);
    seenCaps.add(row.capability);
    const missing = SUITES.filter((s) => !(s in row.cells));
    if (missing.length) {
      err(`capability '${row.capability}' missing surfaces: ${missing.join(', ')}`);
    }
    const extra = Object.keys(row.cells).filter((s) => !SUITES.includes(s));
    if (extra.length) {
      err(`capability '${row.capability}' has unknown surfaces: ${extra.join(', ')}`);
    }
    let allUnsupported = true;
    for (const s of SUITES) {
      const v = row.cells[s];
      if (v === undefined) continue;
      if (!known.has(v)) {
        err(`capability '${row.capability}' surface ${s} has invalid value '${v}'`);
        continue;
      }
      if (v === 'unsupported') {
        if (!row.comment || row.comment === '') {
          err(`capability '${row.capability}' surface ${s} is unsupported without a # reason`);
        }
      } else {
        allUnsupported = false;
        usedCases.add(v);
      }
    }
    if (allUnsupported) {
      err(`capability '${row.capability}' has no case on any surface — coverage hole`);
    }
  }

  for (const id of caseIds) {
    if (!usedCases.has(id)) err(`case '${id}' is never used by any row/route/control`);
  }

  if (errors.length) {
    console.error('matrix.yaml FAIL:');
    for (const e of errors) console.error('  - ' + e);
    process.exit(1);
  }
  console.log(
    `matrix.yaml OK: ${doc.rows.length} capabilities, ${caseIds.length} cases, ` +
      `routes ${Object.keys(doc.routes).length}, tabs ${Object.keys(doc.detail_tabs).length}, ` +
      `crd fields ${Object.keys(doc.crd_fields).length}, controls ${Object.keys(doc.controls).length}`
  );
}

main();
