'use strict';

// shards.js: split the walk into FOUR shards that run side by side, each below
// the 15-minute budget (supervisor point 4). Shards are split by ROUTE so each
// shard is a self-contained page list (no cross-shard navigation), balanced by
// the number of effect-table entries on each route.

const { routeList, controlsForRoute } = require('./control-map');
const { loadTable } = require('./effect-table');

const SHARDS = 4;

// Assign each route a weight = number of effect-table entries covering it.
function routeWeights(map, table) {
  const byRoute = new Map();
  const entries = table.entries;
  for (const rt of routeList(map)) {
    const ids = new Set(controlsForRoute(map, rt).map((c) => c.id));
    let w = { opens: 0, action: 0, object: 0, other: 0, total: 0, entries: [] };
    for (const e of entries) {
      if (ids.has(e.id)) {
        w.total += 1;
        if (e.kind === 'opens') w.opens += 1;
        else if (e.kind === 'action') w.action += 1;
        else if (e.kind === 'object') w.object += 1;
        else w.other += 1;
        w.entries.push(e.id);
      }
    }
    byRoute.set(rt, w);
  }
  return byRoute;
}

// Greedy balanced packing into SHARDS boxes (minimize max total).
function pack(map, table) {
  const weights = routeWeights(map, table);
  const routes = [...weights.keys()].sort();
  const bins = Array.from({ length: SHARDS }, () => ({ total: 0, routes: [] }));
  // Sort routes by descending weight, place into the currently-lightest bin.
  const ordered = routes.sort((a, b) => weights.get(b).total - weights.get(a).total);
  for (const rt of ordered) {
    const bin = bins.reduce((a, b) => (a.total <= b.total ? a : b));
    bin.routes.push(rt);
    bin.total += weights.get(rt).total;
  }
  return bins.map((b, i) => ({ shard: i + 1, total: b.total, routes: b.routes }));
}

// For a given shard number, return its routes (for the spec to iterate).
function routesForShard(packResult, shard) {
  const b = packResult.find((x) => x.shard === shard);
  return b ? b.routes : [];
}

module.exports = { SHARDS, routeWeights, pack, routesForShard };
