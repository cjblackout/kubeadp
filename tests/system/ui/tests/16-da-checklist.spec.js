'use strict';

// Defect case (UI-8): an empty job checklist. A job that kept no to-do list
// must report an EMPTY checklist, not a fabricated one (the J6-07 defect). The
// fixture's `emptyChecklistJob` models a plain completed run with nothing to
// show; both the REST /todo response and the dashboard Todo tab for that job
// must be empty. Any fabricated item (e.g. a stub todo that never existed) is
// the defect.

const { test } = require('./fixtures.js');
const { deepEqual, equal, fail } = require('../lib/assert');
const { JobDetailPage } = require('../pages/jobDetail.page');

test.describe('empty job checklist (J6-07)', () => {
  test('a job that kept no list shows an empty checklist on API and Todo tab', async ({
    fixture: fx,
    rest,
    runner,
  }) => {
    const minor = fx.emptyChecklistJob;
    if (!minor || !minor.name) fail('fixture has no emptyChecklistJob to verify (UI-8 pre-condition missing)');
    const ns = fx.namespace;
    const name = minor.name;

    // ---- API: /todo for this job must be empty -------------------------------
    const apiTodo = await rest.jobTodo(ns, name);
    if (!Array.isArray(apiTodo)) fail(`API /todo is not a list: ${JSON.stringify(apiTodo).slice(0, 200)}`);
    deepEqual(apiTodo, [], 'API /todo for the no-checklist job vs expected empty list');

    // ---- dashboard: Todo tab for this job must show the empty state ----------
    const dp = new JobDetailPage(runner, runner.page, ns, name);
    await dp.open('todo');
    const shown = await dp.todos();
    if (!Array.isArray(shown)) fail(`Todo tab did not return a checklist: ${JSON.stringify(shown).slice(0, 200)}`);
    deepEqual(shown, [], 'dashboard Todo tab for the no-checklist job vs expected empty list');

    // both surfaces agree (both must be empty)
    equal(shown.length, apiTodo.length, 'dashboard Todo tab length vs API /todo length');
  });
});
