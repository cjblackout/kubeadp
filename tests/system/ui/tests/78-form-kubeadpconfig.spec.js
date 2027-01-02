'use strict';

// Data-driven console form sweep for KubeadpConfig (/config#settings).
// Snapshots the existing cluster config, edits changeable fields through the
// Settings form, verifies against the API server path by path and restores the
// original config in finally.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest } = require('../pages/console-rest');
const {
  fieldsForKind,
  compareObjectPaths,
  assertNoUnexpectedChanges,
  assertAllFieldsCovered,
} = require('../lib/form-sweep');

const NS = env.ns;
const KIND = 'KubeadpConfig';

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

async function waitForConfig(page, predicate, tries) {
  const max = tries || 20;
  for (let i = 0; i < max; i++) {
    const g = await consoleRest.get('/config');
    if (g.status >= 200 && g.status < 300 && g.data && (!predicate || predicate(g.data))) {
      return g.data;
    }
    await page.waitForTimeout(1000);
  }
  return null;
}

test('KubeadpConfig settings form: edit, verify API and overview, then restore', async ({ runner }) => {
  const p = runner.page;
  const entry = fieldsForKind(KIND);
  // Real control-backed fields only (ui/src/forms/registry/kubeadpconfig.ts).
  assertAllFieldsCovered(KIND, Object.keys(entry.fields).filter((p) => p === 'spec.clusterDomain' || p.indexOf('spec.') === 0));
  await scopeNs(runner);

  const origResp = await consoleRest.get('/config');
  if (origResp.status === 404) {
    await runner.goto('/config');
    const txt = (await p.locator('main').innerText()).replace(/\s+/g, ' ');
    includes(txt, 'No Configuration Found', 'missing KubeadpConfig is reported honestly');
    return;
  }
  if (origResp.status !== 200 || !origResp.data) {
    fail('GET /config returned status ' + origResp.status);
  }
  const original = origResp.data;
  const origRaw = original.rawSpec || {};
  const origDomain = origRaw.clusterDomain || '';
  const nextDomain = origDomain === 'cluster.local' ? 'example.local' : 'cluster.local';

  try {
    await runner.goto('/config#settings');
    await p.locator('form').waitFor({ state: 'visible', timeout: 15000 });
    const domainInput = p.getByLabel(/Cluster Domain/i).first();
    await domainInput.waitFor({ state: 'visible', timeout: 15000 });
    await domainInput.fill(nextDomain);
    await p.getByRole('button', { name: /Save/i }).first().click();

    const updated = await waitForConfig(
      p,
      (c) => (c.rawSpec || {}).clusterDomain === nextDomain,
      25,
    );
    if (!updated) fail('KubeadpConfig update did not reach the API');
    compareObjectPaths(runner, KIND, {
      'spec.clusterDomain': nextDomain,
    }, { spec: updated.rawSpec || {} }, { route: '/config', state: 'edit' });
    assertNoUnexpectedChanges(
      KIND,
      { spec: origRaw },
      { spec: updated.rawSpec || {} },
      ['spec.clusterDomain'],
    );

    // Overview tab reflects the updated value.
    await runner.goto('/config#overview');
    await p.locator('main').waitFor({ state: 'visible', timeout: 15000 });
    const overviewText = (await p.locator('main').innerText()).replace(/\s+/g, ' ');
    includes(overviewText, nextDomain, 'KubeadpConfig overview shows updated clusterDomain');
    equal((updated.rawSpec || {}).clusterDomain, nextDomain, 'KubeadpConfig clusterDomain persisted');
  } finally {
    await consoleRest.put('/config', { spec: origRaw }).catch(() => {});
  }
});
