'use strict';

// gen-console-table.js — deliverable 2: the console table, GENERATED from
// ui/src (the product source), not hand-maintained.
//
// The walk (console-walk) is "one program over this table": for every page of
// the console it lists the controls, the form fields of each object kind, the
// way to reach them and the effect to check. Because the table is generated
// from the code that DOES render the console, a page/control/field that the
// product stops rendering disappears from the table (and so from the walk),
// which is exactly the drift the coverage gate is meant to catch.
//
//   node lib/gen-console-table.js            # write tests/system/ui/console-table.json
//
// Sources, all read from ../../ui/src:
//   - routes:            App.tsx <Route path> entries (same regex as surfaces.py)
//   - form fields:       forms/registry/<kind>.ts defineFormRegistry(...).modes
//                        (+ coveredSubtrees) and forms/registry/knownGaps.ts
//   - controls:          every control tag per tsx, by file+position, exactly
//                        as catalogue.py names it (<file> <Type>#<n>)
//   - button labels:     the visible label of a <button> in a page/component
//
// The emit format is one JSON object:
//   {
//     "pages": [ { "route","component","sidebar" } ],
//     "kinds": [ { "kind","create":[...], "edit":[...], "coveredSubtrees":[],
//                  "gaps":[] } ],
//     "controls": [ { "file","tag","n","label","route" } ],
//   }
// The walk consumes this; nothing here touches product code.

const fs = require('fs');
const path = require('path');

// lib/ is tests/system/ui/lib; the repo root (which holds ui/ and tests/) is
// four levels up, and the table lives at tests/system/ui/console-table.json.
const SRC = path.resolve(__dirname, '../../../../ui/src');
const OUT = path.resolve(__dirname, '../console-table.json');

// Same <Route path="..." element={<X/>} /> shape surfaces.py parses, plus the
// <Route index element={<X/>} /> that becomes '/'.
const ROUTE_RE = /<Route[^>]*?\bpath="([^"]*)"[^>]*?element=\{<(\w+)/g;
const INDEX_RE = /<Route\s+index[^>]*element=\{<(\w+)/g;
// Sidebar nav items carry `to: '<route>'` in the NAV_SECTIONS/NavItem config
// (the Layout iterates NAV_SECTIONS -> item.to).
const SIDEBAR_RE = /to:\s*'(\/[^']*)'/g;
// Registry files that are not object kinds.
const NON_KINDS = new Set(['index', 'ignoredFields', 'knownGaps']);

// Every control tag and its per-file position, as catalogue.py controls().
const CONTROL_RE = /<(button|input|textarea|select|[A-Z]\w*(?:Button|Select|Checkbox|Switch|Tabs?|Input|Dialog|Menu)|Select|Checkbox)\b/g;

// Forms registry PATH arrays: lines like   'spec.engine',  inside a const.
const PATH_RE = /^\s*'((?:spec|metadata|status)[^']*)'\s*,?$/;
const SUBTREE_RE = /coveredSubtrees:\s*\[\s*'([^']+)'/;
const GAPS_RE = /(spec\.[A-Za-z0-9_.{}[\]]+)\s*:/g;

function readPaths(fileText) {
  const out = [];
  for (const line of fileText.split('\n')) {
    const m = line.match(PATH_RE);
    if (m) out.push(m[1]);
  }
  return out;
}

// A best-effort visible label of a button/control from its surrounding JSX
// text (title / aria-label, or the text inside the element). Empty when none
// can be read; the walk then reports the control by file+position only.
function snapLabel(text) {
  const aria = text.match(/aria-label=\{?["'`]([^"'`]+)/);
  if (aria) return aria[1];
  const title = text.match(/title=\{?["'`]([^"'`]+)/);
  if (title) return title[1];
  const inner = text.match(/>([A-Z][A-Za-z0-9 /&-]{2,40})</);
  if (inner) return inner[1].trim();
  return '';
}

function listTsx(dir, base, out) {
  for (const name of fs.readdirSync(dir)) {
    const full = path.join(dir, name);
    const stat = fs.statSync(full);
    if (stat.isDirectory()) {
      if (name === '__tests__' || name === 'mocks') continue;
      listTsx(full, base, out);
    } else if (name.endsWith('.tsx')) {
      out.push(path.relative(base, full).split(path.sep).join('/'));
    }
  }
  return out;
}

function main() {
  // 1. routes + sidebar
  const appText = fs.readFileSync(path.join(SRC, 'App.tsx'), 'utf8');
  const pages = [];
  for (const m of appText.matchAll(ROUTE_RE)) {
    const raw = m[1];
    const route = raw === '' ? '/' : raw === '*' ? '/*' : '/' + raw.replace(/^\/+/, '');
    pages.push({ route, component: m[2], sidebar: false });
  }
  for (const m of appText.matchAll(INDEX_RE)) {
    if (!pages.some((p) => p.route === '/')) pages.push({ route: '/', component: m[1], sidebar: false });
  }
  const layoutText = fs.readFileSync(path.join(SRC, 'components/Layout.tsx'), 'utf8');
  const sidebar = new Set();
  for (const m of layoutText.matchAll(SIDEBAR_RE)) sidebar.add(m[1]);
  for (const p of pages) if (sidebar.has(p.route)) p.sidebar = true;

  // 2. form fields per kind from the registry
  const registryDir = path.join(SRC, 'forms/registry');
  const kinds = [];
  for (const f of fs.readdirSync(registryDir).filter((n) => n.endsWith('.ts') && !NON_KINDS.has(n.replace(/\.ts$/, '')))) {
    const kind = f.replace(/\.ts$/, '');
    const text = fs.readFileSync(path.join(registryDir, f), 'utf8');
    const mode = (name) => {
      const m = text.match(new RegExp(name + ':\\s*\\[([\\s\\S]*?)\\]'));
      return m ? readPaths(m[1]) : [];
    };
    const sub = text.match(SUBTREE_RE);
    kinds.push({
      kind,
      create: mode('create'),
      edit: mode('edit'),
      coveredSubtrees: sub ? sub[1].split("','") : [],
    });
  }
  // gaps per kind
  const gapsText = fs.readFileSync(path.join(SRC, 'forms/registry/knownGaps.ts'), 'utf8');
  const gapsByKind = {};
  for (const m of gapsText.matchAll(/([A-Z]\w+):\s*{([\s\S]*?)\n\s*},/g)) {
    const entries = [];
    for (const gm of m[2].matchAll(GAPS_RE)) entries.push(gm[1]);
    gapsByKind[m[1]] = entries;
  }
  for (const k of kinds) k.gaps = gapsByKind[k.kind] || [];

  // 3. controls per file+position with a best-effort label + the route the
  //    file belongs to (first component route that names the file's page).
  const compToRoute = {};
  for (const p of pages) compToRoute[p.component] = p.route;
  const controls = [];
  for (const file of listTsx(SRC, SRC, [])) {
    const text = fs.readFileSync(path.join(SRC, file), 'utf8');
    const seen = {};
    for (const m of text.matchAll(CONTROL_RE)) {
      const tag = m[1];
      seen[tag] = (seen[tag] || 0) + 1;
      const k = `${tag}#${seen[tag]}`;
      const before = text.slice(0, m.index);
      const near = text.slice(m.index, m.index + 220);
      controls.push({
        file,
        tag,
        n: seen[tag],
        id: `${file} ${k}`,
        label: snapLabel(near),
        route: compToRoute[file] || '',
      });
      void before;
    }
  }

  const table = { pages, kinds, controls };
  fs.writeFileSync(OUT, JSON.stringify(table, null, 2) + '\n');
  // eslint-disable-next-line no-console
  console.log(
    `console-table written: ${pages.length} pages, ${kinds.length} kinds, ` +
      `${controls.length} controls -> ${path.relative(process.cwd(), OUT)}`,
  );
}

main();
