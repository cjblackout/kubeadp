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
const { loadPages, patternOf } = require('./pages');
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
    //
    // Two shapes:
    //   - DETAIL header destroy (agent/cronjob/role): page.del -> the new
    //     `delete` kind proves the FULL cancel->confirm->404 contract: Cancel
    //     sends no DELETE and the object is unchanged; Delete sends it and a
    //     later read answers gone (404).
    //   - LIST row delete: page.destructive. When the row's nothing-here
    //     the row is pinned BY NAME (`Delete {name}`) it is a `delete` entry
    //     (jobs/projects) with the same full contract; otherwise (teams, whose
    //     rows are titled by group, not name) it stays the legacy `action`
    //     delete/stop entry (request + toast answer).
    file: 'src/components/ActionIconButtons.tsx',
    kinds: ['delete', 'action'],
    forEach(route, page, ctrl) {
      // Detail header destroy (name-pinned: button[title="Delete"] is THE
      // header DeleteIconButton of the run object on this page).
      const del = page && page.del;
      if (del) {
        return {
          id: ctrl.id,
          routes: [route],
          locator: { css: `button[title="${del.title}"]` },
          kind: 'delete',
          api: del.get,
          method: del.method,
          path: del.pathConcrete,
          cancel: del.cancel,
          confirm: del.confirm,
          note: del.note,
        };
      }
      const dest = page && page.destructive;
      if (!dest) return null; // not enacted on this page -> OPEN
      // List row delete pinned BY NAME -> full delete contract.
      if (dest.deleteKind === 'delete') {
        return {
          id: ctrl.id,
          routes: [route],
          locator: { css: `button[title="${dest.titlePrefix} {name}"]` },
          kind: 'delete',
          api: dest.get,
          method: dest.method,
          path: dest.pathConcrete,
          cancel: 'Cancel',
          confirm: dest.confirm,
          note: dest.note,
        };
      }
      // Row action not pinned by name (teams): legacy request + answer.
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
  {
    // Search dialog: the trigger button opens the search dialog (a portal) and
    // reveals its body control (div#1). The route list comes from control-map
    // (ctrl.routes), never a hardcoded ROUTES set: a control exists on a page
    // because control-map.json says so (round-14 point 6).
    file: 'src/components/SearchDialog.tsx',
    kinds: ['opens'],
    forEach(route, page, ctrl) {
      if (!/ button#1$/.test(ctrl.id)) return null;
      return {
        id: ctrl.id,
        routes: [route],
        locator: { role: 'button', name: 'Search' },
        kind: 'opens',
        reveals: ['src/components/SearchDialog.tsx div#1'],
        steps: [{ type: 'click', locator: { role: 'button', name: 'Search' } }],
        note: 'Open the search dialog; the Search dialog becomes visible.',
      };
    },
  },

  {
    // Raw drawer: the "Raw" trigger opens the raw-YAML slide-over drawer
    // (role=dialog named 'Raw') revealing the drawer control (div#1).
    file: 'src/components/RawButton.tsx',
    kinds: ['opens'],
    forEach(route, page, ctrl) {
      if (!/ button#1$/.test(ctrl.id)) return null;
      return {
        id: ctrl.id,
        routes: [route],
        locator: { testid: 'raw-button' },
        kind: 'opens',
        reveals: ['src/components/RawButton.tsx div#1'],
        steps: [{ type: 'click', locator: { testid: 'raw-button' } }],
        note: 'Open the Raw drawer; the raw dialog becomes visible.',
      };
    },
  },
];

// Reveal targets: controls that exist ONLY to be revealed by an 'opens' rule
// (the dialog/drawer body itself). Each carries a locator so the opens
// assertion can find it, and `revealsOnly:true` so the walk never operates it.
const REVEALS = [
  {
    id: 'src/components/SearchDialog.tsx div#1',
    locator: { role: 'dialog', name: 'Search' },
    note: 'Search dialog body (revealed by SearchDialog button#1).',
  },
  {
    id: 'src/components/RawButton.tsx div#1',
    locator: { role: 'dialog', name: 'Raw' },
    note: 'Raw drawer body (revealed by RawButton button#1).',
  },
];

// Forms are being rebuilt at the moment (fields drawn from the server schema);
// per round-14 the three form entries are removed and NOT filled in this round.
const FORMS = [];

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
        if (byId.has(ctrl.id)) continue;
        // control-map routes are concrete; the table is keyed by PATTERN.
        const pattern = patternOf(route);
        const page = pages[pattern];
        const e = rule.forEach(pattern, page, ctrl, map);
        if (e) entries.push(e);
      }
    }
  }
  // Reveal targets (dialog/drawer bodies): catch-all entries so an 'opens'
  // assertion can locate them; marked revealsOnly so the walk never operates
  // them (they exist only to be revealed).
  for (const rv of REVEALS) entries.push({ ...rv, routes: [], kind: 'opens', reveals: [], revealsOnly: true });
  // Forms that store a field, verified by reading the object from REST after
  // Save. Rule 3: a form field is only filled when the kind has a REST read.
  for (const f of FORMS) {
    entries.push({
      id: f.id,
      routes: [f.route],
      locator: { label: f.fieldLabel },
      kind: 'object',
      api: f.api,
      changed: f.changed,
      to: f.value,
      note: `Form ${f.route}: set ${f.fieldLabel}='${f.value}', Save Changes, assert ${f.changed} changed (proves the field is stored).`,
      steps: [
        { type: 'fill', locator: { label: f.fieldLabel }, value: f.value },
        { type: 'click', locator: { css: 'button:has-text("Save Changes")' } },
      ],
    });
  }
  // BY_HAND are appended as-is (they do not recur across pages).
  for (const e of loadByHand()) entries.push(e);
  // Viewer refusals (round-14 point 1): every mutation (action/object) control
  // also gets a refused twin (roles:['viewer']). Under the viewer role the twin
  // is operated and proves: (a) the object the button belongs to is present,
  // (b) the locator resolves, (c) the control is withheld or disabled, and
  // (d) the mutation itself, fired with the viewer token, is answered 403 and
  // the object is unchanged. The twin carries the mutation facts (method/path/
  // body) and the object read (api) so the walk can fire the request directly.
  const refused = [];
  for (const e of dedupe(entries)) {
    if (e.kind !== 'action' && e.kind !== 'object' && e.kind !== 'delete') continue;
    const M = refusedMut(e, pages);
    if (!M) continue; // no concrete mutation resolvable -> OPEN (reported)
    refused.push({
      id: e.id,
      routes: e.routes,
      roles: ['viewer'],
      kind: 'refused',
      locator: e.locator,
      api: M.api,
      method: M.method,
      path: M.path,
      body: M.body,
      note: `viewer refused: object present, control withheld/disabled, ${M.method} ${M.path} -> 403, object unchanged.`,
    });
  }
  return dedupe([...refused, ...dedupe(entries)]);
}

// Resolve the concrete mutation + object read a refused twin needs, from its
// operable parent entry's page facts. Returns null when no concrete mutation
// path and object read can be derived (that control's refusal stays OPEN).
function refusedMut(e, pages) {
  // delete entries already carry their concrete API read + concrete DELETE path.
  if (e.kind === 'delete' && e.api && e.path) {
    return { api: e.api, method: e.method || 'DELETE', path: e.path, body: {} };
  }
  const route = (e.routes || [])[0];
  const page = pages[route];
  if (!page) return null;
  // Object (rename) entries: PUT the object's own path.
  if (e.kind === 'object' && e.api) {
    const pl = page.resourcePlural || pluralOf(e.api?.kind || kindOfApi(e.api));
    const ns = e.api?.arg?.ns;
    const name = e.api?.arg?.name;
    if (!ns || !name || !pl) return null;
    return {
      api: e.api,
      method: 'PUT',
      path: `/api/v1/namespaces/${ns}/${pl}/${name}`,
      body: null, // refused: any body is 403; null lets the server reject before body
    };
  }
  // Action entries (delete/stop/...): the page carries a destructive fact with a
  // concrete path and an object read (added in pages.js) when one exists.
  const dest = page.destructive;
  if (!dest || !dest.pathConcrete || !dest.get) return null;
  return {
    api: dest.get,
    method: dest.method,
    path: dest.pathConcrete,
    body: dest.body || {},
  };
}

function pluralOf(kind) {
  const K = {
    job: 'jobs', agent: 'agents', cronjob: 'cronjobs', agentsession: 'agentsessions',
    agenttemplate: 'agenttemplates', project: 'projects', team: 'teams',
    role: 'roles', a2apolicy: 'a2apolicies', config: 'config',
  };
  return K[kind];
}
function kindOfApi(api) {
  const fn = api && api.fn;
  const map = {
    job: 'job', agent: 'agent', cronJob: 'cronjob', agentSession: 'agentsession',
  };
  return map[fn];
}

function dedupe(entries) {
  const seen = new Set();
  const out = [];
  for (const e of entries) {
    const key = `${e.id}|${(e.routes || []).join(',')}|${(e.roles || []).join(',') || '*'}`;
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
  checkNoFixtureNames();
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

// A3b: the walk must not hard-code any fixture-name object anywhere — pages,
// the generator, the baked table and the driver specs all key by route PATTERN
// and carry {ns}/{name}/{prefix} placeholders filled from the run's own
// run-prefixed objects. `--check` fails when a known fixture token is found in
// any of these sources (old A2/round-1 names must not reappear).
const FIXTURE_TOKENS = ('fix-auth-bug opencode-agent daily-vuln-scan configmap-reader standard-base').split(' ');
const NAME_SOURCES = [
  path.join(__dirname, 'pages.js'),
  path.join(__dirname, 'effect-table.gen.js'),
  OUT,
  path.join(__dirname, 'walk.spec.js'),
  path.join(__dirname, 'proof.js'),
  path.join(__dirname, 'objects.js'),
];
function checkNoFixtureNames() {
  const hits = [];
  for (const f of NAME_SOURCES) {
    if (!fs.existsSync(f)) continue;
    let txt = fs.readFileSync(f, 'utf8');
    // The token-declaration line itself legitimately names the forbidden tokens;
    // exclude it (and any comment that lists them) from the scan.
    txt = txt.split('\n').filter((l) => !l.includes('FIXTURE_TOKENS')).join('\n');
    for (const tok of FIXTURE_TOKENS) {
      for (let i = txt.indexOf(tok); i !== -1; i = txt.indexOf(tok, i + 1)) {
        hits.push(`${path.basename(f)}:${tok}`);
      }
    }
  }
  if (hits.length) {
    throw new Error('A3b fixture-name check failed (no fixture object name may remain in pages/generator/table/specs): ' + hits.join(', '));
  }
}

module.exports = { generate, build, RULES };
if (require.main === module) main();
