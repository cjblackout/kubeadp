'use strict';

// pages.js — the route catalog of the Step B walk.
//
// For every page (route) that the generator enacts, this holds the RESOURCE
// facts the per-component rules express their effects against: the resource
// noun, the object/API to read for object effects, the destructive (delete /
// stop / run / suspend / resume) request facts for action effects, and the list
// API for filter-sort effects. A route with no entry here stays OPEN: its
// controls are reported and counted, never hand-written.
//
// The DETAIL routes are PATTERNS (/jobs/:ns/:name), not concrete addresses. The
// control map (ui/test/control-map.json) stays untouched and records concrete
// routes; patternOf() maps a concrete route back to its pattern STRUCTURALLY
// (base + two segments), so the generator and the walk both key the table by
// pattern. The concrete object that fills a pattern is the walk's OWN run-
// created object (A3b): createRunObjects() builds one object per kind from
// export_objects.py, prefixed with the run id, and `objects` (kind -> {ns,
// name}) goes to fill() at navigation time. The table therefore contains NO
// names: wherever a concrete object would appear it carries the {ns} / {name} /
// {prefix} placeholders that the walk materializes against `objects` when it
// uses the entry (pages.js and the generator only write placeholders).
//
// Most facts are the SAME FUNCTION of the resource kind (list page = row
// delete + name filter; detail page = avoid-the-request + object rename), so
// they are produced from ONE list of kinds (KINDS) and only the exceptions are
// written by hand. This is DATA, not logic: the semantics for each effect live
// in the rule (effect-table.gen.js), which reads these facts.

const fs = require('fs');
const path = require('path');

// Placeholders the walk materializes at use time (A3b): the effect table and
// the generator carry these, never a concrete object name.
const NS = '{ns}';
const NAME = '{name}';
const PREFIX = '{prefix}';

// The PATTERN each kind's detail page is keyed by.
const DETAIL_PATTERN = {
  job: '/jobs/:ns/:name',
  agent: '/agents/:ns/:name',
  cronjob: '/cronjobs/:ns/:name',
  agentsession: '/sessions/:ns/:name',
  project: '/projects/:ns/:name',
  team: '/teams/:ns/:name',
  role: '/roles/:ns/:name',
  agenttemplate: '/templates/:ns/:name',
};

// One entry per resource kind. `list` gives the concrete list/create routes;
// `detail` gives the PATTERN of the detail page (and the /edit page). `rest`
// names the independent read/list helpers when they exist.
const KINDS = [
  {
    id: 'job', noun: 'job',
    list: '/jobs', listKey: 'jobs', listApi: 'listJobsQ',
    filter: { placeholder: 'Filter jobs by name', value: PREFIX },
    detail: { pattern: DETAIL_PATTERN.job },
    rest: { item: { fn: 'job' }, list: 'listJobsQ' },
    deleteBy: 'name', // list row delete is pinned by the run object name
    // Row delete on the list page (ActionIconButtons). The request path is the
    // KIND function: /api/v1/namespaces/NS/jobs/NAME.
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'agent', noun: 'agent',
    list: '/agents', listKey: 'agents', // no queryable list fn in rest.js
    filter: { placeholder: 'Filter agents by name', value: PREFIX },
    detail: { pattern: DETAIL_PATTERN.agent },
    detailDelete: true, // detail header has a Destroy/DeleteIconButton
    rest: { item: { fn: 'agent' } },
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'cronjob', noun: 'cron job',
    list: '/cronjobs', listKey: 'cronjobs',
    filter: { placeholder: 'Filter cron jobs by name', value: PREFIX },
    detail: { pattern: DETAIL_PATTERN.cronjob },
    detailDelete: true, // detail header has a Destroy/DeleteIconButton
    rest: { item: { fn: 'cronJob' } },
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'agentsession', noun: 'session',
    list: '/sessions', listKey: 'sessions',
    filter: { placeholder: 'Filter sessions by name', value: PREFIX },
    detail: { pattern: DETAIL_PATTERN.agentsession },
    rest: { item: { fn: 'agentSession' } },
    // Sessions row action is a RowActionButton; the ActionIconButtons control on
    // /sessions is the share/other affordance, so no uniform row delete here:
    // detail page carries the concrete stop/restart/delete.
  },
  {
    id: 'project', noun: 'project',
    list: '/projects', listKey: 'projects',
    filter: { placeholder: 'Filter projects by name', value: PREFIX },
    detail: { pattern: DETAIL_PATTERN.project },
    rest: null, // no project read in rest.js -> object effect cannot be asserted
    deleteBy: 'name', // list row delete is pinned by the run object name
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'team', noun: 'team',
    list: '/teams', listKey: 'teams',
    filter: { placeholder: 'Filter teams by name', value: PREFIX },
    detail: { pattern: DETAIL_PATTERN.team },
    rest: null,
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'role', noun: 'role',
    list: '/roles', listKey: 'roles',
    filter: { placeholder: 'Filter roles by name', value: PREFIX },
    detail: { pattern: DETAIL_PATTERN.role },
    detailDelete: true, // detail header has a Destroy/DeleteIconButton
    rest: null,
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'agenttemplate', noun: 'agent template',
    list: '/templates', listKey: 'templates',
    filter: { placeholder: 'Filter templates by name', value: PREFIX },
    detail: { pattern: DETAIL_PATTERN.agenttemplate },
    rest: null,
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
];

const KINDS_BY_ID = Object.fromEntries(KINDS.map((k) => [k.id, k]));

// The resource DELETE request path as a regex string (matched against the URL
// PATHNAME by the walk), of the KIND-function form the supervisor described:
// /api/v1/namespaces/NS/KINDs/NAME with the concrete names unknown at generate
// time (the walk deletes the run-created row).
const deletePath = (resourcePlural, methodPath = resourcePlural) =>
  `regex:^/api/v1/namespaces/[^/]+/${methodPath}/[^/]+$`;

const TITLE_DELETE = 'Delete';

// Substitute :ns / :name in a pattern to get the concrete address of `obj`.
function fill(pattern, obj) {
  return pattern.replace(':ns', obj.ns).replace(':name', obj.name);
}

// The kind (id) a detail pattern belongs to, or null if it is not a detail
// (list/create) pattern.
function patternKind(pattern) {
  for (const k of KINDS) {
    if (pattern === (k.detail && k.detail.pattern)) return k.id;
    if (k.detail && k.detail.pattern && pattern === k.detail.pattern + '/edit') return k.id;
  }
  return null;
}

// Map a concrete control-map route back to its pattern STRUCTURALLY: a route of
// the shape `/<base>/<seg>/<seg>` (a detail) or `/<base>/<seg>/<seg>/edit` (its
// edit page) collapses to the kind's detail pattern, regardless of the concrete
// names (the walk fills them at navigation with run-created objects, so the
// recorded concrete names can never be matched by equality). Two kinds are kept
// CONCRETE by the shape itself: list/create routes (one extra segment) and the
// cluster-scoped role page `/roles/cluster/<name>`, whose `cluster` segment is
// the reserved pseudo-namespace for scope='cluster' roles — it has no pattern
// (the cluster-role view/edit stay OPEN, they never collapse to a namespaced
// detail).
function patternOf(route) {
  for (const k of KINDS) {
    const p = k.detail && k.detail.pattern;
    if (!p) continue;
    if (route === p) return p; // already a pattern
    if (route === p + '/edit') return p + '/edit';
    const base = p.slice(0, p.indexOf('/:ns')); // e.g. /jobs
    const seg = new RegExp('^' + base + '/([^/]+)/([^/]+)$');
    const edit = new RegExp('^' + base + '/([^/]+)/([^/]+)/edit$');
    const dm = route.match(seg);
    const em = route.match(edit);
    if (dm || em) {
      const ns = (dm || em)[1];
      if (k.id === 'role' && ns === 'cluster') continue; // cluster role: stays concrete (OPEN)
      return em ? p + '/edit' : p;
    }
  }
  return route;
}

// The concrete URL to navigate for a (possibly pattern) route: fills a detail
// pattern with its kind's run-created object from `objects`; non-detail routes
// (list/create/cluster-role) pass through unchanged.
function fillRoute(route, objects) {
  const kind = patternKind(route);
  const obj = kind && objects && objects[kind];
  return kind && obj ? fill(route, obj) : route;
}

// Build the PAGES route catalog from KINDS. Returns the object loadTable and
// the generator consume: route -> page facts (routes are PATTERNS for detail).
// Wherever a concrete object name would be placed (object read, concrete delete
// path, filter value) the fact carries the {ns} / {name} / {prefix} PLACEHOLDER
// (A3b): the walk materializes them from its run-created `objects` when it uses
// the entry, so the catalogue and the committed table contain no fixture names.
function buildPages() {
  const PAGES = {};

  for (const k of KINDS) {
    const plural = k.id === 'agentsession' ? 'sessions' : k.plural || (k.id + 's');
    const resourcePlural = k.id === 'agentsession' ? 'agentsessions' : (k.id + 's');

    // -- list page -----------------------------------------------------
    if (k.list) {
      const listFacts = {
        noun: k.noun,
        resourcePlural,
        filter: k.filter && k.rest && k.rest.list
          ? {
              ...k.filter,
              ref: { via: k.rest.list, query: { name: k.filter.value }, listKey: k.listKey },
            }
          : null, // no independent queryable list API -> filter stays OPEN
      };
      if (k.rowDelete) {
        // Concrete delete path + object read for the refused (viewer) proof and
        // for a real 404-after-delete assertion: the row object is the walk's
        // run-created object, so the path and read carry PLACEHOLDERS that the
        // walk fills against `objects` at use time (A3b).
        listFacts.destructive = {
          titlePrefix: TITLE_DELETE,
          confirm: k.rowDelete.confirm,
          method: k.rowDelete.method,
          path: deletePath(resourcePlural),
          pathConcrete: `/api/v1/namespaces/${NS}/${resourcePlural}/${NAME}`,
          get: k.detail ? { kind: k.id, arg: { ns: NS, name: NAME } } : null,
          answer: k.rowDelete.answer,
          deleteKind: k.deleteBy === 'name' ? 'delete' : undefined,
          note: `Row delete on ${k.list}: confirm, assert a ${k.rowDelete.method} ${resourcePlural} request went out and the toast answer is shown.`,
        };
      }
      PAGES[k.list] = listFacts;
    }

    // -- detail page (keyed by PATTERN) --------------------------------
    if (k.detail && k.detail.pattern) {
      const detail = {
        noun: k.noun,
        resourcePlural,
        // object rename (Edit Display Name) only where an independent REST read
        // exists for the kind and the detail actually offers the inline editor.
        object: k.rest && k.rest.item
          ? {
              get: { kind: k.id, arg: { ns: NS, name: NAME } },
              // displayName is the only field every detail's inline editor edits.
              changed: 'displayName',
              to: 'Renamed via walk',
              placeholder: 'Display name',
              note: `Inline display-name edit on ${k.detail.pattern}: PATCHes displayName; read the ${k.noun} from the API before/after and assert the stored field changed AND differed before.`,
            }
          : null,
        // Detail header destroy (agent/cronjob/role): cancel sends no DELETE and
        // leaves the object unchanged; Delete sends it and a later read answers
        // gone (404). Only kinds with a header DeleteIconButton get a `del` fact.
        del: k.detailDelete
          ? {
              title: TITLE_DELETE,
              cancel: 'Cancel',
              confirm: 'Delete',
              method: 'DELETE',
              pathConcrete: `/api/v1/namespaces/${NS}/${resourcePlural}/${NAME}`,
              get: { kind: k.id, arg: { ns: NS, name: NAME } },
              note: `Detail delete of ${k.noun} ${k.detail.pattern}: Cancel sends no DELETE and leaves the object unchanged; Delete sends it and a later read answers gone (404).`,
            }
          : undefined,
      };
      PAGES[k.detail.pattern] = detail;
    }
  }

  // -- hand-written exceptions ------------------------------------------
  // Detail pages carry richer action buttons (stop/run/suspend/resume) that the
  // kind rule cannot capture uniformly; add them here per page.

  // Job detail already carries its delete via the generic ActionIconButtons
  // entry on /jobs (row delete) — the detail header Delete is a separate
  // control with its own dialog; fill it (see effect-table.gen.js page-action
  // rule). Keep the job detail object rename to a distinct, definitely-different
  // value for the detail edit.
  const jp = KINDS_BY_ID.job.detail.pattern;
  if (PAGES[jp] && PAGES[jp].object) {
    PAGES[jp].object.to = 'Auth hotfix v2';
  }

  return PAGES;
}

function loadPages() {
  return buildPages();
}

module.exports = {
  loadPages,
  buildPages,
  KINDS,
  DETAIL_PATTERN,
  NS,
  NAME,
  PREFIX,
  fill,
  patternKind,
  patternOf,
  fillRoute,
};
