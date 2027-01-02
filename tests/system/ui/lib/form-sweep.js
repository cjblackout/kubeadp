'use strict';

// Shared data-driven helpers for the single generated console form-sweep spec
// (tests/75-form-fields.spec.js).
//
// - Fields & exclusive branches come from manifests/form-fields.json (generated
//   from surfaces.py + runner/live_values.py — no second value table).
// - Objects are read directly from the Kubernetes API server via the `k8s`
//   fixture (`readApiObject`), never from the console's own REST view.
// - `setField` discovers controls from the path itself (mirroring
//   ui/src/forms/specFields.tsx: id = idPrefix + path.replace(/\./g, '-')),
//   opens collapsed sections/groups, clicks "+" to add list entries, and detects
//   control type by tag/role/attributes.
// - Only genuine console deviations live in CONTROL_OVERRIDES (<= 30 rows).

const fs = require('fs');
const path = require('path');
const { equal, deepEqual, fail } = require('./assert');

const FORM_FIELDS_PATH = path.join(__dirname, '..', 'manifests', 'form-fields.json');
let _cache = null;

// Single override table for genuine console deviations only (max 30 rows).
const CONTROL_OVERRIDES = {
  'Team.spec.displayName': { id: 'team-displayName', why: 'IdentityFields prefixes team-' },
  'Team.spec.description': { id: 'team-description', why: 'IdentityFields prefixes team-' },
  'Team.spec.a2a.enabled': { id: 'team-a2a-enabled', why: 'TeamForm prefixes team-' },
  'A2APolicy.spec.rules[].name': { id: 'rule-name', why: 'RuleForm uses rule- prefix' },
  'A2APolicy.spec.rules[].when': { id: 'rule-when', why: 'RuleForm uses rule- prefix' },
  'A2APolicy.spec.rules[].ttl': { id: 'rule-ttl', why: 'RuleForm uses rule- prefix' },
  'A2APolicy.spec.rules[].effect': { label: 'Effect', why: 'RuleForm renders Allow/Deny button group' },
  'KubeadpConfig.spec.observability.openTelemetry.headers{}.value': { id: 'otel-header-value', why: 'ConfigForm uses otel- prefix' },
  'KubeadpConfig.spec.agentDefaults.imagePullSecrets[].name': { id: 'config-pull-secrets', why: 'ConfigForm uses config- prefix' },
  'Role.rules[].apiGroups[]': { label: 'API Groups', why: 'RoleForm uses RBAC RulesEditor' },
  'Role.rules[].resources[]': { label: 'Resources', why: 'RoleForm uses RBAC RulesEditor' },
  'Role.rules[].verbs[]': { label: 'Verbs', why: 'RoleForm uses RBAC RulesEditor' },
};

function loadFormFields() {
  if (!_cache) _cache = JSON.parse(fs.readFileSync(FORM_FIELDS_PATH, 'utf8'));
  return _cache;
}

function fieldsForKind(kind) {
  const data = loadFormFields();
  const entry = data.kinds && data.kinds[kind];
  if (!entry) fail('form-fields.json has no entry for kind ' + kind);
  return entry;
}

// Mirror ui/src/forms/specFields.tsx: id = idPrefix + path.replace(/\./g, '-').
function candidateIdsForPath(kind, fieldPath) {
  const ov = CONTROL_OVERRIDES[`${kind}.${fieldPath}`];
  const ids = [];
  if (ov && ov.id) ids.push(ov.id);
  const stripped = String(fieldPath)
    .replace(/^spec\./, '')
    .replace(/\[\]/g, '')
    .replace(/\{\}/g, '');
  const hyphen = stripped.replace(/\./g, '-');
  const lastSeg = stripped.split('.').pop();
  const kindLow = String(kind).toLowerCase();
  ids.push(hyphen);
  ids.push(`${kindLow}-${hyphen}`);
  if (lastSeg && lastSeg !== hyphen) ids.push(lastSeg);
  // Common sub-editor prefixes from ui/src/components/*.tsx
  for (const pfx of ['context-', 'external-', 'external-key-', 'external-store-', 'form-access-', 'instructions-', 'rule-', 'otel-']) {
    ids.push(`${pfx}${lastSeg}`);
  }
  return Array.from(new Set(ids));
}

function humanizeSegment(seg) {
  return String(seg || '')
    .replace(/\[\]|\{\}/g, '')
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/[-_]/g, ' ')
    .replace(/^./, (c) => c.toUpperCase())
    .trim();
}

function candidateLabelsForPath(kind, fieldPath) {
  const ov = CONTROL_OVERRIDES[`${kind}.${fieldPath}`];
  const labels = [];
  if (ov && ov.label) labels.push(ov.label);
  const parts = String(fieldPath).replace(/^spec\./, '').split('.');
  const last = parts[parts.length - 1];
  if (last) labels.push(humanizeSegment(last));
  if (parts.length >= 2) {
    labels.push(`${humanizeSegment(parts[parts.length - 2])} ${humanizeSegment(last)}`);
  }
  return Array.from(new Set(labels));
}

// Open any collapsed section/details/accordion that could contain a control.
async function expandCollapsedSections(page) {
  const toggles = page.locator('button[aria-expanded="false"], details:not([open]) > summary');
  const n = await toggles.count().catch(() => 0);
  for (let i = 0; i < Math.min(n, 20); i++) {
    const el = toggles.nth(i);
    if (await el.isVisible().catch(() => false)) {
      await el.click().catch(() => {});
    }
  }
}

// For list paths (`[]`), click the Add/+ button if an editor draft is not yet open.
async function ensureListDraft(page, fieldPath) {
  if (String(fieldPath).indexOf('[]') < 0) return;
  const openDraft = page.locator('[role="region"][data-open-draft]');
  if ((await openDraft.count().catch(() => 0)) > 0) return;
  const listSeg = String(fieldPath).split('[]')[0].split('.').pop();
  const label = humanizeSegment(listSeg).replace(/s$/, '');
  const addBtn = page.getByRole('button', { name: new RegExp(`^(\\+\\s*)?Add\\b.*${label}|^\\+$`, 'i') }).first();
  if ((await addBtn.count().catch(() => 0)) > 0 && await addBtn.isVisible().catch(() => false)) {
    await addBtn.click().catch(() => {});
  }
}

// Locate a control by candidate IDs first, then by accessible label.
async function locateControl(page, kind, fieldPath) {
  for (const id of candidateIdsForPath(kind, fieldPath)) {
    const loc = page.locator('#' + id).first();
    if ((await loc.count().catch(() => 0)) > 0) {
      const tag = ((await loc.evaluate((e) => e.tagName).catch(() => '')) || '').toUpperCase();
      if (tag && tag !== 'LABEL') return { loc, id, tag };
    }
  }
  for (const lbl of candidateLabelsForPath(kind, fieldPath)) {
    const loc = page.getByLabel(lbl, { exact: false }).first();
    if ((await loc.count().catch(() => 0)) > 0) {
      const tag = ((await loc.evaluate((e) => e.tagName).catch(() => '')) || '').toUpperCase();
      if (tag && tag !== 'LABEL') return { loc, id: lbl, tag };
    }
  }
  return null;
}

// Generic control setter: discovers the control from the path, opens its
// section / list editor, inspects tag/type/role, and fills the value.
// Returns { ok, id, controlType } or { ok: false, error: "Kind.path: no control" }.
async function setField(page, kind, fieldPath, value) {
  if (value === undefined || value === null) {
    return { ok: false, error: `${kind}.${fieldPath}: no value in live_values.py` };
  }
  await expandCollapsedSections(page);
  await ensureListDraft(page, fieldPath);
  const found = await locateControl(page, kind, fieldPath);
  if (!found) {
    return { ok: false, error: `${kind}.${fieldPath}: no control` };
  }
  const { loc, id, tag } = found;
  const type = ((await loc.getAttribute('type').catch(() => '')) || '').toLowerCase();
  const role = ((await loc.getAttribute('role').catch(() => '')) || '').toLowerCase();

  if (tag === 'INPUT' && type === 'checkbox') {
    const want = Boolean(value);
    const cur = await loc.isChecked().catch(() => false);
    if (cur !== want) {
      const cls = (await loc.getAttribute('class').catch(() => '')) || '';
      if (cls.indexOf('sr-only') >= 0 && id) {
        await page.locator(`label[for="${id}"]`).first().click();
      } else {
        await loc.click();
      }
    }
    return { ok: true, id, controlType: 'checkbox' };
  }

  if (tag === 'SELECT') {
    await loc.selectOption(String(value));
    return { ok: true, id, controlType: 'select' };
  }

  if (tag === 'BUTTON' || role === 'combobox') {
    await loc.click();
    const opt = page.getByRole('option', { name: String(value) }).first();
    if ((await opt.count().catch(() => 0)) > 0) {
      await opt.click();
      return { ok: true, id, controlType: 'dropdown' };
    }
    const btnOpt = page.locator('[data-portal="true"] button, [role="listbox"] button')
      .filter({ hasText: String(value) }).first();
    if ((await btnOpt.count().catch(() => 0)) > 0) {
      await btnOpt.click();
      return { ok: true, id, controlType: 'dropdown' };
    }
    return { ok: false, error: `${kind}.${fieldPath}: option ${JSON.stringify(value)} not found` };
  }

  if (tag === 'INPUT' && type === 'number') {
    await loc.fill(String(value));
    return { ok: true, id, controlType: 'number' };
  }

  if (tag === 'TEXTAREA' || tag === 'INPUT') {
    const text = typeof value === 'object' ? JSON.stringify(value) : String(value);
    await loc.fill(text);
    return { ok: true, id, controlType: tag === 'TEXTAREA' ? 'textarea' : 'text' };
  }

  return { ok: false, error: `${kind}.${fieldPath}: unsupported control <${tag.toLowerCase()}>` };
}

// Read the real Kubernetes API server object via the `k8s` fixture.
async function readApiObject(k8s, kind, ns, name) {
  return k8s.resourceCR(kind, ns, name);
}

// Resolve a dot-path like 'spec.a2a.enabled' or 'spec.rules[0].effect'.
function getAtPath(obj, dotPath) {
  const parts = String(dotPath)
    .replace(/\[(\d+)\]/g, '.$1')
    .split('.')
    .filter(Boolean);
  let cur = obj;
  for (const part of parts) {
    if (cur === null || cur === undefined || typeof cur !== 'object') return undefined;
    if (!(part in cur)) return undefined;
    cur = cur[part];
  }
  return cur;
}

function flattenLeaves(obj, prefix, out) {
  const res = out || {};
  if (obj === null || obj === undefined || typeof obj !== 'object') return res;
  if (Array.isArray(obj)) {
    obj.forEach((v, i) => flattenLeaves(v, `${prefix}[${i}]`, res));
    return res;
  }
  for (const k of Object.keys(obj)) {
    const p = prefix ? `${prefix}.${k}` : k;
    const v = obj[k];
    if (v !== null && typeof v === 'object') {
      flattenLeaves(v, p, res);
    } else {
      res[p] = v;
    }
  }
  return res;
}

function normalizeFieldPoint(kind, fieldPath) {
  return `${kind}.${fieldPath}`;
}

function recordConsoleField(runner, kind, fieldPath, controlId, route, state) {
  const point = normalizeFieldPoint(kind, fieldPath);
  if (runner) {
    if (!runner._consoleFields) runner._consoleFields = new Set();
    runner._consoleFields.add(point);
  }
  console.log(`WALKPOINT ${JSON.stringify({
    control: controlId || fieldPath,
    route: route || '',
    state: state || 'set',
    kind: 'console_field',
    point,
    ok: true,
  })}`);
}

function compareValue(actual, expected, label) {
  if (expected !== null && typeof expected === 'object') {
    deepEqual(actual, expected, label);
  } else {
    equal(actual, expected, label);
  }
}

// Compare every expected { path: value } entry against actualObj read back
// from the API server, and record each compared path as a console_field proof.
function compareObjectPaths(runner, kind, expectedMap, actualObj, opts) {
  const route = (opts && opts.route) || '';
  const state = (opts && opts.state) || 'set';
  const controls = (opts && opts.controls) || {};
  const prefix = (opts && opts.prefix) || '';
  for (const fieldPath of Object.keys(expectedMap)) {
    const expected = expectedMap[fieldPath];
    const readPath = fieldPath.replace(/^\$\./, '').replace(/\[\]/g, '[0]');
    const actual = getAtPath(actualObj, readPath);
    const label = `${kind}.${fieldPath}${prefix ? ' (' + prefix + ')' : ''}`;
    compareValue(actual, expected, label);
    recordConsoleField(runner, kind, fieldPath, controls[fieldPath] || fieldPath, route, state);
  }
}

// Verify an edit did not alter any field outside allowedPaths or introduce
// unrequested defaults.
function assertNoUnexpectedChanges(kind, beforeObj, afterObj, allowedPaths) {
  const allowed = new Set(allowedPaths || []);
  const b = flattenLeaves(beforeObj || {}, '');
  const a = flattenLeaves(afterObj || {}, '');
  const all = new Set([...Object.keys(b), ...Object.keys(a)]);
  for (const p of all) {
    if (allowed.has(p)) continue;
    if (p === 'status' || p.indexOf('status.') === 0) continue;
    if (p === 'metadata.resourceVersion' || p === 'metadata.generation' || p === 'metadata.managedFields') continue;
    if (b[p] !== a[p]) {
      fail(`${kind}.${p}: unexpected change during edit (before=${JSON.stringify(b[p])} after=${JSON.stringify(a[p])})`);
    }
  }
}

function assertAllFieldsCovered(kind, coveredPaths) {
  const entry = fieldsForKind(kind);
  const have = new Set(coveredPaths || []);
  const missing = Object.keys(entry.fields).filter((p) => !have.has(p));
  if (missing.length > 0) {
    fail(missing.map((p) => `${kind}.${p}: no control`).join('; '));
  }
}

module.exports = {
  FORM_FIELDS_PATH,
  CONTROL_OVERRIDES,
  loadFormFields,
  fieldsForKind,
  candidateIdsForPath,
  candidateLabelsForPath,
  expandCollapsedSections,
  ensureListDraft,
  setField,
  readApiObject,
  getAtPath,
  flattenLeaves,
  normalizeFieldPoint,
  recordConsoleField,
  compareObjectPaths,
  assertNoUnexpectedChanges,
  assertAllFieldsCovered,
};
