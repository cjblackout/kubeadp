'use strict';

// The /projects/:namespace/:name surface (ProjectDetailPage): the identity,
// the description, the empty context/agent cards and the delete dialog of a
// project created through the REST API are shown as the API reports them.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');

const NS = env.ns;
const PROJ = 'uitest-68-proj';
const DISPLAY = 'Uitest 68';
const DESC = 'spec 68 project';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('project detail: identity, description and delete dialog of a REST-created project', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: new RegExp(PROJ) }]);
  try {
    const created = await consoleRest.post('/namespaces/' + NS + '/projects', {
      name: PROJ,
      spec: { displayName: DISPLAY, description: DESC },
    });
    if (!ok200(created)) fail('create project refused (status ' + created.status + ')');

    // The controller validates the project; poll until the detail page state
    // is the one the page renders as Valid.
    let got = null;
    for (let i = 0; i < 30; i++) {
      const r = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
      if (ok200(r)) {
        got = r.data;
        if (got.valid) break;
      }
      await p.waitForTimeout(1000);
    }
    if (!got || !got.valid) fail('the project never became valid; last: ' + JSON.stringify(got));
    equal(got.displayName, DISPLAY, 'REST display name');
    equal(got.description, DESC, 'REST description');

    await runner.goto('/projects/' + NS + '/' + PROJ);
    await p.getByRole('heading', { level: 2, name: DISPLAY }).first().waitFor({ state: 'visible', timeout: 15000 });
    const crumb = p.locator('nav[aria-label="Breadcrumb"]');
    await crumb.first().waitFor({ state: 'visible', timeout: 15000 });
    const crumbText = (await crumb.first().innerText()).replace(/\s+/g, ' ');
    includes(crumbText, 'Projects', 'the breadcrumb names the list');
    includes(crumbText, DISPLAY, 'the breadcrumb names the project');
    const nsChip = p.getByTestId('fact-namespace');
    await nsChip.first().waitFor({ state: 'visible', timeout: 15000 });
    includes((await nsChip.first().innerText()).replace(/\s+/g, ' '), NS, 'the namespace chip shows the namespace');

    const mainText = (await p.locator('main').innerText()).replace(/\s+/g, ' ');
    includes(mainText, 'Description', 'the description card is shown');
    includes(mainText, DESC, 'the description card shows the REST description');
    includes(mainText, 'No contexts configured.', 'no contexts: the empty text, not a list');
    includes(mainText, 'No agents attached.', 'no agents: the empty text, not a table');

    // The delete dialog describes what would be removed; cancel keeps the
    // project.
    await p.getByRole('button', { name: 'Delete' }).first().click();
    const dlg = p.locator('[role="alertdialog"]').first();
    await dlg.waitFor({ state: 'visible', timeout: 10000 });
    const dlgText = (await dlg.innerText()).replace(/\s+/g, ' ');
    includes(dlgText, 'Delete Project', 'the dialog titles the deletion');
    includes(dlgText, 'This removes the project "' + PROJ + '"', 'the dialog names the project');
    includes(dlgText, 'shared configuration', 'the dialog names the shared configuration');
    await dlg.getByRole('button', { name: 'Cancel' }).click();
    await dlg.waitFor({ state: 'hidden', timeout: 10000 });

    const still = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
    if (!ok200(still)) fail('cancelling the delete removed the project (status ' + still.status + ')');
  } finally {
    const g = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
    if (ok200(g)) await consoleRest.del('/namespaces/' + NS + '/projects/' + PROJ);
    restore();
  }
});
