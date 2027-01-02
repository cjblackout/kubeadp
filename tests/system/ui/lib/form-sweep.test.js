'use strict';

// Offline unit test for lib/form-sweep.js and manifests/form-fields.json.
const assert = require('assert');
const {
  loadFormFields,
  fieldsForKind,
  getAtPath,
  flattenLeaves,
  normalizeFieldPoint,
  compareObjectPaths,
  assertNoUnexpectedChanges,
  assertAllFieldsCovered,
} = require('./form-sweep');

function run() {
  const data = loadFormFields();
  assert.ok(data && data.kinds, 'form-fields.json must contain kinds');
  for (const kind of ['Team', 'A2APolicy', 'KubeadpConfig', 'Project', 'CronJob', 'Job', 'Agent', 'AgentTemplate']) {
    const entry = fieldsForKind(kind);
    assert.ok(entry.fieldCount > 0, `${kind} must have CRD fields`);
  }

  // getAtPath & flattenLeaves
  const obj = { spec: { displayName: 'Alpha', a2a: { enabled: true }, rules: [{ name: 'r1', effect: 'Allow' }] } };
  assert.strictEqual(getAtPath(obj, 'spec.displayName'), 'Alpha');
  assert.strictEqual(getAtPath(obj, 'spec.a2a.enabled'), true);
  assert.strictEqual(getAtPath(obj, 'spec.rules[0].effect'), 'Allow');
  assert.strictEqual(getAtPath(obj, 'spec.missing'), undefined);

  const flat = flattenLeaves(obj, '');
  assert.strictEqual(flat['spec.a2a.enabled'], true);
  assert.strictEqual(flat['spec.rules[0].name'], 'r1');

  // compareObjectPaths records console_field points on the runner
  const fakeRunner = {};
  const savedLog = console.log;
  const logged = [];
  console.log = (s) => logged.push(s);
  try {
    compareObjectPaths(fakeRunner, 'Team', { 'spec.displayName': 'Alpha', 'spec.a2a.enabled': true }, obj, { route: '/teams/create', state: 'create' });
  } finally {
    console.log = savedLog;
  }
  assert.strictEqual(fakeRunner._consoleFields.has(normalizeFieldPoint('Team', 'spec.displayName')), true);
  assert.strictEqual(fakeRunner._consoleFields.has('Team.spec.a2a.enabled'), true);
  assert.strictEqual(logged.length, 2);
  assert.ok(logged[0].startsWith('WALKPOINT '));
  const wp = JSON.parse(logged[0].slice('WALKPOINT '.length));
  assert.strictEqual(wp.kind, 'console_field');
  assert.strictEqual(wp.point, 'Team.spec.displayName');

  // assertNoUnexpectedChanges passes when only allowed paths change
  const after = { spec: { displayName: 'Beta', a2a: { enabled: true }, rules: [{ name: 'r1', effect: 'Allow' }] } };
  assertNoUnexpectedChanges('Team', obj, after, ['spec.displayName']);

  // assertNoUnexpectedChanges throws on unexpected default/field change
  let threw = false;
  try {
    assertNoUnexpectedChanges('Team', obj, { spec: { displayName: 'Beta', a2a: { enabled: false } } }, ['spec.displayName']);
  } catch (_e) {
    threw = true;
  }
  assert.strictEqual(threw, true, 'must fail when an unedited field changes');

  // assertAllFieldsCovered throws "<Kind>.<path>: no control" on gaps
  let gapErr = '';
  try {
    assertAllFieldsCovered('Team', ['spec.displayName']);
  } catch (e) {
    gapErr = String(e.message || e);
  }
  assert.ok(gapErr.includes('no control'), 'must report missing controls as "no control"');

  console.log('form-sweep.test.js: OK');
}

run();
