'use strict';

// effect-table.gen.js — the Step B effect table GENERATOR.
//
// The supervisor's rule: do not write the (currently ~194) controls by hand;
// the controls are made by few components, so write ONE rule per component
// (how it is found, operated, and what its effect is) and let this generator
// expand those rules over the pages (routes) that use the component. Only what
// is genuinely unique (a single fixture object with a hand-picked new value)
// is carried as a BY_HAND entry.
//
// The generator reads:
//   - the control map (ui/test/control-map.json): which controls exist on
//     which routes (the manifest),
//   - RULES (this file): per COMPONENT — how to locate it in the console DOM,
//     how to operate it, and the kind + parameters of its effect,
//   - PAGES (walk/pages.js): per ROUTE the resource noun + object/API facts the
//     component's effect is expressed against,
//   - BY_HAND (walk/effect-table.by-hand.json): the unique, per-object entries
//     that a rule cannot express (fixed fixture object + hand-picked value).
//
// Output: walk/effect-table.json in the exact shape loadTable() consumes. The
// committed JSON is the generator's output; `--check` fails if it drifted.
//
// Run:   node walk/effect-table.gen.js [--write] [--check]
//        (--write writes effect-table.json; --check only verifies it matches)

const fs = require('fs');
const path = require('path');
const { loadControlMap } = require('./control-map');
const { loadPages } = require('./pages');
const { validate } = require('./effect-table');

const OUT = path.join(__dirname, 'effect-table.json');
const BY_HAND = path.join(__dirname, 'effect-table.by-hand.json');

/* ------------------------------------------------------------------ *
 * Per-component rules. Each rule declares its component file, the      *
 * effect kind and a function that turns (control, route, pageFact)     *
 * into the entry fields. A rule 'applies' on a route only when it can  *
 * resolve the page facts it needs — otherwise the control stays OPEN.  *
 * ------------------------------------------------------------------ */
const RULES = [
  {
    // Row/header action button (delete/stop/run-now). The concrete request
    // path and answer come from the page fact (resource noun + object name),
    // so one rule covers every page that uses ActionIconButtons.
    file: 'src/components/ActionIconButtons.tsx',
    kinds: ['action'],
    forEach(route, page, ctrl) {
      const dest = page && page.destructive;
      if (!dest) return null; // not enacted on this page -> OPEN
      // Operate the row's titled action button, confirm in the dialog, and
      // assert the delete/stop request went out with the recorded answer.
      return {
        id: ctrl.id,
        routes: [route],
        locator: { css: `button[title^="${dest.titlePrefix}"]` },
        kind: 'action',
        method: dest.method,
        path: dest.path, // per-page; route scoping keeps one id per meaning
        answer: dest.answer,
        note: dest.note,
        steps: [
          { type: 'click', locator: { css: `button[title^="${dest.titlePrefix}"]` } },
          { type: 'click', locator: { css: '[role=dialog] button:has-text("' + dest.confirm + '")' } },
        ],
      };
    },
  },

  {
    // List filter (name + Apply). After Apply the visible rows must equal
    // exactly what the page's list API returns for the query.
    file: 'src/components/ResourceFilter.tsx',
    kinds: ['filter-sort'],
    forEach(route, page, ctrl, map) {
      // The filter component has two controls (n input + Apply button); only
      // the Apply button (`button#2`) triggers the request-bearing effect.
      if (!/#2$/.test(ctrl.id)) return null;
      const filter = page && page.filter;
      if (!filter) return null;
      return {
        id: ctrl.id,
        routes: [route],
        locator: { css: 'button:has-text("Apply")' },
        kind: 'filter-sort',
        ref: filter.ref,
        note: filter.note,
        steps: [
          { type: 'fill', locator: { placeholder: filter.placeholder }, value: filter.value },
          { type: 'click', locator: { css: 'button:has-text("Apply")' } },
        ],
      };
    },
  },

  {
    // Inline "Edit Display Name" (object): rename one fixture object through
    // the detail page and read it back from the API. This is a per-object rule
    // because the target object + new value are unique; the page fact carries
    // them (BY_HAND covers the truly one-off forms).
    file: 'src/components/EditIconButton.tsx',
    kinds: ['object'],
    forEach(route, page, ctrl) {
      const obj = page && page.object;
      if (!obj) return null;
      return {
        id: ctrl.id,
        routes: [route],
        locator: { css: 'button[aria-label*="Edit Display Name"]' },
        kind: 'object',
        api: obj.get,
        changed: obj.changed,
        to: obj.to,
        note: obj.note,
        steps: [
          { type: 'click', locator: { css: 'button[aria-label*="Edit Display Name"]' } },
          { type: 'fill', locator: { placeholder: obj.placeholder }, value: obj.to },
          { type: 'click', locator: { css: 'button:has-text("Save")' } },
        ],
      };
    },
  },
];

function loadByHand() {
  if (!fs.existsSync(BY_HAND)) return [];
  return JSON.parse(fs.readFileSync(BY_HAND, 'utf8'));
}

// Expand every rule over every control of its component on every route it
// appears. A rule that cannot resolve page facts on a route yields nothing, so
// those controls stay OPEN (they are not hand-written).
function generate(map, pages) {
  const entries = [];
  const byId = new Map((loadByHand()).map((e) => [e.id, e]));
  const byFile = groupByFile(map);
  for (const rule of RULES) {
    for (const ctrl of byFile.get(rule.file) || []) {
      for (const route of ctrl.routes || []) {
        // BY_HAND entries win: they are unique and cannot be a rule's output.
        if (byId.has(ctrl.id)) continue;
        const page = pages[route];
        const e = rule.forEach(route, page, ctrl, map);
        if (e) entries.push(e);
      }
    }
  }
  // BY_HAND are appended as-is (they do not recur across pages).
  for (const e of loadByHand()) entries.push(e);
  return dedupe(entries);
}

function dedupe(entries) {
  const seen = new Set();
  const out = [];
  for (const e of entries) {
    const key = `${e.id}|${(e.routes || []).join(',')}`;
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(e);
  }
  return out;
}

// Group map controls by component file (`src/components/X.tsx` or page).
function groupByFile(map) {
  const byFile = new Map();
  for (const [id, c] of Object.entries(map.controls || {})) {
    const m = id.match(/^(.*) [a-z][a-z0-9]*#\d+$/);
    const f = m ? m[1] : id;
    if (!byFile.has(f)) byFile.set(f, []);
    byFile.get(f).push({ id, routes: c.routes || [] });
  }
  return byFile;
}

function build() {
  const map = loadControlMap();
  const pages = loadPages();
  const entries = generate(map, pages);
  const table = { version: 2, note: 'Generated by effect-table.gen.js from per-component RULES + route catalog; unique entries from effect-table.by-hand.json. Do not hand-edit.', entries };
  validate(table);
  return table;
}

function main() {
  const args = process.argv.slice(2);
  const table = build();
  const current = fs.existsSync(OUT) ? JSON.parse(fs.readFileSync(OUT, 'utf8')) : null;
  const same = current && JSON.stringify(current.entries) === JSON.stringify(table.entries);

  for (const [k, cnt] of Object.entries(countKinds(table))) console.log(`kind ${k}: ${cnt}`);
  console.log('total entries:', table.entries.length);

  if (args.includes('--write')) {
    fs.writeFileSync(OUT, JSON.stringify(table, null, 2) + '\n');
    console.log('wrote', OUT);
  } else if (args.includes('--check')) {
    if (!same) { console.error('effect-table.json is out of date: run node walk/effect-table.gen.js --write'); process.exit(1); }
    console.log('effect-table.json in sync with generator rules.');
  }
}

function countKinds(table) {
  const c = {};
  for (const e of table.entries) c[e.kind] = (c[e.kind] || 0) + 1;
  return c;
}

module.exports = { generate, build, RULES };
if (require.main === module) main();
