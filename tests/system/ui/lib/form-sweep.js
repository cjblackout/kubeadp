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

// Expand FormShell's "Expand All" button once, plus any remaining closed
// <details> or accordion buttons.
async function expandAllSections(page) {
  const expandBtn = page.getByRole('button', { name: /^Expand All$/i }).first();
  if ((await expandBtn.count().catch(() => 0)) > 0 && await expandBtn.isVisible().catch(() => false)) {
    await expandBtn.click().catch(() => {});
  }
  const toggles = page.locator('button[aria-expanded="false"], details:not([open]) > summary');
  const n = await toggles.count().catch(() => 0);
  for (let i = 0; i < Math.min(n, 30); i++) {
    const el = toggles.nth(i);
    if (await el.isVisible().catch(() => false)) {
      await el.click().catch(() => {});
    }
  }
}

// Backwards-compatible alias.
const expandCollapsedSections = expandAllSections;

// One DOM pass collecting every rendered control's metadata so missing-control
// checks are instantaneous (< 10 ms) instead of timing out per field.
async function snapshotFormControls(page) {
  if (typeof page.evaluate !== 'function') return [];
  return page.evaluate(() => {
    const labelsByFor = {};
    for (const lbl of Array.from(document.querySelectorAll('label[for]'))) {
      const fid = lbl.getAttribute('for');
      if (fid) labelsByFor[fid] = (lbl.innerText || lbl.textContent || '').replace(/\s+/g, ' ').trim();
    }
    const out = [];
    for (const el of Array.from(document.querySelectorAll('input, textarea, select, button[role="combobox"]'))) {
      const tag = (el.tagName || '').toUpperCase();
      const id = el.getAttribute('id') || '';
      const type = (el.getAttribute('type') || '').toLowerCase();
      const role = (el.getAttribute('role') || '').toLowerCase();
      const ariaLabel = el.getAttribute('aria-label') || '';
      const placeholder = el.getAttribute('placeholder') || '';
      const cls = String(el.className || '');
      const label = (id && labelsByFor[id]) || ariaLabel || '';
      const options = tag === 'SELECT'
        ? Array.from(el.options || []).map((o) => ({ value: o.value, label: (o.text || '').trim() }))
        : [];
      out.push({ id, tag, type, role, ariaLabel, label, placeholder, cls, options });
    }
    return out;
  });
}

// Match a control in a pre-captured snapshot (O(1) scan, zero Playwright waits).
function matchControlInSnapshot(snapshot, kind, fieldPath) {
  if (!Array.isArray(snapshot) || snapshot.length === 0) return null;
  const ids = candidateIdsForPath(kind, fieldPath);
  for (const id of ids) {
    const hit = snapshot.find((c) => c.id === id);
    if (hit) return hit;
  }
  const labels = candidateLabelsForPath(kind, fieldPath).map((l) => l.toLowerCase());
  for (const lbl of labels) {
    const hit = snapshot.find((c) => {
      const cl = String(c.label || '').toLowerCase();
      const al = String(c.ariaLabel || '').toLowerCase();
      return (cl && cl === lbl) || (al && al === lbl);
    });
    if (hit) return hit;
  }
  for (const lbl of labels) {
    const hit = snapshot.find((c) => {
      const cl = String(c.label || '').toLowerCase();
      const al = String(c.ariaLabel || '').toLowerCase();
      return (cl && cl.includes(lbl)) || (al && al.includes(lbl));
    });
    if (hit) return hit;
  }
  return null;
}

// Map boolean/raw values onto candidate option labels/values (e.g. TriSelect
// maps true -> "On", false -> "Off").
function mapOptionCandidates(value) {
  if (value === true) return ['true', 'On', 'Enabled', 'Yes'];
  if (value === false) return ['false', 'Off', 'Disabled', 'No'];
  return [String(value)];
}

// Read visible validation/error messages from the page.
async function readValidationMessages(page) {
  if (typeof page.evaluate !== 'function') return [];
  return page.evaluate(() => {
    const seen = new Set();
    const out = [];
    for (const el of Array.from(document.querySelectorAll('[role="alert"], .text-red-600, .text-red-700'))) {
      const t = (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim();
      if (t && t.length <= 240 && !seen.has(t)) {
        seen.add(t);
        out.push(t);
      }
    }
    return out;
  }).catch(() => []);
}

// Fill the required Name textbox by role/label (NameField.tsx:66 uses
// aria-label="Name", not always #name). Throws immediately if absent.
async function setRequiredName(page, name) {
  const byRole = page.getByRole('textbox', { name: /^Name$/i }).first();
  if ((await byRole.count().catch(() => 0)) > 0 && await byRole.isVisible().catch(() => false)) {
    await byRole.fill(name);
    return true;
  }
  const byId = page.locator('#name').first();
  if ((await byId.count().catch(() => 0)) > 0 && await byId.isVisible().catch(() => false)) {
    await byId.fill(name);
    return true;
  }
  const byPlaceholder = page.getByPlaceholder('Object name').first();
  if ((await byPlaceholder.count().catch(() => 0)) > 0 && await byPlaceholder.isVisible().catch(() => false)) {
    await byPlaceholder.fill(name);
    return true;
  }
  const errs = await readValidationMessages(page);
  fail(`Name textbox not found (validation: ${errs.join(' | ') || 'none'})`);
}

// Locate the form's submit button and report visible buttons if missing.
async function findSubmitButton(page) {
  const primary = page.locator('form button[type="submit"]').first();
  if ((await primary.count().catch(() => 0)) > 0 && await primary.isVisible().catch(() => false)) {
    return primary;
  }
  const byName = page.getByRole('button', { name: /^(Create|Save Changes|Save)$/i }).first();
  if ((await byName.count().catch(() => 0)) > 0 && await byName.isVisible().catch(() => false)) {
    return byName;
  }
  return null;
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
async function locateControl(page, kind, fieldPath, snapshot) {
  if (Array.isArray(snapshot)) {
    const hit = matchControlInSnapshot(snapshot, kind, fieldPath);
    if (!hit) return null;
    if (hit.id) {
      return { loc: page.locator('#' + hit.id).first(), id: hit.id, tag: hit.tag, meta: hit };
    }
    if (hit.ariaLabel || hit.label) {
      const lbl = hit.ariaLabel || hit.label;
      return { loc: page.getByLabel(lbl, { exact: false }).first(), id: lbl, tag: hit.tag, meta: hit };
    }
    return null;
  }
  for (const id of candidateIdsForPath(kind, fieldPath)) {
    const loc = page.locator('#' + id).first();
    if ((await loc.count().catch(() => 0)) > 0) {
      const tag = ((await loc.evaluate((e) => e.tagName).catch(() => '')) || '').toUpperCase();
      if (tag && tag !== 'LABEL') return { loc, id, tag, meta: null };
    }
  }
  for (const lbl of candidateLabelsForPath(kind, fieldPath)) {
    const loc = page.getByLabel(lbl, { exact: false }).first();
    if ((await loc.count().catch(() => 0)) > 0) {
      const tag = ((await loc.evaluate((e) => e.tagName).catch(() => '')) || '').toUpperCase();
      if (tag && tag !== 'LABEL') return { loc, id: lbl, tag, meta: null };
    }
  }
  return null;
}

// Generic control setter: discovers the control from the path, uses the
// pre-captured DOM snapshot for O(1) missing-control detection, inspects
// tag/type/role, and fills the value (mapping booleans to TriSelect labels).
// Returns { ok, id, controlType } or { ok: false, error: "Kind.path: no control" }.
async function setField(page, kind, fieldPath, value, snapshot) {
  if (value === undefined || value === null) {
    return { ok: false, error: `${kind}.${fieldPath}: no value in live_values.py` };
  }
  if (!Array.isArray(snapshot)) {
    await expandAllSections(page);
    await ensureListDraft(page, fieldPath);
  }
  const found = await locateControl(page, kind, fieldPath, snapshot);
  if (!found) {
    return { ok: false, error: `${kind}.${fieldPath}: no control` };
  }
  const { loc, id, tag, meta } = found;
  const type = (meta && meta.type) || ((await loc.getAttribute('type').catch(() => '')) || '').toLowerCase();
  const role = (meta && meta.role) || ((await loc.getAttribute('role').catch(() => '')) || '').toLowerCase();

  if (tag === 'INPUT' && type === 'checkbox') {
    const want = Boolean(value);
    const cur = await loc.isChecked().catch(() => false);
    if (cur !== want) {
      const cls = (meta && meta.cls) || (await loc.getAttribute('class').catch(() => '')) || '';
      if (cls.indexOf('sr-only') >= 0 && id) {
        await page.locator(`label[for="${id}"]`).first().click();
      } else {
        await loc.click();
      }
    }
    return { ok: true, id, controlType: 'checkbox' };
  }

  if (tag === 'SELECT') {
    const candidates = mapOptionCandidates(value);
    const opts = (meta && Array.isArray(meta.options) && meta.options) || [];
    for (const c of candidates) {
      const match = opts.find((o) => o.value === c || o.label === c || o.label.toLowerCase() === c.toLowerCase());
      if (match) {
        await loc.selectOption(match.value !== '' ? match.value : { label: match.label });
        return { ok: true, id, controlType: 'select' };
      }
    }
    // If the dropdown offers concrete choices and none matches, pick the first
    // non-empty option only if value was not a boolean mismatch.
    await loc.selectOption(candidates[0]);
    return { ok: true, id, controlType: 'select' };
  }

  if (tag === 'BUTTON' || role === 'combobox') {
    await loc.click();
    const candidates = mapOptionCandidates(value);
    for (const c of candidates) {
      const opt = page.getByRole('option', { name: c }).first();
      if ((await opt.count().catch(() => 0)) > 0) {
        await opt.click();
        return { ok: true, id, controlType: 'dropdown' };
      }
      const btnOpt = page.locator('[data-portal="true"] button, [role="listbox"] button')
        .filter({ hasText: c }).first();
      if ((await btnOpt.count().catch(() => 0)) > 0) {
        await btnOpt.click();
        return { ok: true, id, controlType: 'dropdown' };
      }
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
  expandAllSections,
  expandCollapsedSections,
  snapshotFormControls,
  matchControlInSnapshot,
  mapOptionCandidates,
  readValidationMessages,
  setRequiredName,
  findSubmitButton,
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
