'use strict';

// control-map.js: load the console control inventory produced by the A2 walk
// (ui/test/control-map.json) plus the never-reached classes (ui/test/
// unreached-controls.json) and provide the per-route/per-control facts the
// Step B real-browser walk consumes.
//
// The map records, per control id (`<file> <tag>#<n>`):
//   - routes:  the concrete page routes on which the A2 walk reached it
//   - roles:   the ARIA roles the walk observed on the element
//   - name:    the A2 walk's identity string (NOT an accessible name; the real
//              console has no data-src, so the operational locator for each
//              control lives in the effect table, not here).
//
// The map is the manifest (what exists and on which page/state); the effect
// table (effect-table.js) is the operational spec (how to find each control in
// the real DOM and what its observable effect must be).

const fs = require('fs');
const path = require('path');
const { patternOf } = require('./pages');

const WALK_DIR = __dirname;
const UI_TEST_DIR = path.resolve(WALK_DIR, '..', '..', '..', '..', 'ui', 'test');

function loadJson(name) {
  const p = path.join(UI_TEST_DIR, name);
  if (!fs.existsSync(p)) return null;
  return JSON.parse(fs.readFileSync(p, 'utf8'));
}

// Split a control id `<file> <tag>#<n>` into its parts.
function splitId(id) {
  const m = String(id).match(/^(.*?)[ ]([a-z][a-z0-9]*)#(\d+)$/);
  if (!m) return null;
  return { file: m[1], tag: m[2], n: Number(m[3]) };
}

function loadControlMap() {
  return loadJson('control-map.json');
}

function loadUnreached() {
  return loadJson('unreached-controls.json');
}

// The distinct routes present in the map (all routes that carry controls),
// normalized to PATTERNS: a concrete detail route collapses to its pattern
// (/jobs/default/fix-auth-bug -> /jobs/:ns/:name) via pages.patternOf; list,
// create, cluster-role and non-object routes stay as they are.
function routeList(map) {
  if (!map) return [];
  const r = new Set();
  for (const c of Object.values(map.controls || {})) {
    for (const rt of c.routes || []) r.add(patternOf(rt));
  }
  return [...r].sort();
}

// Control ids (and their recorded roles/routes) reachable on a route.
// requireRoute=true keeps only ids that list the route; false returns all
// controls (used to prove e.g. that operating a control is only authorized on
// the routes it lists). The route may be a PATTERN: a control matches when any
// of its recorded concrete routes collapses to that pattern.
function controlsForRoute(map, route, { requireRoute = true } = {}) {
  if (!map) return [];
  const out = [];
  for (const [id, c] of Object.entries(map.controls || {})) {
    const matches = !requireRoute || (c.routes || []).some((r) => patternOf(r) === route);
    if (matches) {
      out.push({ id, file: splitId(id)?.file || id, tag: splitId(id)?.tag, n: splitId(id)?.n, roles: c.roles || [], routes: c.routes || [] });
    }
  }
  return out.sort((a, b) => a.id.localeCompare(b.id));
}

module.exports = {
  loadControlMap,
  loadUnreached,
  splitId,
  routeList,
  controlsForRoute,
  WALK_DIR,
};
