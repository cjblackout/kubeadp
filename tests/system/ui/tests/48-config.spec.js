'use strict';

// Case 48: the cluster configuration page (/config). Every section the page
// renders and every setting label and value it shows must match the config
// answer (its raw spec), using the console's own label and value rules.
// Without a cluster configuration the page shows the "no configuration"
// state instead.

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest } = require('../pages/console-rest');

const NS = env.ns;

// The console's ConfigOverview rules (ui/src/components/ConfigOverview.tsx).
const SECTIONS = [
  { title: 'System', keys: ['systemImage', 'clusterDomain', 'cleanup'] },
  { title: 'Proxy', keys: ['proxy'] },
  { title: 'Observability', keys: ['observability'] },
  { title: 'Agent Defaults', keys: ['agentDefaults'] },
  { title: 'Job Execution', keys: ['workerDefaults'] },
  { title: 'Job Defaults', keys: ['jobDefaults'] },
  { title: 'Messaging Audit', keys: ['a2a'] },
];
const SILENT = ['systemImage', 'proxy', 'openTelemetry', 'observability', 'agentDefaults', 'workerDefaults', 'jobDefaults', 'cleanup'];
const WORDS = { a2a: 'A2A', api: 'API', ca: 'CA', gc: 'GC', http: 'HTTP', https: 'HTTPS', id: 'ID', llm: 'LLM', mcp: 'MCP', ttl: 'TTL', url: 'URL' };

function settingLabel(path) {
  return path
    .filter((part, i) => i === path.length - 1 || SILENT.indexOf(part) < 0)
    .map((part) =>
      part
        .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
        .replace(/([A-Z])([A-Z][a-z])/g, '$1 $2')
        .split(/[\s-]+/)
        .map((w) => WORDS[w.toLowerCase()] || w.charAt(0).toUpperCase() + w.slice(1))
        .join(' '),
    )
    .join(' / ');
}

function settingsOf(value, path) {
  path = path || [];
  if (value === undefined || value === null || value === '') return [];
  if (typeof value === 'boolean') return [[path, value ? 'On' : 'Off']];
  if (Array.isArray(value)) {
    if (value.every((entry) => typeof entry !== 'object')) {
      return value.length > 0 ? [[path, value.join(', ')]] : [];
    }
    const out = [];
    value.forEach((entry, i) => {
      out.push.apply(out, settingsOf(entry, path.concat(String(i + 1))));
    });
    return out;
  }
  if (typeof value === 'object') {
    const out = [];
    Object.keys(value).forEach((key) => {
      if (path[path.length - 1] === 'headers' && value[key] && value[key].value) {
        out.push([path.concat(key), 'Set']);
      } else {
        out.push.apply(out, settingsOf(value[key], path.concat(key)));
      }
    });
    return out;
  }
  return [[path, String(value)]];
}

test.describe('cluster configuration page — sections and values (case 48)', () => {
  test('the config page shows what the config answer reports', async ({ runner }) => {
    const p = runner.page;
    await p.addInitScript((ns) => {
      document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
    }, NS);

    const cfg = await consoleRest.get('/config');
    if (cfg.status === 404) {
      await runner.goto('/config');
      const h = p.locator('h1, h2, h3').filter({ hasText: 'Found' }).first();
      let heading = '';
      for (let i = 0; i < 30 && !heading; i += 1) {
        heading = (await h.textContent().catch(() => '')).trim();
        if (!heading) await p.waitForTimeout(500);
      }
      if (!heading) fail('the config page shows no not-found heading');
      equal(heading, 'No Configuration Found', 'the config page names the missing configuration');
      const body = await p.locator('body').innerText().catch(() => '');
      includes(body, 'No KubeadpConfig resource exists', 'the config page explains the missing configuration');
      return;
    }
    if (cfg.status !== 200) fail('config get: status ' + cfg.status);
    const config = cfg.data || {};

    await runner.goto('/config');
    const h2 = p.getByRole('heading', { name: /Configuration/ }).first();
    let htext = '';
    for (let i = 0; i < 30 && !htext; i += 1) {
      htext = (await h2.textContent().catch(() => '')).trim();
      if (!htext) await p.waitForTimeout(500);
    }
    if (!htext) fail('the config page shows no configuration heading');
    equal(htext, 'Cluster Configuration', 'the config page heading');
    const pageText = await p.locator('body').innerText().catch(() => '');
    includes(pageText, 'Cluster-scoped', 'the config page marks the scope');

    const raw = config.rawSpec || {};
    const known = SECTIONS.flatMap((s) => s.keys);
    const others = Object.keys(raw).filter((k) => known.indexOf(k) < 0);
    const sections = others.length > 0 ? SECTIONS.concat([{ title: 'Other', keys: others }]) : SECTIONS.slice();

    for (const sec of sections) {
      const h3 = p.locator('section h3').filter({ hasText: sec.title }).first();
      equal(await h3.count(), 1, 'config section ' + sec.title);
      const settings = [];
      sec.keys.forEach((k) => {
        settings.push.apply(settings, settingsOf(raw[k], [k]));
      });
      const section = h3.locator('xpath=..');
      if (settings.length === 0) {
        if ((await section.locator('dl').count()) !== 0) fail('config section ' + sec.title + ' shows a list without values');
        if ((await section.locator('p', { hasText: 'Defaults' }).count()) !== 1) fail('config section ' + sec.title + ' does not show the defaults marker');
        continue;
      }
      const pairs = await section.locator('dl > div').evaluateAll((rows) =>
        rows.map((row) => {
          const dt = row.querySelector('dt');
          const dd = row.querySelector('dd');
          return [dt ? dt.textContent.trim() : '', dd ? dd.textContent.trim() : ''];
        }),
      );
      equal(pairs.length, settings.length, 'config section ' + sec.title + ' row count');
      settings.forEach((s, i) => {
        equal(pairs[i][0], settingLabel(s[0]), 'config label for ' + s[0].join('.'));
        equal(pairs[i][1], s[1], 'config value for ' + settingLabel(s[0]));
      });
    }
  });
});
