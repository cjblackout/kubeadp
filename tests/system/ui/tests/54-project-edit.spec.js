'use strict';

const { test } = require('./fixtures.js');
const { fail, equal } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { ProjectsPage } = require('../pages/projects.page');
const { fillControl, submitForm } = require('../pages/console-form');

const NS = env.ns;
const PROJ = 'uitest-54-proj';
const DISPLAY = 'Uitest 54';
const DESC = 'original 54 description';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

async function readProject(p) {
  for (let i = 0; i < 30; i++) {
    const g = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
    if (ok200(g)) return g.data;
    await p.waitForTimeout(2000);
  }
  return null;
}

test('the project edit form prefills from the API and the save round-trips the display name', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-54-/ }]);
  try {
    // (1) Create the project through the API.
    const cr = await consoleRest.post('/namespaces/' + NS + '/projects', {
      name: PROJ,
      spec: { displayName: DISPLAY, description: DESC },
    });
    if (cr.status !== 200 && cr.status !== 201) fail('project create refused (status ' + cr.status + ')');
    let proj = await readProject(p);
    if (!proj) fail('project not readable after create');

    // (2) The edit page prefills from the API answer.
    const projects = new ProjectsPage(runner, p, NS);
    await projects.openEdit(PROJ);
    const heading = p.locator('h1,h2,h3').filter({ hasText: 'Edit' }).first();
    let headingText = '';
    for (let i = 0; i < 40; i++) {
      if ((await heading.count()) > 0) {
        headingText = (await heading.innerText()) || '';
        break;
      }
      await p.waitForTimeout(500);
    }
    equal(headingText.trim(), 'Edit ' + PROJ, 'project edit heading names the project');

    const nameI = p.locator('#name');
    equal(await nameI.inputValue(), PROJ, 'name input prefilled with the project name');
    equal(await nameI.isDisabled(), true, 'name input disabled in edit');

    const dn = p.locator('#project-displayName');
    let dnValue = '';
    for (let i = 0; i < 30; i++) {
      dnValue = await dn.inputValue().catch(() => '');
      if (dnValue === (proj.displayName || '')) break;
      await p.waitForTimeout(500);
    }
    equal(dnValue, proj.displayName || '', 'display name prefilled from the API');
    equal(await p.locator('#project-description').inputValue().catch(() => ''), proj.description || '', 'description prefilled from the API');

    // (3) The save changes the display name; the API answers the change.
    await fillControl(p, 'project-displayName', DISPLAY + ' edited', 'display name');
    await submitForm(p, 'Save Changes');
    let edited = false;
    for (let i = 0; i < 20; i++) {
      proj = await readProject(p);
      if (proj && (proj.displayName || '') === DISPLAY + ' edited') {
        edited = true;
        break;
      }
      await p.waitForTimeout(3000);
    }
    equal(edited, true, 'display name persisted after save');

    // (4) The round-trip: restore the original display name.
    await projects.openEdit(PROJ);
    let dnVisible = false;
    for (let i = 0; i < 40; i++) {
      dnVisible = await p.locator('#project-displayName').isVisible().catch(() => false);
      if (dnVisible) break;
      await p.waitForTimeout(500);
    }
    equal(dnVisible, true, 'display name control shown on the re-opened edit page');
    await fillControl(p, 'project-displayName', DISPLAY, 'display name');
    await submitForm(p, 'Save Changes');
    let restored = false;
    for (let i = 0; i < 20; i++) {
      proj = await readProject(p);
      if (proj && (proj.displayName || '') === DISPLAY) {
        restored = true;
        break;
      }
      await p.waitForTimeout(3000);
    }
    equal(restored, true, 'display name restored after second save');
  } finally {
    const g = await consoleRest.get('/namespaces/' + NS + '/projects/' + PROJ);
    if (ok200(g)) await consoleRest.del('/namespaces/' + NS + '/projects/' + PROJ);
    restore();
  }
});
