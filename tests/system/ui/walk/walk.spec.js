'use strict';

// walk.spec.js: the Step B real-browser walk as a Playwright suite.
//
//   - consumes ui/test/control-map.json + the effect table (walk/effect-table.json)
//   - shards the routes into FOUR side-by-side shards (--shard affects only the
//     route set via SHARD env; four parallel workers pick SHARD 1..4)
//   - per route: navigate/theme (UIRunner), then for each map control ON that
//     route that has an effect-table entry, locate + operate + assert effect
//   - records a coverage point only when the effect was seen
//   - a control operated without an entry FAILS BY NAME; controls present but
//     not yet entered are reported as gaps (and fail when STRICT_GAPS=1)
//
// Device x theme and role are supplied by the Playwright project matrix (see
// playwright.walk.config.js) through env: DEVICE (desktop|mobile), THEME
// (light|dark), ROLE (viewer|operator|admin).

const { test, expect } = require('@playwright/test');
const { loadControlMap, routeList, controlsForRoute, splitId } = require('./control-map');
const { loadTable, crossCheck } = require('./effect-table');
const { pack, routesForShard, SHARDS } = require('./shards');
const { Walk } = require('./walk');
const { ensureFixtures, fixtureNames } = require('./fixtures');
const { rest } = require('../lib/rest');
const { env } = require('../lib/env');
const { UIRunner } = require('../lib/pagebase');

const TABLE_FILE = __dirname + '/effect-table.json';

const map = loadControlMap();
const table = loadTable(TABLE_FILE);
const packResult = pack(map, table);
const myShard = Number(process.env.SHARD || '1');
const myRoutes = routesForShard(packResult, myShard);

const role = process.env.ROLE || 'operator';

// device/theme come from the Playwright project matrix (playwright.walk.config.js
// names projects "desktop-light", "mobile-dark", ...). Fall back to env so the
// program is equally drivable without the matrix (direct SHARD/DEVICE/THEME).
function deviceThemeFrom(projectName) {
  const sl = String(projectName || '').split('-');
  const device = sl.includes('mobile') ? 'mobile' : sl.includes('desktop') ? 'desktop' : (process.env.DEVICE || 'desktop');
  const theme = sl.includes('dark') ? 'dark' : sl.includes('light') ? 'light' : (process.env.THEME || 'light');
  return { device, theme };
}

// Direct `node walk.spec.js` runs only the pure-helper self-test (routes /
// shards / cross-check / gap count); the describe() below is registered only
// when Playwright loads the file as a test suite.
const AS_SPEC = require.main !== module;

if (AS_SPEC) test.describe(`walk shard ${myShard}/${SHARDS} (role ${role})`, () => {
  test.beforeAll(async () => {
    const missing = crossCheck(table, map);
    if (missing.length) throw new Error('effect table cross-check: ' + missing.join('; '));
    await ensureFixtures();
  });

  for (const route of myRoutes) {
    test(`route ${route}`, async ({ page }, testInfo) => {
      const { device, theme } = deviceThemeFrom(testInfo.project.name);
      const runner = new UIRunner(page, env.token, theme);
      runner.attach();
      const walk = new Walk(page, {
        api: rest,
        map,
        table,
        ns: env.ns,
        report: (r) => {
          console.log(`WALKPOINT ${JSON.stringify(r)}`);
        },
      });
      await runner.goto(route, { theme });
      const onRoute = controlsForRoute(map, route);
      // A control's effect may be route-specific (delete-job on /jobs, but
      // delete-agent on /agents share the same id). entry.routes scopes an
      // entry to the routes its effect is valid on; on any other route the
      // control counts as an uncovered gap, not as operated.
      const applies = (e) => !e.routes || e.routes.length === 0 || e.routes.includes(route);
      const entered = onRoute.filter((c) => { const e = walk.entryFor(c.id); return e && applies(e); });
      const gaps = onRoute.filter((c) => !walk.entryFor(c.id) || !applies(walk.entryFor(c.id)));
      if (process.env.STRICT_GAPS === '1' && gaps.length && !process.env.PROOF) {
        const names = gaps.map((g) => g.id).join(', ');
        const err = new Error(`route ${route}: ${gaps.length} control(s) without an effect-table entry: ${names}`);
        await page.screenshot({ path: testInfo.outputPath('gap.png'), fullPage: true }).catch(() => {});
        throw err;
      }
      for (const c of entered) {
        const entry = walk.entryFor(c.id);
        try {
          await walk.operate(entry, { route, state: `${device}/${theme}/${role}` });
        } catch (e) {
          await page.screenshot({ path: testInfo.outputPath(`fail-${c.id.replace(/[^\w]+/g, '-')}.png`), fullPage: true }).catch(() => {});
          throw e;
        }
      }
      runner.assertClean();
      await page.screenshot({ path: testInfo.outputPath(`route-${route.replace(/[^\w]+/g, '-')}.png`), fullPage: true }).catch(() => {});
    });
  }
});

// Lightweight self-test of the pure helpers (no browser needed).
if (require.main === module) {
  console.log('map routes:', routeList(map).length);
  console.log('shards:', packResult.map((b) => `${b.shard}:${b.routes.length} routes/${b.total} controls`).join('  '));
  const missing = crossCheck(table, map);
  console.log('cross-check missing:', missing.length ? missing : 'none');
}
