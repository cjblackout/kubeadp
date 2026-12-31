'use strict';

// D3 defect journey — UI defect 1: empty model list on a fresh opencode agent.
//
// A freshly created worker reports the model ids of its engine. The dashboard
// Models tab must list them (with the count in the heading). The J6-01 system
// case asserts the /worker/models endpoint; here the dashboard tab is compared
// against BOTH the fixture manifest and the REST endpoint — the defect is that
// the tab could show "No models configured" (or a count of 0) even though the
// worker genuinely has models.
//
//   models-dashboard  -> heading count + model ids + provider chips equal the
//                        fixture models
//   models-rest       -> the REST /worker/models list agrees with the fixture
//   models-agree      -> the dashboard and the REST endpoint agree with each other

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');

test.describe('D3 agent detail — models', () => {
  test('model list on the Models tab matches the fixture and the worker API', async ({
    fixture: fx,
    rest,
    agentDetail,
  }) => {
    const ns = fx.namespace;
    const agent = fx.agent.name;
    const want = fx.models;
    if (!want || !want.length) fail('fixture manifest has no models to verify (D3 pre-condition missing)');

    // Load the agent detail page on the Models tab.
    await agentDetail.open('models');

    // ================= dashboard model cards =================
    const state = await agentDetail.modelsState();
    if (state.emptyMarker) {
      fail(`Models tab shows the empty marker ("No models configured"), fixture has ${want.length} model(s)`);
    }
    equal(state.count, want.length, `models heading count (dashboard vs fixture)`);
    if (state.models.length !== want.length) {
      fail(`Models tab lists ${state.models.length} model(s), fixture has ${want.length}; ids=${JSON.stringify(state.models.map((m) => m.id))}`);
    }
    for (let i = 0; i < want.length; i++) {
      equal(state.models[i].id, want[i].id, `model[${i}] id (dashboard vs fixture)`);
      if (want[i].provider) {
        equal(state.models[i].provider, want[i].provider, `model[${i}] provider (dashboard vs fixture)`);
      }
    }

    // ================= REST worker models endpoint =================
    const list = await rest.agentWorkerModels(ns, agent);
    const rows = Array.isArray(list) ? list : (list.models || []);
    if (rows.length !== want.length) {
      fail(`REST /worker/models lists ${rows.length} model(s), fixture has ${want.length}; ids=${JSON.stringify(rows.map((r) => r.id))}`);
    }
    for (let i = 0; i < want.length; i++) {
      const r = rows[i % rows.length];
      equal(r.id, want[i].id, `model[${i}] id (REST vs fixture)`);
      if (want[i].provider) equal(r.provider, want[i].provider, `model[${i}] provider (REST vs fixture)`);
    }

    // sub-check: the dashboard and the REST endpoint agree on the model ids
    for (let i = 0; i < want.length; i++) {
      equal(state.models[i % state.models.length].id, rows[i % rows.length].id, `model[${i}] id (dashboard vs REST)`);
    }
  });
});
