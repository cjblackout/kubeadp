'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, match } = require('../lib/assert');
const { env, engineDisplayName } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');

const NS = env.ns;
const TPL = 'uitest-63-opencode';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

// Port of the console's template scope label.
function templateScope(t) {
  if (t.teamRef) return 'Team ' + t.teamRef.name;
  if (t.projectRef) return 'Project ' + t.projectRef.name;
  return 'Every Agent';
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('the templates list shows the template the API reports, then deletes it', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /uitest-63-/ }]);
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
    equal(t.engine, 'opencode', 'the API returns the engine the template was created with');

    // 2. Open the page and find the row of the created template.
    await runner.goto('/templates');
    const heading = p.locator('h2', { hasText: 'Templates' }).first();
    for (let i = 0; i < 15; i++) {
      if (await heading.count() > 0) break;
      await p.waitForTimeout(1000);
    }
    if (await heading.count() === 0) fail('the templates page did not show its heading');
    const filter = p.locator('input[placeholder="Filter templates by name"]');
    if (await filter.count() > 0) await filter.fill(TPL);
    const row = p.locator('table[aria-label="Templates"] tbody tr').filter({ has: p.locator('a[href="/templates/' + NS + '/' + TPL + '"]') });
    for (let i = 0; i < 15; i++) {
      if (await row.count() > 0) break;
      await p.waitForTimeout(2000);
    }
    if (await row.count() === 0) fail('the created template row is not shown on the templates page');

    // 3. Every column of the row against the API answer.
    const head = await p.locator('table[aria-label="Templates"] thead th').allInnerTexts();
    const idx = {};
    head.forEach((h, i) => { idx[h.trim()] = i; });
    ['Name', 'Engine', 'Used By', 'Agents', 'Age'].forEach((col) => {
      if (idx[col] === undefined) fail('the templates table has no ' + col + ' column');
    });
    const cells = await row.first().locator('td').allInnerTexts();
    equal(cells[idx['Name']].trim(), TPL, 'the Name cell shows the template name from the API');
    equal(cells[idx['Engine']].trim(), engineDisplayName(t.engine || 'opencode'), 'the Engine cell names the engine from the API');
    equal(cells[idx['Used By']].trim(), templateScope(t), 'the Used By cell matches the API scope');
    equal(cells[idx['Agents']].trim(), String(t.agentCount || 0), 'the Agents cell counts the API agents');
    match(cells[idx['Age']], /\S/, 'the Age cell is filled');

    // 4. Delete through the row button; the dialog names the template; the API then 404s.
    const del = row.first().locator('button[title="Delete ' + TPL + '"]');
    if (await del.count() === 0) fail('the template row offers no delete button');
    await del.first().click();
    const dlg = p.locator('[role=alertdialog], [role=dialog]').last();
    for (let i = 0; i < 10; i++) {
      if (await dlg.count() > 0 && await dlg.isVisible().catch(() => false)) break;
      await p.waitForTimeout(500);
    }
    if (await dlg.count() === 0) fail('the template delete dialog did not appear');
    const dt = (await dlg.innerText()).replace(/\s+/g, ' ');
    includes(dt, 'Are you sure you want to delete template "' + TPL + '"?', 'the delete dialog names the template');
    includes(dt, 'This action cannot be undone.', 'the delete dialog warns it is final');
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
