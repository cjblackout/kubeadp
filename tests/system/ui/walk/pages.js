'use strict';

// pages.js — the route catalog of the Step B walk.
//
// For every page (route) that the generator enacts, this holds the RESOURCE
// facts the per-component rules express their effects against: the resource
// noun, the object/API to read for object effects, the destructive (delete /
// stop) request facts for action effects, and the list API for filter-sort
// effects. A route with no entry here stays OPEN: its controls are reported and
// counted, never hand-written.
//
// This is DATA, not logic: the semantics for each effect live in the rule
// (effect-table.gen.js), which reads these facts.

const fs = require('fs');
const path = require('path');

// The routes the walk enacts this round, with the facts each page must expose
// for the rules it carries. Facts are expressed in the terms the rules use.
const PAGES = {
  // /jobs — list of jobs. ActionIconButtons row delete + ResourceFilter.
  '/jobs': {
    noun: 'job',
    destructive: {
      titlePrefix: 'Delete ',
      confirm: 'Delete',
      method: 'DELETE',
      // pathname regex, anchored (the driver now matches the URL pathname).
      path: 'regex:^/api/v1/namespaces/[^/]+/jobs/[^/]+$',
      answer: 'deleted',
      note: 'Row delete on /jobs: confirm, assert a DELETE job request went out and the toast answer is shown. (Fault: a button without a request.)',
    },
    filter: {
      placeholder: 'Filter jobs by name',
      value: 'fix',
      ref: { via: 'listJobsQ', query: { name: 'fix' }, listKey: 'jobs' },
      note: 'Filter jobs by name then Apply: the visible rows must equal exactly what the API returns for that query. (Fault: a filter that does nothing.)',
    },
  },

  // /jobs/default/fix-auth-bug — one job detail. Inline display-name edit.
  '/jobs/default/fix-auth-bug': {
    noun: 'job',
    object: {
      get: { fn: 'job', arg: { ns: 'default', name: 'fix-auth-bug' } },
      changed: 'displayName',
      to: 'Auth hotfix v2',
      placeholder: 'Display name',
      note: 'Edit Display Name on the job detail: PATCHes displayName; read the job from the API before/after and assert the stored field changed AND differed before. (Fault: a field that is not stored.)',
    },
  },
};

function loadPages() {
  return PAGES;
}

module.exports = { loadPages, PAGES };
