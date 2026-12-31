'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env, engineDisplayName } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { chooseOption, submitForm } = require('../pages/console-form');

const NS = env.ns;
const TPL = 'uitest-64-opencode';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('the template edit form prefills from the API, round-trips the engine, then deletes it', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-64-/ }]);
  try {
    // 1. Create the case's own template through the API.
    const cr = await consoleRest.post('/namespaces/' + NS + '/agenttemplates', { metadata: { name: TPL }, spec: { engine: 'opencode' } });
    if (cr.status !== 200 && cr.status !== 201) fail('the template create was refused (status ' + cr.status + ': ' + String(cr.data) + ')');
    let t = null;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agenttemplates/' + TPL);
      if (ok200(g) && g.data) { t = g.data; break; }
      await p.waitForTimeout(2000);
    }
    if (!t) fail('the template was not readable after creation');

    // 2. Open the edit page: the heading names the template, the API values are prefilled, the name is locked.
    await runner.goto('/templates/' + NS + '/' + TPL + '/edit');
    let heading = null;
    for (let i = 0; i < 20; i++) {
      const texts = await p.locator('main h1, main h2, main h3').allInnerTexts();
      heading = texts.map((x) => x.trim()).find((x) => x.indexOf('Edit') === 0) || null;
      if (heading) break;
      await p.waitForTimeout(1000);
    }
    if (!heading) fail('the template edit page did not show a form heading');
    equal(heading, 'Edit ' + TPL, 'the edit heading names the template');
    const name = p.locator('#name');
    for (let i = 0; i < 15; i++) {
      if (await name.count() > 0 && (await name.inputValue().catch(() => '')) === TPL) break;
      await p.waitForTimeout(1000);
    }
    if (await name.count() === 0) fail('the template edit form did not show a name field');
    equal(await name.inputValue(), TPL, 'the template name is prefilled');
    equal(await name.isDisabled(), true, 'the template name is locked in the edit form');
    const eng = p.locator('#engine');
    for (let i = 0; i < 15; i++) {
      if (await eng.count() > 0 && ((await eng.innerText().catch(() => '')).indexOf(engineDisplayName(t.engine || 'opencode')) >= 0)) break;
      await p.waitForTimeout(1000);
    }
    if (await eng.count() === 0) fail('the template edit form did not show an engine field');
    includes((await eng.innerText()).replace(/\s+/g, ' '), engineDisplayName(t.engine || 'opencode'), 'the engine is prefilled from the API');

    // 3. Change the engine; the saved value reaches the API.
    await chooseOption(p, 'engine', 'Claude Code', 'the template engine');
    await submitForm(p, 'Save Changes');
    for (let i = 0; i < 20; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agenttemplates/' + TPL);
      if (ok200(g) && g.data && g.data.engine === 'claude-code') break;
      await p.waitForTimeout(3000);
    }
    const g2 = await consoleRest.get('/namespaces/' + NS + '/agenttemplates/' + TPL);
    equal(g2.data && g2.data.engine, 'claude-code', 'the saved engine reaches the API');

    // 4. Re-open the form, restore the original engine, and verify the API again.
    await runner.goto('/templates/' + NS + '/' + TPL + '/edit');
    for (let i = 0; i < 15; i++) {
      if (await eng.count() > 0 && ((await eng.innerText().catch(() => '')).indexOf('Claude Code') >= 0)) break;
      await p.waitForTimeout(1000);
    }
    await chooseOption(p, 'engine', engineDisplayName(t.engine || 'opencode'), 'the template engine');
    await submitForm(p, 'Save Changes');
    for (let i = 0; i < 20; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agenttemplates/' + TPL);
      if (ok200(g) && g.data && g.data.engine === (t.engine || 'opencode')) break;
      await p.waitForTimeout(3000);
    }
    const g3 = await consoleRest.get('/namespaces/' + NS + '/agenttemplates/' + TPL);
    equal(g3.data && g3.data.engine, t.engine || 'opencode', 'the restored engine reaches the API');

    // 5. Delete the template from the list; the API then 404s.
    await runner.goto('/templates');
    const row = p.locator('table[aria-label="Templates"] tbody tr').filter({ has: p.locator('a[href="/templates/' + NS + '/' + TPL + '"]') });
    for (let i = 0; i < 15; i++) {
      if (await row.count() > 0) break;
      await p.waitForTimeout(2000);
    }
    if (await row.count() === 0) fail('the template row is not shown for the delete step');
    await row.first().locator('button[title="Delete ' + TPL + '"]').first().click();
    const dlg = p.locator('[role=alertdialog], [role=dialog]').last();
    for (let i = 0; i < 10; i++) {
      if (await dlg.count() > 0 && await dlg.isVisible().catch(() => false)) break;
      await p.waitForTimeout(500);
    }
    if (await dlg.count() === 0) fail('the template delete dialog did not appear');
    includes((await dlg.innerText()).replace(/\s+/g, ' '), 'This action cannot be undone.', 'the delete dialog warns it is final');
    await dlg.locator('button', { hasText: 'Delete' }).last().click();
    let gone = null;
    for (let i = 0; i < 15; i++) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agenttemplates/' + TPL);
      if (g.status === 404) { gone = g; break; }
      await p.waitForTimeout(2000);
    }
    if (!gone) {
      const g = await consoleRest.get('/namespaces/' + NS + '/agenttemplates/' + TPL);
      equal(g.status, 404, 'the template is gone from the API after the delete');
    }
  } finally {
    await consoleRest.del('/namespaces/' + NS + '/agenttemplates/' + TPL);
    restore();
  }
});
