'use strict';

// effect-table.js: the OPERATIONAL spec of the Step B walk. For every control
// the walk operates this table says BOTH how to find it in the real console
// DOM (its locator) AND what observable effect operating it must produce.
//
// The control map (control-map.js) is the inventory: it lists which controls
// exist on which routes and their roles, but the real console has no data-src,
// so the map's `name` is not an accessible name. The effect table is therefore
// the source of truth for locating controls and for asserting effects.
//
// Effect kinds and their required fields:
//
//   - opens          a disclosure: the revealed controls become visible.
//       { kind:'opens', reveals:[subId,...] }
//       (each subId is located via ITS OWN entry's locator and must be visible
//        after operating this control)
//
//   - object         operating changes one field of one object, read from the
//                    API before and after (never "did not crash").
//       { kind:'object', api:{method:'launcher'|rest, fn:'job'|'agent'|..., arg, field},
//         changed:'<path.of.field>', to:'<expected-final-value>' }
//       field path read before and after via the rest/api helper; the walk
//       asserts the value CHANGED (or, if `to` is set, equal to `to`).
//
//   - action         starts a request with an exact method/path/body and shows
//                    an answer.
//       { kind:'action', method:'POST', path:'/namespaces/:ns/jobs/:name/stop',
//         body?:object|function, answer:/toast|text/ }
//
//   - filter-sort    the visible rows equal what the API returns for the
//                    selection.
//       { kind:'filter-sort', list:'jobs'|'agents'|'sessions'|..., via:fn,
//         expected:fn(apiRows)->visibleRowNames }
//
//   - copy-download  the copied/downloaded content equals the source.
//       { kind:'copy-download', content:fn(=)>string }
//
// A control the walk operates that has NO entry in the table fails BY NAME
// (the supervisor's rule: "a control without an entry fails by name").

const fs = require('fs');
const path = require('path');
const { splitId } = require('./control-map');

const KINDS = new Set(['opens', 'object', 'action', 'filter-sort', 'copy-download', 'refused', 'delete']);

function loadTable(file) {
  const raw = fs.readFileSync(file, 'utf8');
  const table = JSON.parse(raw);
  validate(table);
  return table;
}

function validate(table) {
  if (!Array.isArray(table.entries)) {
    throw new Error('effect table must have an entries array');
  }
  // One control id may need DIFFERENT effects per page (e.g. the row/header
  // action button deletes a job on /jobs but stops a session on /sessions/test/s1).
  // Entries are therefore scoped by id+route: the same id may appear more than
  // once, but no two entries may claim the same (id, route) — and an entry with
  // an empty routes list (applies everywhere) must be the only entry for its id.
  const claimed = new Map(); // id -> Set<routeKey> ('*' = empty routes)
  for (const e of table.entries) {
    if (!e.id || typeof e.id !== 'string') throw new Error('entry missing id: ' + JSON.stringify(e));
    if (splitId(e.id) === null) throw new Error('id not `<file> <tag>#<n>`: ' + e.id);
    if (typeof e.locator !== 'object' || e.locator === null) {
      throw new Error(e.id + ': entry must carry a locator (the console has no data-src)');
    }
    if (!KINDS.has(e.kind)) throw new Error(e.id + ': unknown kind ' + e.kind);
    if (e.kind === 'opens' && !Array.isArray(e.reveals)) throw new Error(e.id + ': opens entry needs reveals[]');
    if (e.kind === 'object' && !e.changed) throw new Error(e.id + ': object entry needs changed (field path)');
    if (e.kind === 'action' && !e.method) throw new Error(e.id + ': action entry needs method');
    if (e.kind === 'action' && !e.path) throw new Error(e.id + ': action entry needs path');
    if (e.kind === 'delete' && !e.method) throw new Error(e.id + ': delete entry needs method');
    if (e.kind === 'delete' && !e.path) throw new Error(e.id + ': delete entry needs path');

    const keys = (e.routes && e.routes.length) ? e.routes : ['*'];
    const roles = (e.roles && e.roles.length) ? e.roles.join(',') : '*';
    const set = claimed.get(e.id) || new Set();
    for (const k of keys) {
      const claimKey = `${k}|roles:${roles}`;
      if (set.has(claimKey)) throw new Error(`duplicate entry for ${e.id} on route ${k} (roles ${roles})`);
      set.add(claimKey);
    }
    claimed.set(e.id, set);
  }
}

// Validate that every reveals[] id and every id referenced exists in the table
// (or, for sub-controls that are not themselves operated, in the map).
function crossCheck(table, map) {
  const tableIds = new Set(table.entries.map((e) => e.id));
  const mapIds = new Set(Object.keys(map?.controls || {}));
  const missing = [];
  for (const e of table.entries) {
    if (e.kind === 'opens') {
      for (const sub of e.reveals) {
        if (!tableIds.has(sub) && !mapIds.has(sub)) missing.push(`${e.id} reveals ${sub} not in table or map`);
      }
    }
  }
  return missing;
}

module.exports = { loadTable, validate, crossCheck, KINDS };
