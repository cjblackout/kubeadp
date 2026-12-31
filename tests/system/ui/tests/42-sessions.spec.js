'use strict';

// A session's day in the console: the global Sessions list, the create form,
// the readback through the API and the CR, and the delete confirmation.
// Every displayed value is compared against the REST API or the CR; the UI
// is the system under test, never the source of truth.
//
// replaces (tests/ui, MOVED.md):
//   ui-b/17-new-pages-and-wording  — ui_sessions_table, ui_sessions_page, ui_sessions_page_direct
//   ui-b/27-run-settings-forms     — ui_session_create_form_orchestrator
//   ui-b/18-full-route-coverage    — ui_route_sessions (the deep-link redirect part stays with 19-dd-sessions-redirect)
//   ui-b/20-deletion-confirmations — the session delete dialog
// The agent-page drawer mechanics (rows, collapse, redirect, engine) stay with
// 10-d4-session-engine, 19-dd-sessions-redirect and 20-de-session-collapse.

const { test } = require('./fixtures');
const { equal, notIncludes, fail } = require('../lib/assert');

test('the sessions list, create form and delete confirmation match the API and the CR', async ({ fixture: fx, rest, k8s, runner, sessions }) => {
  const NS = fx.namespace;
  const agent = fx.agent.name;
  const project = Object.keys(fx.worker).map((k) => k.split('/')[0]).filter(Boolean)[0];
  if (!project) fail('the fixture names no project for the session');

  // The model the agent offers; the first one is enough to drive the form.
  const mv = await rest.agentWorkerModels(NS, agent);
  const models = Array.isArray(mv) ? mv : ((mv && mv.models) || []);
  const model = models.length > 0 ? (models[0].id || models[0].name) : null;
  if (!model) fail(`the agent ${agent} exposes no models through the API`);

  const NAME = 'uitest-42-session';
  const DISPLAY = 'uitest 42 display';

  try {
    // (1) The list shows exactly what the API lists, with the same state.
    await sessions.openList();
    const api0 = await rest.agentSessions(NS);
    const items0 = (api0.sessions || []).filter((s) => s.namespace === NS);
    const rows0 = await sessions.listRows();
    equal(rows0.length, items0.length, 'session list rows vs API count');
    for (const s of items0) {
      const row = rows0.find((r) => r.name === s.name);
      if (!row) fail(`session list: ${s.name} is not shown`);
      equal(row.state, s.phase, `session list state vs API phase: ${s.name}`);
    }

    // (2) Create the session through the form.
    await sessions.createSession({ name: NAME, displayName: DISPLAY, agent, project, model });

    // (3) The API knows the submitted values.
    const created = await rest.agentSession(NS, NAME);
    equal(created.agentName, agent, 'created session agent vs submitted');
    equal(created.displayName, DISPLAY, 'created session display name vs submitted');

    // (4) The CR agrees with the submitted values.
    const cr = await k8s.sessionCR(NS, NAME);
    equal(cr.spec.displayName, DISPLAY, 'CR display name vs submitted');
    equal(cr.spec.agentRef.name, agent, 'CR agentRef vs submitted');

    // (5) The new session appears in the list with the API's phase.
    await sessions.openList();
    const api1 = await rest.agentSessions(NS);
    const createdRow = (api1.sessions || []).find((s) => s.name === NAME);
    if (!createdRow) fail('created session is missing from the API list');
    const rows1 = await sessions.listRows();
    const row1 = rows1.find((r) => r.name === NAME);
    if (!row1) fail('created session is not shown in the list');
    equal(row1.state, createdRow.phase, 'created session list state vs API phase');

    // (6) Delete it through the confirmation; it is gone from the API and the list.
    await sessions.deleteSession(NAME);
    let code = null;
    try {
      await rest.agentSession(NS, NAME);
    } catch (e) {
      const mm = /-> (\d{3})/.exec(String(e.message));
      code = mm ? mm[1] : null;
    }
    equal(code, '404', 'deleted session is gone from the API');
    const rows2 = await sessions.listRows();
    notIncludes(rows2.map((r) => r.name), NAME, 'deleted session row is gone from the list');
  } finally {
    try { await rest.deleteAgentSession(NS, NAME); } catch { /* already deleted */ }
  }
});
