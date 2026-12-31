'use strict';

// The /messaging surface: a user evaluates access between two agents, allows
// one action between them with a rule, sees the decision flip on both the
// panel and the server, and removes the rule again. Every decision the page
// shows is compared with the /a2a/can-message REST answer.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');

const NS = env.ns;
const RULE = 'uitest-66-send';

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

// Pick the case's principal: the fixture agent when it is in the directory,
// otherwise the first agent-kind entry.
async function pickPrincipal() {
  const r = await consoleRest.get('/a2a/v1/directory?namespace=' + NS);
  if (!ok200(r) || !Array.isArray(r.data.entries)) fail('directory refused or malformed (status ' + r.status + ')');
  const agents = r.data.entries.filter((e) => e.kind === 'agent');
  const mine = agents.find((e) => e.agent === env.agentName || e.name === env.agentName) || agents[0];
  if (!mine) fail('the directory has no agent-kind entry to test against');
  return mine.namespace + '/' + mine.name;
}

// Fill a picker input (typing opens its listbox) and click the matching option.
async function pickPrincipalIn(p, dialog, label, principal) {
  const input = dialog.getByLabel(label);
  await input.fill(principal);
  const escaped = principal.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  await dialog.getByRole('listbox').getByRole('option', { name: new RegExp(escaped) }).click();
  const value = await input.inputValue();
  equal(value, principal, label + ' shows the picked principal');
}

async function sendDecision(panel, principal) {
  // The 'Send' row of the decisions table: [label, decision, matched rule].
  // Scoped to the panel: once a rule exists, the Rules table row of that rule
  // contains a 'Send' actions cell too and would win an unscoped .first().
  const row = panel.getByRole('row', { name: /Send/ }).first();
  await row.waitFor({ state: 'visible', timeout: 15000 });
  return (await row.innerText()).replace(/\s+/g, ' ');
}

async function canMessage(principal) {
  const r = await consoleRest.get(
    '/namespaces/' + NS + '/a2a/can-message?from=' + encodeURIComponent(principal) +
    '&to=' + encodeURIComponent(principal) + '&fromKind=agent&toKind=agent&action=send');
  if (!ok200(r)) fail('can-message refused (status ' + r.status + ')');
  return r.data;
}

test('messaging: a rule allows one action between agents and removing it restores the deny', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);
  const restore = patchAllows(runner, [{ status: 404, re: /\/a2apolicies\/uitest-66-send\/?$/ }]);
  try {
    const principal = await pickPrincipal();

    await runner.goto('/messaging');
    await p.getByRole('heading', { name: 'Messaging' }).first().waitFor({ state: 'visible', timeout: 15000 });

    // The Rules tab (default) always ends with the Default deny row.
    const defRow = p.getByRole('row', { name: /Default/ }).first();
    await defRow.waitFor({ state: 'visible', timeout: 15000 });
    includes((await defRow.innerText()).replace(/\s+/g, ' '), 'Deny', 'the Default row is the deny fallback');

    // 1) No rule: the panel denies 'Send' between the agent and itself.
    await p.getByRole('button', { name: 'Test Access' }).click();
    const panel = p.getByRole('dialog', { name: 'Test Access' });
    await panel.waitFor({ state: 'visible', timeout: 15000 });
    await pickPrincipalIn(p, panel, 'Source', principal);
    await pickPrincipalIn(p, panel, 'Destination', principal);
    const deniedRow = await sendDecision(panel, principal);
    includes(deniedRow, 'Deny', 'default deny shows on the panel');
    includes(deniedRow, 'Default', 'the default deny names the Default rule');
    const cm1 = await canMessage(principal);
    equal(cm1.allowed, false, 'REST agrees: send is not allowed');
    await p.keyboard.press('Escape');

    // 2) Create the rule: allow send, source restricted to the agent kind.
    await p.getByRole('button', { name: 'New Rule' }).click();
    const form = p.getByRole('dialog', { name: 'New Rule' });
    await form.waitFor({ state: 'visible', timeout: 15000 });
    await form.locator('#rule-name').fill(RULE);
    const effectGroup = form.getByRole('group', { name: 'Effect' });
    equal(await effectGroup.getByRole('button', { name: 'Allow' }).getAttribute('aria-pressed'), 'true', 'the effect defaults to Allow');
    await form.getByRole('button', { name: 'Restrict Source' }).click();
    await form.getByLabel('Source: attribute 1 type').selectOption({ label: 'Type' });
    await form.getByLabel('Source: type 1').selectOption({ label: 'agent' });
    await form.getByLabel('All Actions').uncheck();
    await form.getByLabel('Send').check();
    await form.getByRole('button', { name: 'Create' }).click();
    await runner.toastText(new RegExp(RULE + ' saved'));

    // REST readback: the policy is named after its rule and carries it.
    const pol = await consoleRest.get('/namespaces/' + NS + '/a2apolicies');
    if (!ok200(pol)) fail('a2apolicies list refused (status ' + pol.status + ')');
    const item = (pol.data.items || []).find((x) => x.name === RULE);
    if (!item) fail('policy ' + RULE + ' is not in the a2apolicies list');
    const rule = (item.spec.rules || [])[0];
    equal(rule.name, RULE, 'policy carries its rule');
    equal(rule.effect, 'Allow', 'rule effect');
    equal(rule.from.principalKind, 'agent', 'rule source kind');
    equal((rule.actions || []).join(','), 'send', 'rule actions');

    // The Rules tab now shows the custom row.
    let row = null;
    for (let i = 0; i < 30 && !row; i++) {
      const l = p.getByRole('row', { name: new RegExp(RULE) }).first();
      if (await l.count().catch(() => 0)) row = l;
      else await p.waitForTimeout(1000);
    }
    if (!row) fail('the rule row never appeared in the Rules tab');
    const rowText = (await row.innerText()).replace(/\s+/g, ' ');
    includes(rowText, 'Allow', 'rule row effect');
    includes(rowText, 'Custom', 'rule row origin');

    // 3) The same panel now allows 'Send' and names the matched rule.
    await p.getByRole('button', { name: 'Test Access' }).click();
    const panel2 = p.getByRole('dialog', { name: 'Test Access' });
    await panel2.waitFor({ state: 'visible', timeout: 15000 });
    await pickPrincipalIn(p, panel2, 'Source', principal);
    await pickPrincipalIn(p, panel2, 'Destination', principal);
    const allowedRow = await sendDecision(panel2, principal);
    includes(allowedRow, 'Allow', 'the panel allows send');
    includes(allowedRow, RULE, 'the panel names the matched rule');
    const cm2 = await canMessage(principal);
    equal(cm2.allowed, true, 'REST agrees: send is allowed');
    equal(cm2.rule, RULE, 'REST names the matched rule');
    await p.keyboard.press('Escape');

    // 4) Delete the rule: the deny comes back.
    row = p.getByRole('row', { name: new RegExp(RULE) }).first();
    await row.getByRole('button', { name: 'Delete rule' }).click();
    const confirm = p.getByRole('alertdialog').or(p.getByRole('dialog', { name: 'Delete Rule' })).first();
    await confirm.waitFor({ state: 'visible', timeout: 15000 });
    includes((await confirm.innerText()), 'Delete the rule "' + RULE + '"', 'the delete dialog names the rule');
    await confirm.getByRole('button', { name: 'Delete' }).click();
    await runner.toastText(new RegExp(RULE + ' deleted'));

    await p.getByRole('button', { name: 'Test Access' }).click();
    const panel3 = p.getByRole('dialog', { name: 'Test Access' });
    await panel3.waitFor({ state: 'visible', timeout: 15000 });
    await pickPrincipalIn(p, panel3, 'Source', principal);
    await pickPrincipalIn(p, panel3, 'Destination', principal);
    includes(await sendDecision(panel3, principal), 'Deny', 'removing the rule restores the deny');
    const cm3 = await canMessage(principal);
    equal(cm3.allowed, false, 'REST agrees: send is denied again');
  } finally {
    const g = await consoleRest.get('/namespaces/' + NS + '/a2apolicies/' + RULE);
    if (ok200(g)) await consoleRest.del('/namespaces/' + NS + '/a2apolicies/' + RULE);
    restore();
  }
});
