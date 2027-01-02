'use strict';

// Offline unit test for lib/form-sweep.js and manifests/form-fields.json.
// Includes a lightweight mock page covering text, number, checkbox (incl.
// sr-only), select, button dropdown, and textarea controls.
const assert = require('assert');
const {
  CONTROL_OVERRIDES,
  loadFormFields,
  fieldsForKind,
  candidateIdsForPath,
  candidateLabelsForPath,
  matchControlInSnapshot,
  mapOptionCandidates,
  setField,
  getAtPath,
  flattenLeaves,
  normalizeFieldPoint,
  compareObjectPaths,
  assertNoUnexpectedChanges,
} = require('./form-sweep');

function makeMockLocator(spec) {
  const loc = {
    spec,
    first() { return loc; },
    nth() { return loc; },
    filter() { return loc; },
    async count() { return spec ? 1 : 0; },
    async isVisible() { return Boolean(spec && !spec.hidden); },
    async isChecked() { return Boolean(spec && spec.checked); },
    async evaluate(fn) { return fn({ tagName: spec.tag }); },
    async getAttribute(name) { return (spec && spec.attrs && spec.attrs[name]) || ''; },
    async fill(v) { spec.filled = v; },
    async click() { spec.clicked = (spec.clicked || 0) + 1; if (spec.type === 'checkbox') spec.checked = !spec.checked; },
    async selectOption(v) { spec.selected = v; },
  };
  return loc;
}

function makeMockPage(elements, options) {
  const opts = options || {};
  return {
    locator(sel) {
      if (sel.startsWith('#')) return makeMockLocator(elements[sel.slice(1)] || null);
      if (sel.startsWith('label[for="')) {
        const id = sel.slice('label[for="'.length, -2);
        return makeMockLocator(elements['label:' + id] || null);
      }
      if (sel.includes('aria-expanded="false"')) return makeMockLocator(null);
      if (sel.includes('data-open-draft')) return makeMockLocator(null);
      if (sel.includes('data-portal')) return makeMockLocator(null);
      return makeMockLocator(null);
    },
    getByLabel() { return makeMockLocator(null); },
    getByRole(role, ropts) {
      if (role === 'option' && ropts && opts[ropts.name]) return makeMockLocator(opts[ropts.name]);
      return makeMockLocator(null);
    },
  };
}

async function run() {
  // 1. Override table must stay <= 30 rows across all 10 kinds.
  assert.ok(Object.keys(CONTROL_OVERRIDES).length <= 30, 'CONTROL_OVERRIDES exceeds 30 rows');

  // 2. form-fields.json must include all 10 kinds with sections and branches.
  const data = loadFormFields();
  const expectedKinds = ['Team', 'Role', 'A2APolicy', 'KubeadpConfig', 'Project', 'CronJob', 'Job', 'AgentSession', 'Agent', 'AgentTemplate'];
  for (const kind of expectedKinds) {
    const entry = fieldsForKind(kind);
    assert.ok(entry.leafCount > 0, `${kind} must have leaf fields`);
    assert.ok(Object.keys(entry.sections).length > 0, `${kind} must have sections`);
  }

  // 3. candidateIdsForPath & candidateLabelsForPath derive IDs from the path.
  assert.ok(candidateIdsForPath('Agent', 'spec.worker.a2a.ackSecs').includes('worker-a2a-ackSecs'));
  assert.ok(candidateIdsForPath('Team', 'spec.displayName').includes('team-displayName'));
  assert.ok(candidateLabelsForPath('A2APolicy', 'spec.rules[].effect').includes('Effect'));

  // 4. setField handles text, number, checkbox (incl. sr-only), select, dropdown, textarea.
  const els = {
    'txt': { tag: 'INPUT', attrs: { type: 'text' } },
    'num': { tag: 'INPUT', attrs: { type: 'number' } },
    'chk': { tag: 'INPUT', attrs: { type: 'checkbox', class: 'sr-only' }, checked: false },
    'label:chk': { tag: 'LABEL', attrs: {} },
    'sel': { tag: 'SELECT', attrs: {} },
    'dd': { tag: 'BUTTON', attrs: { role: 'combobox' } },
    'area': { tag: 'TEXTAREA', attrs: {} },
  };
  const page = makeMockPage(els, { alpha: { tag: 'DIV', attrs: {} } });

  const r1 = await setField(page, 'Agent', 'spec.txt', 'hello');
  assert.deepStrictEqual(r1, { ok: true, id: 'txt', controlType: 'text' });
  assert.strictEqual(els.txt.filled, 'hello');

  const r2 = await setField(page, 'Agent', 'spec.num', 42);
  assert.deepStrictEqual(r2, { ok: true, id: 'num', controlType: 'number' });
  assert.strictEqual(els.num.filled, '42');

  const r3 = await setField(page, 'Agent', 'spec.chk', true);
  assert.deepStrictEqual(r3, { ok: true, id: 'chk', controlType: 'checkbox' });
  assert.strictEqual(els['label:chk'].clicked, 1);

  const r4 = await setField(page, 'Agent', 'spec.sel', 'Strict');
  assert.deepStrictEqual(r4, { ok: true, id: 'sel', controlType: 'select' });
  assert.strictEqual(els.sel.selected, 'Strict');

  const r5 = await setField(page, 'Agent', 'spec.dd', 'alpha');
  assert.deepStrictEqual(r5, { ok: true, id: 'dd', controlType: 'dropdown' });

  const r6 = await setField(page, 'Agent', 'spec.area', 'multi\nline');
  assert.deepStrictEqual(r6, { ok: true, id: 'area', controlType: 'textarea' });
  assert.strictEqual(els.area.filled, 'multi\nline');

  // Missing control returns { ok: false, error: "<Kind>.<path>: no control" } without throwing.
  const rMiss = await setField(page, 'Agent', 'spec.noSuchField', 'val');
  assert.strictEqual(rMiss.ok, false);
  assert.strictEqual(rMiss.error, 'Agent.spec.noSuchField: no control');

  // Snapshot matching & TriSelect boolean mapping
  const snap = [
    { id: 'worker-a2a-enabled', tag: 'SELECT', type: '', role: '', ariaLabel: '', label: 'A2A Enabled', options: [{ value: '', label: 'Default' }, { value: 'true', label: 'On' }, { value: 'false', label: 'Off' }] },
  ];
  assert.strictEqual(matchControlInSnapshot(snap, 'Agent', 'spec.worker.a2a.enabled').id, 'worker-a2a-enabled');
  assert.strictEqual(matchControlInSnapshot(snap, 'Agent', 'spec.nonExistent'), null);
  assert.deepStrictEqual(mapOptionCandidates(true), ['true', 'On', 'Enabled', 'Yes']);
  assert.deepStrictEqual(mapOptionCandidates(false), ['false', 'Off', 'Disabled', 'No']);
  const rSnapMiss = await setField(page, 'Agent', 'spec.nonExistent', 'val', snap);
  assert.strictEqual(rSnapMiss.ok, false);
  assert.strictEqual(rSnapMiss.error, 'Agent.spec.nonExistent: no control');

  // 5. getAtPath, flattenLeaves, compareObjectPaths, assertNoUnexpectedChanges.
  const obj = { spec: { displayName: 'Alpha', a2a: { enabled: true }, rules: [{ name: 'r1', effect: 'Allow' }] } };
  assert.strictEqual(getAtPath(obj, 'spec.displayName'), 'Alpha');
  assert.strictEqual(getAtPath(obj, 'spec.rules[0].effect'), 'Allow');
  assert.strictEqual(flattenLeaves(obj, '')['spec.rules[0].name'], 'r1');

  const fakeRunner = {};
  const savedLog = console.log;
  const logged = [];
  console.log = (s) => logged.push(s);
  try {
    compareObjectPaths(fakeRunner, 'Team', { 'spec.displayName': 'Alpha' }, obj, { route: '/teams/create', state: 'create' });
  } finally {
    console.log = savedLog;
  }
  assert.strictEqual(fakeRunner._consoleFields.has(normalizeFieldPoint('Team', 'spec.displayName')), true);
  assert.ok(logged[0].startsWith('WALKPOINT '));

  assertNoUnexpectedChanges('Team', obj, { spec: { displayName: 'Beta', a2a: { enabled: true }, rules: [{ name: 'r1', effect: 'Allow' }] } }, ['spec.displayName']);
  let threw = false;
  try {
    assertNoUnexpectedChanges('Team', obj, { spec: { displayName: 'Beta', a2a: { enabled: false } } }, ['spec.displayName']);
  } catch (_e) {
    threw = true;
  }
  assert.strictEqual(threw, true);

  console.log('form-sweep.test.js: OK');
}

run().catch((err) => {
  console.error(err);
  process.exit(1);
});
