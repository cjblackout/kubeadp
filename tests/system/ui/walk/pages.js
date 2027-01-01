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
// Most facts are the SAME FUNCTION of the resource kind (list page = row
// delete + name filter; detail page = avoid-the-request + object rename), so
// they are produced from ONE list of kinds (KINDS) and only the exceptions are
// written by hand. This is DATA, not logic: the semantics for each effect live
// in the rule (effect-table.gen.js), which reads these facts.

const fs = require('fs');
const path = require('path');

// One entry per resource kind. `list`/`detail` derive the concrete control-map
// routes; `rest` names the independent read/list helpers when they exist.
const KINDS = [
  {
    id: 'job', noun: 'job',
    list: '/jobs', listKey: 'jobs', listApi: 'listJobsQ',
    filter: { placeholder: 'Filter jobs by name', value: 'fix' },
    detail: { ns: 'default', name: 'fix-auth-bug', route: '/jobs/default/fix-auth-bug' },
    rest: { item: { fn: 'job' }, list: 'listJobsQ' },
    // Row delete on the list page (ActionIconButtons). The request path is the
    // KIND function: /api/v1/namespaces/NS/jobs/NAME.
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'agent', noun: 'agent',
    list: '/agents', listKey: 'agents', // no queryable list fn in rest.js
    filter: { placeholder: 'Filter agents by name', value: 'open' },
    detail: { ns: 'default', name: 'opencode-agent', route: '/agents/default/opencode-agent' },
    rest: { item: { fn: 'agent' } },
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'cronjob', noun: 'cron job',
    list: '/cronjobs', listKey: 'cronjobs',
    filter: { placeholder: 'Filter cron jobs by name', value: 'daily' },
    detail: { ns: 'default', name: 'daily-vuln-scan', route: '/cronjobs/default/daily-vuln-scan' },
    rest: { item: { fn: 'cronJob' } },
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'agentsession', noun: 'session',
    list: '/sessions', listKey: 'sessions',
    filter: { placeholder: 'Filter sessions by name', value: 'research' },
    detail: { ns: 'test', name: 's1', route: '/sessions/test/s1' },
    rest: { item: { fn: 'agentSession' } },
    // Sessions row action is a RowActionButton; the ActionIconButtons control on
    // /sessions is the share/other affordance, so no uniform row delete here:
    // detail page carries the concrete stop/restart/delete.
  },
  {
    id: 'project', noun: 'project',
    list: '/projects', listKey: 'projects',
    filter: { placeholder: 'Filter projects by name', value: 'web' },
    detail: { ns: 'default', name: 'web', route: '/projects/default/web' },
    rest: null, // no project read in rest.js -> object effect cannot be asserted
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'team', noun: 'team',
    list: '/teams', listKey: 'teams',
    filter: { placeholder: 'Filter teams by name', value: 'platform' },
    detail: { ns: 'default', name: 'platform', route: '/teams/default/platform' },
    rest: null,
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'role', noun: 'role',
    list: '/roles', listKey: 'roles',
    filter: { placeholder: 'Filter roles by name', value: 'configmap' },
    detail: { ns: 'default', name: 'configmap-reader', route: '/roles/default/configmap-reader' },
    rest: null,
    rowDelete: { method: 'DELETE', confirm: 'Delete', answer: 'deleted' },
  },
  {
    id: 'agenttemplate', noun: 'agent template',
    list: '/templates', listKey: 'templates',
    filter: { placeholder: 'Filter templates by name', value: 'standard' },
    detail: { ns: 'default', name: 'standard-base', route: '/templates/default/standard-base' },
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

// Build the PAGES route catalog from KINDS. Returns the object loadTable and
// the generator consume: route -> page facts.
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
        // for a real 404-after-delete assertion: the row object is read by kind.
        listFacts.destructive = {
          titlePrefix: TITLE_DELETE,
          confirm: k.rowDelete.confirm,
          method: k.rowDelete.method,
          path: deletePath(resourcePlural),
          pathConcrete: `/api/v1/namespaces/${k.detail?.ns || 'default'}/${resourcePlural}/${k.detail?.name || ''}`,
          get: k.detail ? { kind: k.id, arg: { ns: k.detail.ns, name: k.detail.name } } : null,
          answer: k.rowDelete.answer,
          note: `Row delete on ${k.list}: confirm, assert a ${k.rowDelete.method} ${resourcePlural} request went out and the toast answer is shown.`,
        };
      }
      PAGES[k.list] = listFacts;
    }

    // -- detail page ---------------------------------------------------
    if (k.detail && k.detail.route) {
      const d = k.detail;
      const detail = {
        noun: k.noun,
        resourcePlural,
        // object rename (Edit Display Name) only where an independent REST read
        // exists for the kind and the detail actually offers the inline editor.
        object: k.rest && k.rest.item
          ? {
              get: { kind: k.id, arg: { ns: d.ns, name: d.name } },
              // displayName is the only field every detail's inline editor edits.
              changed: 'displayName',
              to: 'Renamed via walk',
              placeholder: 'Display name',
              note: `Inline display-name edit on ${d.route}: PATCHes displayName; read the ${k.noun} from the API before/after and assert the stored field changed AND differed before.`,
            }
          : null,
      };
      PAGES[d.route] = detail;
    }
  }

  // -- hand-written exceptions ------------------------------------------
  // Detail pages carry richer action buttons (stop/run/suspend/resume) that the
  // kind rule cannot capture uniformly; add them here per page.

  // Job detail already carries its delete via the generic ActionIconButtons
  // entry on /jobs (row delete) — the detail header Delete is a separate
  // control with its own dialog; fill it (see effect-table.gen.js page-action
  // rule). Keep the /jobs/default/fix-auth-bug object rename to a distinct,
  // definitely-different value for the detail edit.
  if (PAGES['/jobs/default/fix-auth-bug']) {
    PAGES['/jobs/default/fix-auth-bug'].object.to = 'Auth hotfix v2';
  }

  return PAGES;
}

function loadPages() {
  return buildPages();
}

module.exports = { loadPages, buildPages, KINDS };
