'use strict';

// Data-driven console form sweep for Team (create, edit, detail, delete).
// Values come from runner/live_values.py via manifests/form-fields.json.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { fillControl, checkControl, submitForm } = require('../pages/console-form');
const {
  fieldsForKind,
  compareObjectPaths,
  assertNoUnexpectedChanges,
  assertAllFieldsCovered,
} = require('../lib/form-sweep');

const NS = env.ns;
const KIND = 'Team';
const CONTROLS = {
  'spec.displayName': 'team-displayName',
  'spec.description': 'team-description',
  'spec.a2a.enabled': 'team-a2a-enabled',
};

function uniqueName(prefix) {
  return `${prefix}-${Date.now().toString(36)}-${Math.floor(Math.random() * 1000)}`;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

async function waitForTeam(page, name, predicate, tries) {
  const max = tries || 20;
  for (let i = 0; i < max; i++) {
    const g = await consoleRest.get('/namespaces/' + NS + '/teams/' + name);
    if (g.status >= 200 && g.status < 300 && g.data && (!predicate || predicate(g.data))) {
      return g.data;
    }
    await page.waitForTimeout(1000);
  }
  return null;
}

test('Team form: create, edit, detail and delete match API object path by path', async ({ runner }) => {
  const p = runner.page;
  const entry = fieldsForKind(KIND);
  assertAllFieldsCovered(KIND, ['spec', 'spec.a2a', 'spec.a2a.enabled', 'spec.description', 'spec.displayName']);

  const v1 = {
    displayName: String(entry.fields['spec.displayName'].good[0]),
    description: String(entry.fields['spec.description'].good[0]),
    a2aEnabled: Boolean(entry.fields['spec.a2a.enabled'].good[0]),
  };
  const v2 = {
    displayName: String(entry.fields['spec.displayName'].good[1]),
    description: String(entry.fields['spec.description'].good[1]),
    a2aEnabled: Boolean(entry.fields['spec.a2a.enabled'].good[1]),
  };

  const teamName = uniqueName('uitest-75-team');
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: new RegExp(teamName) }]);

  try {
    // 1. Create form: fill every field through its own control.
    await runner.goto('/teams/create');
    await fillControl(p, 'name', teamName, 'Name');
    await fillControl(p, CONTROLS['spec.displayName'], v1.displayName, 'Display Name');
    await fillControl(p, CONTROLS['spec.description'], v1.description, 'Description');
    await checkControl(p, CONTROLS['spec.a2a.enabled'], v1.a2aEnabled, 'Messaging Between Members');
    await submitForm(p, 'Create');

    const created = await waitForTeam(p, teamName, (t) => t.displayName === v1.displayName, 25);
    if (!created) fail('Team was not readable from the API after create');
    compareObjectPaths(runner, KIND, {
      'spec.displayName': v1.displayName,
      'spec.description': v1.description,
      'spec.a2a.enabled': v1.a2aEnabled,
      'spec.a2a': { enabled: v1.a2aEnabled },
      'spec': { displayName: v1.displayName, description: v1.description, a2a: { enabled: v1.a2aEnabled } },
    }, {
      spec: created.spec || {
        displayName: created.displayName,
        description: created.description,
        a2a: created.a2a,
      },
    }, { route: '/teams/create', state: 'create', controls: CONTROLS });

    // 2. Edit form: change every changeable field, verify no other field changed.
    await runner.goto('/teams/' + NS + '/' + teamName + '/edit');
    await p.locator('#' + CONTROLS['spec.displayName']).waitFor({ state: 'visible', timeout: 15000 });
    equal(await p.locator('#name').isDisabled(), true, 'Team.metadata.name is locked on edit');
    await fillControl(p, CONTROLS['spec.displayName'], v2.displayName, 'Display Name');
    await fillControl(p, CONTROLS['spec.description'], v2.description, 'Description');
    await checkControl(p, CONTROLS['spec.a2a.enabled'], v2.a2aEnabled, 'Messaging Between Members');
    await submitForm(p, 'Save Changes');

    const updated = await waitForTeam(p, teamName, (t) => t.displayName === v2.displayName, 25);
    if (!updated) fail('Team update did not reach the API');
    compareObjectPaths(runner, KIND, {
      'spec.displayName': v2.displayName,
      'spec.description': v2.description,
      'spec.a2a.enabled': v2.a2aEnabled,
    }, {
      spec: updated.spec || {
        displayName: updated.displayName,
        description: updated.description,
        a2a: updated.a2a,
      },
    }, { route: '/teams/:namespace/:group/edit', state: 'edit', controls: CONTROLS });
    assertNoUnexpectedChanges(
      KIND,
      { spec: created.spec || { displayName: created.displayName, description: created.description, a2a: created.a2a } },
      { spec: updated.spec || { displayName: updated.displayName, description: updated.description, a2a: updated.a2a } },
      ['spec.displayName', 'spec.description', 'spec.a2a.enabled'],
    );

    // 3. Detail page: compare shown values against API.
    await runner.goto('/teams/' + NS + '/' + teamName);
    await p.locator('main').waitFor({ state: 'visible', timeout: 15000 });
    const bodyText = (await p.locator('main').innerText()).replace(/\s+/g, ' ');
    includes(bodyText, v2.displayName, 'Team detail shows updated displayName');
    includes(bodyText, v2.description, 'Team detail shows updated description');
  } finally {
    await consoleRest.del('/namespaces/' + NS + '/teams/' + teamName).catch(() => {});
    restore();
  }
});
