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
const fs = require('fs');
const path = require('path');
const { loadControlMap, routeList, controlsForRoute, splitId } = require('./control-map');
const { loadTable, crossCheck } = require('./effect-table');
const { pack, routesForShard, SHARDS } = require('./shards');
const { Walk } = require('./walk');
const { fillRoute } = require('./pages');
const { runPrefix, createRunObjects, removeRunObjects, assertNoPrefixLeftovers, createOrder } = require('./objects');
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

// Round-15 point 0: the viewer-refused proof is gated on the operator having
// located the same (id, route) in this run. The operator shard writes its
// located set for its shard; the viewer shard (same route set) seeds from it.
// run-real.sh therefore runs the roles in the order 'operator viewer admin'.
const LOCATED_DIR = path.join(__dirname, '..', 'test-results-walk-real');
const locatedFile = () => path.join(LOCATED_DIR, `located-${myShard}.json`);
function readLocated() {
  try { return new Set(JSON.parse(fs.readFileSync(locatedFile(), 'utf8'))); }
  catch { return new Set(); }
}
// One shared Set for all routes/controls of this shard process (operator fills
// it, viewer is seeded from the operator's file).
const sharedLocated = new Set(readLocated());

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
  // A3b: ONE set of run-created objects per walk run (this shard process),
  // prefixed with a run id and created from export_objects.py through the same
  // REST client the walk uses. `objects` (kind -> {ns, name}) feeds fill() so
  // the effect-table patterns/placeholders become concrete addresses, and the
  // controller polling makes sure each name is listed before we act on it.
  let runId = process.env.WALK_PREFIX || runPrefix();
  let objects = null; // {kind: {ns, name}}
  let created = [];
  let setupError = null;

  test.beforeAll(async () => {
    const missing = crossCheck(table, map);
    if (missing.length) throw new Error('effect table cross-check: ' + missing.join('; '));
    try {
      const createdRes = await createRunObjects(rest, { ns: env.ns, prefix: runId });
      objects = createdRes.objects;
      created = createdRes.created;
      // Nothing may carry the run prefix before the walk starts (the set is
      // unique to this run).
      await assertNoPrefixLeftovers(rest, { created, ns: env.ns, prefix: runId });
    } catch (e) {
      setupError = e;
      throw e;
    }
    await ensureFixtures();
  });

  // Round-15 point 0: persist the operator's located set for the viewer shard
  // of the same run/shard to read (see readLocated above).
  test.afterAll(async () => {
    // A3b/b + A3c: tear the run objects down in REVERSE creation order, poll
    // until each is gone, then fail the run if anything with the prefix remains.
    // Runs even if tests failed (finally-like), though not on setup failure.
    if (!setupError && objects) {
      try {
        await removeRunObjects(rest, { objects, created, ns: env.ns });
        await assertNoPrefixLeftovers(rest, { created, ns: env.ns, prefix: runId });
      } catch (e) {
        console.error('A3c teardown: ' + String((e && e.message) || e));
        throw e;
      }
    }
    if (role === 'operator') {
      if (sharedLocated.size) {
        fs.mkdirSync(LOCATED_DIR, { recursive: true });
        fs.writeFileSync(locatedFile(), JSON.stringify([...sharedLocated]));
      }
    }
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
        located: sharedLocated,
        objects,
        prefix: runId,
        report: (r) => {
          console.log(`WALKPOINT ${JSON.stringify(r)}`);
        },
      });
      // A (possibly PATTERN) route is filled with the run-created object address
      // at navigation time (fillRoute): the pattern is static, only the name is
      // filled in from this run's `objects`. Non-detail routes (list/create)
      // pass through unchanged.
      await runner.goto(fillRoute(route, objects), { theme });
      const onRoute = controlsForRoute(map, route);
      // A control's effect may be route-specific (delete-job on /jobs, but
      // delete-agent on /agents share the same id). entry.routes scopes an
      // entry to the routes its effect is valid on; entry.roles scopes refused
      // (viewer) entries to the role they are asserted under. On any other
      // route/role the control counts as an uncovered gap, not as operated.
      const applies = (e) => {
        if (!e) return false;
        if (e.routes && e.routes.length && !e.routes.includes(route)) return false;
        if (e.roles && e.roles.length && !e.roles.includes(role)) return false;
        return true;
      };
      const entered = onRoute.filter((c) => { const e = walk.entryFor(c.id, route, role); return e && !e.revealsOnly && applies(e); });
      const gaps = onRoute.filter((c) => { const e = walk.entryFor(c.id, route, role); return !e || e.revealsOnly || !applies(e); });

      // OPEN reporting (correction): every control without an entry is named
      // and counted; the exit code is 1 while one is open, by default.
      const openIds = gaps.map((g) => g.id);
      for (const g of openIds) console.log(`OPEN ${g} (route ${route})`);
      const tolerateOpen = process.env.WALK_TOLERATE_OPEN === '1' || process.env.PROOF === '1';

      // Order inside a case follows a page (correction): destructive controls
      // (delete/stop) come last so earlier controls still run against the
      // object; a failed entry does NOT stop the others of its route - collect
      // all, report all.
      const destructive = (e) => e && (e.kind === 'delete' || (e.kind === 'action' && /DELETE|\/stop\b/i.test(`${e.method} ${e.path || ''}`)));
      entered.sort((a, b) => (destructive(walk.entryFor(a.id, route, role)) ? 1 : 0) - (destructive(walk.entryFor(b.id, route, role)) ? 1 : 0));

      const routeFailures = [];
      for (const c of entered) {
        const entry = walk.entryFor(c.id, route, role);
        try {
          await walk.operate(entry, { route, state: `${device}/${theme}/${role}` });
        } catch (e) {
          routeFailures.push(String((e && e.message) || e));
          await page.screenshot({ path: testInfo.outputPath(`fail-${c.id.replace(/[^\w]+/g, '-')}.png`), fullPage: true }).catch(() => {});
        }
      }
      runner.assertClean();
      await page.screenshot({ path: testInfo.outputPath(`route-${route.replace(/[^\w]+/g, '-')}.png`), fullPage: true }).catch(() => {});
      if (routeFailures.length) {
        throw new Error(`route ${route}: ${routeFailures.length} control failure(s):\n${routeFailures.join('\n')}`);
      }
      if (openIds.length && !tolerateOpen) {
        throw new Error(`route ${route}: ${openIds.length} control(s) OPEN (no effect-table entry): ${openIds.join(', ')}`);
      }
    });
  }
});

// Lightweight self-test of the pure helpers (no browser needed).
if (require.main === module) {
  console.log('map routes:', routeList(map).length);
  console.log('shards:', packResult.map((b) => `${b.shard}:${b.routes.length} routes/${b.total} controls`).join('  '));
  const missing = crossCheck(table, map);
  console.log('cross-check missing:', missing.length ? missing : 'none');
  // OPEN count: every control without an effect-table entry, by route.
  const openByRoute = {};
  for (const route of routeList(map)) {
    const onRoute = controlsForRoute(map, route);
    const applies = (e) => {
      if (!e) return false;
      if (e.routes && e.routes.length && !e.routes.includes(route)) return false;
      if (e.roles && e.roles.length && !e.roles.includes(role)) return false;
      return true;
    };
    const open = [];
    for (const c of onRoute) {
      const e = table.entries.find((x) => x.id === c.id && (!x.routes || x.routes.length === 0 || x.routes.includes(route)) && (!x.roles || !x.roles.length || x.roles.includes(role)));
      if (!applies(e)) open.push(c.id);
    }
    if (open.length) openByRoute[route] = open;
  }
  const nOpen = Object.values(openByRoute).reduce((a, b) => a + b.length, 0);
  console.log(`OPEN controls: ${nOpen} across ${Object.keys(openByRoute).length} routes (exit 1 in the real walk while >0)`);
  for (const [r, o] of Object.entries(openByRoute)) console.log(`  OPEN ${r}: ${o.length}`);
}
