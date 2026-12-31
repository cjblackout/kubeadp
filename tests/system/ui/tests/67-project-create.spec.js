'use strict';

// The project create form (/projects/create): a user names a project, gives it
// a display name and a description, and the console creates it and lands on the
// project detail, which shows exactly what the API stores.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { ProjectsPage } = require('../pages/projects.page');

const NS = env.ns;
const PROJ = 'uitest-67-proj';
const DISPLAY = 'Uitest 67';
const DESC = 'spec 67 project created through the console';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('project create: the form creates the project and the detail shows what the API stores', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: new RegExp(PROJ) }]);
  try {
    const posts = [];
    await p.route('**/api/v1/namespaces/' + NS + '/projects', (route) => {
      const req = route.request();
      if (req.method() === 'POST') {
        try {
          posts.push(JSON.parse(req.postData() || '{}'));
        } catch (e) {
          // not our create
        }
      }
      return route.continue();
    });

    const proj = new ProjectsPage(runner, p, NS);
    await proj.openCreate();
    await proj.fillName(PROJ);
    await proj.fillDisplayName(DISPLAY);
    await proj.fillDescription(DESC);
    await proj.chooseNamespace(NS);
    await proj.submit('Create');
    await runner.toastText(new RegExp('Project "' + PROJ + '" created'));
    equal(posts.length, 1, 'one create request');
    equal(posts[0].name, PROJ, 'the create carries the typed name');

    // The form lands on the detail of the created project.
    await p.waitForURL('**/projects/' + NS + '/' + PROJ, { timeout: 15000 });

    // The project exists and is valid before the detail assertions.
    let got = null;
    for (let i = 0; i < 30; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
      if (ok200(g)) {
        got = g.data;
        if (got.valid) break;
      }
      await p.waitForTimeout(1000);
    }
    if (!got || !got.valid) fail('project ' + PROJ + ' never became valid');
    equal(got.displayName, DISPLAY, 'REST display name');
    equal(got.description, DESC, 'REST description');

    // The detail heading is the display name; the badge is Valid; the typed
    // description is shown; no contexts or agents yet.
    await p.getByRole('heading', { name: DISPLAY, level: 2 }).first().waitFor({ state: 'visible', timeout: 15000 });
    await p.getByRole('main').getByText('Valid', { exact: true }).first().waitFor({ state: 'visible', timeout: 15000 });
    const mainText = (await p.locator('main').innerText()).replace(/\s+/g, ' ');
    includes(mainText, DESC, 'the detail shows the typed description');
    includes(mainText, 'No contexts configured.', 'a fresh project has no contexts');
    includes(mainText, 'No agents attached.', 'a fresh project has no agents');
  } finally {
    const g = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
    if (ok200(g)) {
      await consoleRest.del('/namespaces/' + NS + '/projects/' + PROJ);
    }
    restore();
  }
});
