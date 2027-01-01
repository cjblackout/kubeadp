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
// routes; patternOf() maps each concrete route back to its pattern here, so the
// generator and the walk both key the table by pattern. Only the NAME is filled
// in at navigation time (fill/fillRoute): the pattern is static, the address is
// concrete. Today (A3a) the patterns are filled with the same fixture objects
// the A2 walk created (FILL); A3b replaces those names with the walk's own
// run-created objects.
//
// Most facts are the SAME FUNCTION of the resource kind (list page = row
// delete + name filter; detail page = avoid-the-request + object rename), so
// they are produced from ONE list of kinds (KINDS) and only the exceptions are
// written by hand. This is DATA, not logic: the semantics for each effect live
// in the rule (effect-table.gen.js), which reads these facts.

const fs = require('fs');
const path = require('path');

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

// The object that fills each detail pattern at navigation time *today* (A3a):
// the same fixture objects the A2 walk created. Keyed by kind. A3b replaces the
// names with the walk's own run-created objects (export_objects.py).
const FILL = {
  job: { ns: 'default', name: 'fix-auth-bug' },
  agent: { ns: 'default', name: 'opencode-agent' },
  cronjob: { ns: 'default', name: 'daily-vuln-scan' },
  agentsession: { ns: 'test', name: 's1' },
  project: { ns: 'default', name: 'web' },
  team: { ns: 'default', name: 'platform' },
  role: { ns: 'default', name: 'configmap-reader' },
  agenttemplate: { ns: 'default', name: 'standard-base' },
};

// One entry per resource kind. `list` gives the concrete list/create routes;
// `detail` gives the PATTERN of the detail page (and the /edit page). `rest`
// names the independent read/list helpers when they exist.
const KINDS = [
  {
    id: 'job', noun: 'job',
    list: '/jobs', listKey: 'jobs', listApi: 'listJobsQ',
    filter: { placeholder: 'Filter jobs by name', value: 'fix' },
    detail: { pattern: DETAIL_PATTERN.job },
    rest: { item: { fn: 'job' }, list: 'listJobsQ' },
    // Row delete on the list page (ActionIconButtons). The request path is the
    // KIND function: /api/v1/namespaces/NS/jobs/NAME.
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'agent', noun: 'agent',
    list: '/agents', listKey: 'agents', // no queryable list fn in rest.js
    filter: { placeholder: 'Filter agents by name', value: 'open' },
    detail: { pattern: DETAIL_PATTERN.agent },
    rest: { item: { fn: 'agent' } },
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'cronjob', noun: 'cron job',
    list: '/cronjobs', listKey: 'cronjobs',
    filter: { placeholder: 'Filter cron jobs by name', value: 'daily' },
    detail: { pattern: DETAIL_PATTERN.cronjob },
    rest: { item: { fn: 'cronJob' } },
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'agentsession', noun: 'session',
    list: '/sessions', listKey: 'sessions',
    filter: { placeholder: 'Filter sessions by name', value: 'research' },
    detail: { pattern: DETAIL_PATTERN.agentsession },
    rest: { item: { fn: 'agentSession' } },
    // Sessions row action is a RowActionButton; the ActionIconButtons control on
    // /sessions is the share/other affordance, so no uniform row delete here:
    // detail page carries the concrete stop/restart/delete.
  },
  {
    id: 'project', noun: 'project',
    list: '/projects', listKey: 'projects',
    filter: { placeholder: 'Filter projects by name', value: 'web' },
    detail: { pattern: DETAIL_PATTERN.project },
    rest: null, // no project read in rest.js -> object effect cannot be asserted
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'team', noun: 'team',
    list: '/teams', listKey: 'teams',
    filter: { placeholder: 'Filter teams by name', value: 'platform' },
    detail: { pattern: DETAIL_PATTERN.team },
    rest: null,
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'role', noun: 'role',
    list: '/roles', listKey: 'roles',
    filter: { placeholder: 'Filter roles by name', value: 'configmap' },
    detail: { pattern: DETAIL_PATTERN.role },
    rest: null,
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'agenttemplate', noun: 'agent template',
    list: '/templates', listKey: 'templates',
    filter: { placeholder: 'Filter templates by name', value: 'standard' },
    detail: { pattern: DETAIL_PATTERN.agenttemplate },
    rest: null,
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
];

const KINDS_BY_ID = Object.fromEntries(KINDS.map((k) => [k.id, k]));

// The resource DELETE request path as a regex string (matched against the URL
// PATHNAME by the walk), of the KIND-function form the supervisor described:
// /api/v1/namespaces/NS/KINDs/NAME with the concrete names unknown at generate
// time (the walk deletes the first fixture row).
const deletePath = (resourcePlural, methodPath = resourcePlural) =>
  `regex:^/api/v1/namespaces/[^/]+/${methodPath}/[^/]+$`;

const TITLE_DELETE = 'Delete';

// Substitute :ns / :name in a pattern to get the concrete address.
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

// Map a concrete control-map route back to its pattern: a route that equals the
// filled detail (or detail edit) pattern of a kind collapses to that pattern;
// any other route (list, create, cluster role, non-object) stays as it is.
function patternOf(route) {
  for (const k of KINDS) {
    const p = k.detail && k.detail.pattern;
    if (!p) continue;
    if (fill(p, FILL[k.id]) === route) return p;
    if (fill(p + '/edit', FILL[k.id]) === route) return p + '/edit';
  }
  return route;
}

// The concrete URL to navigate for a (possibly pattern) route: fills detail
// patterns with today's FILL object; non-pattern routes pass through.
function fillRoute(route) {
  const kind = patternKind(route);
  return kind ? fill(route, FILL[kind]) : route;
}

// Build the PAGES route catalog from KINDS. Returns the object loadTable and
// the generator consume: route -> page facts (routes are PATTERNS for detail).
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
        const f = FILL[k.id] || {};
        // Concrete delete path + object read for the refused (viewer) proof and
        // for a real 404-after-delete assertion: the row object is read by kind.
        listFacts.destructive = {
          titlePrefix: TITLE_DELETE,
          confirm: k.rowDelete.confirm,
          method: k.rowDelete.method,
          path: deletePath(resourcePlural),
          pathConcrete: `/api/v1/namespaces/${f.ns || 'default'}/${resourcePlural}/${f.name || ''}`,
          get: k.detail ? { kind: k.id, arg: { ns: f.ns, name: f.name } } : null,
          answer: k.rowDelete.answer,
          note: `Row delete on ${k.list}: confirm, assert a ${k.rowDelete.method} ${resourcePlural} request went out and the toast answer is shown.`,
        };
      }
      PAGES[k.list] = listFacts;
    }

    // -- detail page (keyed by PATTERN) --------------------------------
    if (k.detail && k.detail.pattern) {
      const f = FILL[k.id] || {};
      const detail = {
        noun: k.noun,
        resourcePlural,
        // object rename (Edit Display Name) only where an independent REST read
        // exists for the kind and the detail actually offers the inline editor.
        object: k.rest && k.rest.item
          ? {
              get: { kind: k.id, arg: { ns: f.ns, name: f.name } },
              // displayName is the only field every detail's inline editor edits.
              changed: 'displayName',
              to: 'Renamed via walk',
              placeholder: 'Display name',
              note: `Inline display-name edit on ${k.detail.pattern}: PATCHes displayName; read the ${k.noun} from the API before/after and assert the stored field changed AND differed before.`,
            }
          : null,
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
  FILL,
  fill,
  patternKind,
  patternOf,
  fillRoute,
};
