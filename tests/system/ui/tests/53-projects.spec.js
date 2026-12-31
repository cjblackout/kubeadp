'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, match } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { ProjectsPage } = require('../pages/projects.page');

const NS = env.ns;
const PROJ = 'uitest-53-proj';
const DISPLAY = 'Uitest 53 Proj';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('the project list shows the created project and the delete dialog removes it', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-53-/ }]);
  try {
    // (1) Create the project through the API.
    const cr = await consoleRest.post('/namespaces/' + NS + '/projects', {
      name: PROJ,
      spec: { displayName: DISPLAY, description: 'uitest 53 project' },
    });
    if (cr.status !== 200 && cr.status !== 201) fail('project create refused (status ' + cr.status + ')');
    let proj = null;
    for (let i = 0; i < 30; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
      if (ok200(g)) {
        proj = g.data;
        if (proj.valid === true) break;
      }
      await p.waitForTimeout(3000);
    }
    if (!proj) fail('project not readable after create');
    const valid = proj.valid === true;
    const nContexts =
      (proj.repos || []).length +
      (proj.contexts || []).length +
      ((proj.spec && (proj.spec.skills || []).length) || 0);

    // (2) The list shows the project with the API's values.
    const projects = new ProjectsPage(runner, p, NS);
    await projects.openList();
    const filter = p.getByPlaceholder('Filter projects by name or description');
    if ((await filter.count()) > 0) await filter.fill(PROJ);
    const row = projects.row(PROJ);
    let shown = false;
    for (let i = 0; i < 30; i++) {
      shown = await row.isVisible().catch(() => false);
      if (shown) break;
      await p.waitForTimeout(1000);
    }
    equal(shown, true, 'created project row shown on the projects page');

    const headers = await p.locator('table[aria-label="Projects"] thead th').allInnerTexts();
    const idx = {};
    headers.forEach((h, i) => { idx[h.trim()] = i; });
    ['Name', 'State', 'Contexts', 'Agents', 'Age'].forEach((h) => {
      if (idx[h] === undefined) fail('projects table has no ' + h + ' column');
    });
    const cells = await row.locator('td').allInnerTexts();
    equal(cells[idx['Name']].trim(), DISPLAY, 'project name cell vs API');
    equal(cells[idx['State']].trim(), valid ? 'Valid' : 'Pending', 'project state cell vs API');
    equal(cells[idx['Contexts']].trim(), String(nContexts), 'project contexts cell vs API');
    equal(cells[idx['Agents']].trim(), String((proj.agents || []).length), 'project agents cell vs API');
    match(cells[idx['Age']].trim(), /\S/, 'project age cell is shown');

    // (3) The delete dialog names the project and warns about the effect.
    const del = row.getByRole('button', { name: 'Delete ' + PROJ });
    if ((await del.count()) === 0) fail('no delete control on the project row');
    await del.click();
    const dlg = p.locator('[role=alertdialog], [role=dialog]').last();
    let dlgShown = false;
    for (let i = 0; i < 20; i++) {
      dlgShown = await dlg.isVisible().catch(() => false);
      if (dlgShown) break;
      await p.waitForTimeout(500);
    }
    equal(dlgShown, true, 'delete dialog shown for the project');
    const dlgText = await dlg.innerText();
    includes(dlgText, 'Are you sure you want to delete project "' + PROJ + '"?', 'delete dialog names the project');
    includes(dlgText, 'This action cannot be undone.', 'delete dialog warns about the effect');
    await dlg.getByRole('button', { name: 'Delete', exact: true }).click();

    // (4) The API agrees.
    let gone = false;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
      if (g.status === 404) {
        gone = true;
        break;
      }
      await p.waitForTimeout(2000);
    }
    equal(gone, true, 'project 404 after delete');
  } finally {
    const g = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
    if (ok200(g)) await consoleRest.del('/namespaces/' + NS + '/projects/' + PROJ);
    restore();
  }
});
