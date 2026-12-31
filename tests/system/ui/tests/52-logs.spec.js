'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes, match } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest } = require('../pages/console-rest');

const NS = env.ns;

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

test('the logs page shows the control-plane log sources and their lines', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);

  // (1) The API lists the control-plane log sources.
  const sr = await consoleRest.get('/system/logs');
  if (!ok200(sr) || !sr.data || !Array.isArray(sr.data.sources) || !sr.data.sources.length) {
    fail('system log sources not answered (status ' + sr.status + ')');
  }
  const sources = sr.data.sources;

  // (2) The page opens with its heading.
  await runner.goto('/logs');
  const heading = p.locator('h1,h2,h3').filter({ hasText: 'Logs' }).first();
  let headingShown = false;
  for (let i = 0; i < 40; i++) {
    headingShown = (await heading.count()) > 0;
    if (headingShown) break;
    await p.waitForTimeout(500);
  }
  equal(headingShown, true, 'the logs page shows a "Logs" heading');

  // (3) The screen loads lines (the default selection is every control source).
  const counter = p.locator('[data-testid="log-line-count"]');
  let counterText = '';
  for (let i = 0; i < 120; i++) {
    counterText = (await counter.innerText().catch(() => '')) || '';
    const m = counterText.match(/(\d+) of (\d+) lines/);
    if (m && parseInt(m[2], 10) > 0) break;
    await p.waitForTimeout(500);
  }
  match(counterText, /\d+ of \d+ lines/, 'the log screen reports its line count');

  // (4) A line the API returns for a source is the line the screen shows.
  const target = sources.find((s) => s.component === 'server') || sources[0];
  const lr = await consoleRest.get(
    '/system/logs/' + encodeURIComponent(target.pod) + '?tail=500'
  );
  if (!ok200(lr) || typeof lr.data !== 'string') {
    fail('pod log tail not answered (status ' + lr.status + ')');
  }
  const lines = lr.data.split('\n').filter((l) => l.trim().length > 0);
  const stable = lines[lines.length - 5] || lines[lines.length - 1];
  const screen = p.locator('[data-testid="log-screen"]');
  let screenText = '';
  for (let i = 0; i < 120; i++) {
    screenText = await screen.innerText().catch(() => '');
    if (screenText.indexOf(stable) >= 0) break;
    await p.waitForTimeout(500);
  }
  includes(screenText, stable, 'a log line the API returns is shown on the log screen');
});
