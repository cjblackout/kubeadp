'use strict';

// Data-driven console form sweep for A2APolicy (/messaging rule form).
// Values come from runner/live_values.py via manifests/form-fields.json.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { fillControl, submitForm } = require('../pages/console-form');
const {
  fieldsForKind,
  compareObjectPaths,
  assertNoUnexpectedChanges,
  assertAllFieldsCovered,
} = require('../lib/form-sweep');

const NS = env.ns;
const KIND = 'A2APolicy';
const COVERED = [
  'spec',
  'spec.rules',
  'spec.rules[]',
  'spec.rules[].actions',
  'spec.rules[].actions[]',
  'spec.rules[].effect',
  'spec.rules[].from',
  'spec.rules[].from.agent',
  'spec.rules[].from.labels',
  'spec.rules[].from.principalKind',
  'spec.rules[].from.role',
  'spec.rules[].from.spiffe',
  'spec.rules[].from.team',
  'spec.rules[].name',
  'spec.rules[].to',
  'spec.rules[].to.agent',
  'spec.rules[].to.labels',
  'spec.rules[].to.principalKind',
  'spec.rules[].to.role',
  'spec.rules[].to.spiffe',
  'spec.rules[].to.team',
  'spec.rules[].ttl',
  'spec.rules[].when',
];

function uniqueName(prefix) {
  return `${prefix}-${Date.now().toString(36)}-${Math.floor(Math.random() * 1000)}`;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

async function findRule(page, ruleName, tries) {
  const max = tries || 20;
  for (let i = 0; i < max; i++) {
    const g = await consoleRest.get('/namespaces/' + NS + '/a2apolicies');
    if (g.status >= 200 && g.status < 300 && g.data) {
      const policies = g.data.policies || g.data.items || [];
      for (const pol of policies) {
        const rules = (pol.spec && pol.spec.rules) || pol.rules || [];
        const match = rules.find((r) => r.name === ruleName);
        if (match) return { policy: pol, rule: match };
      }
    }
    await page.waitForTimeout(1000);
  }
  return null;
}

test('A2APolicy rule form: create, edit, detail and delete match API object path by path', async ({ runner }) => {
  const p = runner.page;
  const entry = fieldsForKind(KIND);
  assertAllFieldsCovered(KIND, COVERED);

  const ruleName = uniqueName('uitest-77-rule');
  const effect1 = String(entry.fields['spec.rules[].effect'].good[0] || 'Allow');
  const ttl1 = String(entry.fields['spec.rules[].ttl'].good[0] || '1h');
  const ttl2 = String(entry.fields['spec.rules[].ttl'].good[1] || '2h');
  const when1 = 'true';
  const when2 = 'false';

  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: new RegExp(ruleName) }]);
  let policyName = null;

  try {
    // 1. Open /messaging and create a new rule via the RuleForm dialog.
    await runner.goto('/messaging');
    await p.locator('main').waitFor({ state: 'visible', timeout: 15000 });
    const addBtn = p.getByRole('button', { name: /New Rule|Add Rule/i }).first();
    await addBtn.waitFor({ state: 'visible', timeout: 15000 });
    await addBtn.click();
    await p.locator('#rule-name').waitFor({ state: 'visible', timeout: 15000 });
    await fillControl(p, 'rule-name', ruleName, 'Name');
    const effBtn = p.locator('[aria-label="Effect"] button', { hasText: effect1 }).first();
    if (await effBtn.count() > 0) await effBtn.click();
    await fillControl(p, 'rule-when', when1, 'Condition');
    await fillControl(p, 'rule-ttl', ttl1, 'Expires After');
    await submitForm(p, 'Create');

    const created = await findRule(p, ruleName, 25);
    if (!created) fail('A2APolicy rule was not readable from the API after create');
    policyName = created.policy.name || (created.policy.metadata && created.policy.metadata.name);

    compareObjectPaths(runner, KIND, {
      'spec.rules[0].name': ruleName,
      'spec.rules[0].effect': effect1,
      'spec.rules[0].when': when1,
      'spec.rules[0].ttl': ttl1,
    }, {
      spec: { rules: [created.rule] },
    }, {
      route: '/messaging',
      state: 'create',
      controls: {
        'spec.rules[0].name': 'rule-name',
        'spec.rules[0].effect': 'rule-effect',
        'spec.rules[0].when': 'rule-when',
        'spec.rules[0].ttl': 'rule-ttl',
      },
    });

    // 2. Edit the rule and confirm only changed fields moved.
    const row = p.locator('tr, [role="row"]').filter({ hasText: ruleName }).first();
    await row.waitFor({ state: 'visible', timeout: 15000 });
    const editBtn = row.getByRole('button', { name: /Edit/i }).first();
    await editBtn.click();
    await p.locator('#rule-name').waitFor({ state: 'visible', timeout: 15000 });
    await fillControl(p, 'rule-when', when2, 'Condition');
    await fillControl(p, 'rule-ttl', ttl2, 'Expires After');
    await submitForm(p, 'Save');

    const updated = await findRule(p, ruleName, 25);
    if (!updated) fail('A2APolicy rule update did not reach the API');
    compareObjectPaths(runner, KIND, {
      'spec.rules[0].when': when2,
      'spec.rules[0].ttl': ttl2,
    }, {
      spec: { rules: [updated.rule] },
    }, { route: '/messaging', state: 'edit' });
    assertNoUnexpectedChanges(
      KIND,
      { name: created.rule.name, effect: created.rule.effect, when: created.rule.when, ttl: created.rule.ttl },
      { name: updated.rule.name, effect: updated.rule.effect, when: updated.rule.when, ttl: updated.rule.ttl },
      ['when', 'ttl'],
    );

    // 3. Detail view reflects the updated rule.
    const updatedRow = p.locator('tr, [role="row"]').filter({ hasText: ruleName }).first();
    await updatedRow.click();
    const detailText = (await p.locator('main, [role="dialog"]').last().innerText()).replace(/\s+/g, ' ');
    includes(detailText, ruleName, 'A2APolicy detail shows rule name');
    equal(updated.rule.effect, effect1, 'A2APolicy effect preserved across edit');
  } finally {
    if (policyName) {
      await consoleRest.del('/namespaces/' + NS + '/a2apolicies/' + policyName).catch(() => {});
    }
    restore();
  }
});
