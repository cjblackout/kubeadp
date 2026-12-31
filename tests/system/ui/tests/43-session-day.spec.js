'use strict';

// A session's whole day in the console: created with every form-exposed
// setting, its terminal opened for a second viewer, write access taken over,
// a message sent, a share link created and opened as a stranger and then
// limited and removed, its display name edited, then stopped, started,
// restarted and deleted. Every displayed value (the name, the state, the
// files and the log) is compared against the REST API or the CR — the object
// read through lib is the source of truth, the page is the system under test.
//
// The terminal-plane steps (attach, second viewer, write takeover, the typed
// message, the share link opened as a stranger) need a RUNNING session and
// the terminal WebSocket, so they run against the test cluster; they are
// written as the product should behave.
//
// replaces (tests/ui, MOVED.md):
//   ui-b/27-run-settings-forms    — ui_session_create_form_orchestrator (create),
//                                   the session edit form (display name)
//   ui-b/17-new-pages-and-wording — ui_sessions_table / ui_sessions_page (the list)
//   ui-b/18-full-route-coverage   — ui_route_sessions_share (the /s/{token} share
//                                   terminal, opened unauthenticated)
//   ui-b/20-deletion-confirmations — the session delete dialog
// The drawer / terminal / clip / collapse / redirect mechanics stay with the
// committed 10-d4-session-engine, 19-dd-sessions-redirect, 20-de-session-collapse
// and 43-terminals; this case is the session journey that supersedes the
// create / list / share / edit / delete / stop-start-restart checks above.

const { test } = require('./fixtures');
const { equal, includes, fail } = require('../lib/assert');
const env = require('../lib/env');

// Open a second browser context with its own session seed (token null → a
// stranger with no session). Returns { page, errors, close }.
async function openContext(page, token) {
  const browser = page.context().browser();
  const ctx = await browser.newContext();
  const errors = [];
  const p2 = await ctx.newPage();
  p2.on('console', (m) => { if (m.type() === 'error') errors.push(m.text()); });
  p2.on('pageerror', (e) => errors.push(String(e)));
  p2.on('requestfailed', (r) => errors.push('requestfailed ' + r.url()));
  if (token) {
    await ctx.addInitScript((t) => { try { localStorage.setItem('kubeadp.token', t); } catch (e) {} }, token);
  }
  return { page: p2, errors, close: () => ctx.close().catch(() => {}) };
}

test(
  'a session lives its whole day in the console: create, terminal, share, edit, stop/start/restart, delete',
  { timeout: 600000 },
  async ({ page, fixture: fx, rest, k8s, runner, sessions }) => {
    const NS = fx.namespace;
    const agent = fx.agent.name;
    // The project part (e.g. "j1" from "j1/proj-alpha"); the form's project
    // options are the projects attached to the agent.
    const projects = (fx.projects || []).map((p) => (p && p.name) || '').filter(Boolean);
    const project = projects.length > 0 ? projects[0].split('/')[0] : null;
    if (!project) fail('the fixture names no project for the session');

    // Accept the native beforeunload the dirty create/edit forms fire on a full
    // navigation. The delete / stop / restart confirms are custom DOM <dialog>s,
    // so this only affects native dialogs.
    page.on('dialog', (d) => d.accept().catch(() => {}));

    const DISPLAY = 'uitest 43 day';
    const MSG = `uitest43-msg-${process.pid}`;
    let name = null;
    let viewer = null;
    let stranger = null;
    let shareOpen = false;

    // The agent's offered models: the form's model option is a display label
    // ("Mock Model (mock/mock-model)") while the API/CR store the model id
    // ("mock-j1"), so the id drives the form and the set of ids is the
    // independent source for the readback.
    const mv = await rest.agentWorkerModels(NS, agent);
    const models = Array.isArray(mv) ? mv : (mv && mv.models) || [];
    const model = models.length > 0 ? models[0].id || models[0].name : null;
    if (!model) fail(`the agent ${agent} offers no model through the API`);
    const modelIds = models.map((m) => m.id || m.name).filter(Boolean);

    const listItem = async (n) => {
      const l = await rest.agentSessions(NS);
      return (l.sessions || []).find((s) => s.name === n) || null;
    };
    const listPhase = async (n) => (await listItem(n)) ? (await listItem(n)).phase : null;
    const listRestartCount = async (n) => {
      const it = await listItem(n);
      return it ? it.restartCount : null;
    };

    try {
      // (0) Self-proof anchor — the list shows exactly what the API lists, with
      // the same state. A broken build renders a seeded session's state wrong,
      // so this fails on the value comparison before anything else.
      await sessions.openList();
      const api0 = await rest.agentSessions(NS);
      const items0 = (api0.sessions || []).filter((s) => s.namespace === NS);
      const rows0 = (await sessions.listRows()).filter((r) => r.ns === NS);
      equal(rows0.length, items0.length, 'session list rows vs API count');
      for (const s of items0) {
        const row = rows0.find((r) => r.name === s.name);
        if (!row) fail(`session list: ${s.name} is not shown`);
        equal(row.state, s.phase, `session list state vs API phase: ${s.name}`);
      }

      // (1) Create the session with every form-exposed setting.
      const created = await sessions.createByDisplay({ displayName: DISPLAY, agent, project, model });
      name = created.name;
      if (!name) fail('the create did not land on a session (no derived name)');
      // The object name is the server's derivation of the display name + agent.
      const preview = await rest.namePreview(NS, { displayName: DISPLAY, agentName: agent });
      equal(preview.name, name, 'derived object name vs name-preview API');
      // The API knows the submitted values.
      const made = await rest.agentSession(NS, name);
      equal(made.agentName, agent, 'created session agent vs submitted');
      equal(made.displayName, DISPLAY, 'created session display name vs submitted');
      // The CR agrees.
      const cr = await k8s.sessionCR(NS, name);
      equal(cr.spec.displayName, DISPLAY, 'CR display name vs submitted');
      equal(cr.spec.agentRef.name, agent, 'CR agentRef vs submitted');
      equal((cr.spec.project || '').includes(project), true, 'CR project vs submitted');
      equal(modelIds.includes(cr.spec.model), true, `CR model is one the agent offers (got ${cr.spec.model})`);
      // The new session appears in the global list with the API's phase.
      if (!(await listItem(name))) fail('created session is missing from the API list');
      await sessions.openList();
      const rows1 = (await sessions.listRows()).filter((r) => r.ns === NS);
      const row1 = rows1.find((r) => r.name === name);
      if (!row1) fail('created session is not shown in the list');
      equal(row1.state, (await listPhase(name)), 'created session list state vs API phase');

      // (2) Wait for the session to come up so the terminal plane is live.
      await runner.waitFor(
        async () => (await listPhase(name)) === 'Running',
        { timeout: 150000, message: `session ${name} to reach Running` },
      );

      // (3) The terminal opens: the cockpit's default view is the terminal and
      // the state chip matches the API.
      await sessions.openCockpit(agent, name);
      equal(await sessions.sessionChip(name), 'Running', 'cockpit state chip vs API (Running)');
      const tabs = await sessions.bodyTabs(name);
      for (const t of ['Terminal', 'Log', 'Files', 'Config']) {
        equal(tabs.includes(t), true, `cockpit body shows the ${t} tab`);
      }
      equal(await sessions.bodyHasButton(name, 'Maximize'), true, 'the terminal view is rendered');

      // (4) A second viewer attaches: their terminal is read-only.
      viewer = await openContext(page, env.token);
      await viewer.page.goto(`${env.baseUrl}/agents/${NS}/${agent}?session=${name}`, { waitUntil: 'domcontentloaded' });
      await viewer.page.locator(`#session-body-${name}`).waitFor({ state: 'visible', timeout: 30000 });
      const vbody = (await viewer.page.locator(`#session-body-${name}`).innerText().catch(() => '')) || '';
      includes(vbody, 'Maximize', 'the second viewer terminal is rendered');
      includes(vbody, 'Read-only', 'the second viewer is read-only');

      // (5) Write access is taken over by the main viewer; the second viewer
      // stays read-only.
      equal(await sessions.terminalReadOnly(name), true, 'main viewer is read-only before takeover');
      await sessions.transferWriteAccess(name);
      await runner.waitFor(
        async () => (await sessions.terminalReadOnly(name)) === false,
        { timeout: 30000, message: 'the main viewer to acquire write access' },
      );
      const vbody2 = (await viewer.page.locator(`#session-body-${name}`).innerText().catch(() => '')) || '';
      includes(vbody2, 'Read-only', 'the second viewer stays read-only after the takeover');

      // (6) A message typed with write access lands in the log (the API log is
      // the independent source; the Log tab shows it too).
      await sessions.typeInTerminal(name, MSG);
      await runner.waitFor(
        async () => ((await rest.sessionLog(NS, name, { tail: 4000 })).log || '').includes(MSG),
        { timeout: 45000, message: 'the typed message to appear in the session log' },
      );
      equal((await rest.sessionLog(NS, name, { tail: 4000 })).log.includes(MSG), true, 'the API log contains the typed message');
      await sessions.clickTab(name, 'Log');
      includes(await sessions.logTabText(name), MSG, 'the Log tab shows the typed message');

      // (7) The files the session produced are shown, matching the API.
      await sessions.clickTab(name, 'Files');
      await page.waitForTimeout(1500);
      const filesResp = await rest.sessionFiles(NS, name, {});
      const fileList = Array.isArray(filesResp)
        ? filesResp
        : (filesResp && (filesResp.files || filesResp.entries || filesResp.items || filesResp.paths)) || [];
      if (Array.isArray(fileList) && fileList.length > 0) {
        const bodyText = await sessions.logTabText(name);
        const names = fileList.map((f) => (typeof f === 'string' ? f : (f && (f.name || f.path || f.filename)) || '').toString());
        const bases = names.map((n) => n.split('/').pop()).filter(Boolean);
        const shown = bases.filter((b) => bodyText.includes(b));
        equal(shown.length, bases.length, 'the Files tab shows every file the API lists');
      }

      // (8) Share link: create it, open it as a stranger, limit it, remove it.
      await sessions.openShareDialog(name);
      includes(await sessions.shareDialogText(), 'Share Session', 'the share dialog is open');
      await sessions.clickCreateLink();
      await runner.waitFor(
        async () => { const sh = await rest.getSessionShare(NS, name); return sh && sh.enabled === true; },
        { timeout: 30000, message: 'the share link to be active' },
      );
      const sh1 = await rest.getSessionShare(NS, name);
      equal(sh1.readOnly, true, 'the share link is read-only by default');
      equal(String(sh1.token || '').length > 0, true, 'the share link has a token');
      const url = await sessions.shareUrlValue();
      equal(String(url || '').includes('/s/'), true, 'the share url points at the /s/{token} terminal');
      shareOpen = true;
      // A stranger (no token) opens the share link: no login form, the terminal loads.
      stranger = await openContext(page, null);
      const shareUrl = sh1.url && String(sh1.url).includes('://') ? sh1.url : `${env.baseUrl}${sh1.url || url}`;
      await stranger.page.goto(shareUrl, { waitUntil: 'domcontentloaded' });
      await stranger.page.waitForTimeout(2500);
      const stext = (await stranger.page.locator('body').innerText().catch(() => '')) || '';
      includes(stext, DISPLAY, 'the stranger sees the session on the share page');
      equal(await stranger.page.locator('input[type=password]').count(), 0, 'the stranger is not met with a login form');
      // Limit it: writable + an expiry, verified through the API.
      await sessions.setShareMode('View and Input');
      await sessions.confirmAllowInput();
      await sessions.setShareExpiry('1 Hour');
      await sessions.clickSaveSettings();
      await runner.waitFor(
        async () => { const sh = await rest.getSessionShare(NS, name); return sh && sh.readOnly === false && sh.expiresAt; },
        { timeout: 30000, message: 'the share link to become writable with an expiry' },
      );
      const sh2 = await rest.getSessionShare(NS, name);
      equal(sh2.readOnly, false, 'the limited share link is writable');
      equal(!!sh2.expiresAt, true, 'the limited share link has an expiry');
      // Remove it: it is revoked.
      await sessions.clickDeleteLink();
      await runner.waitFor(
        async () => { const sh = await rest.getSessionShare(NS, name); return sh && sh.enabled === false; },
        { timeout: 30000, message: 'the share link to be revoked' },
      );
      shareOpen = false;

      // (9) Edit the display name; the API and the CR update.
      const DISPLAY2 = 'uitest 43 day v2';
      await sessions.editDisplayName(name, DISPLAY2);
      equal((await rest.agentSession(NS, name)).displayName, DISPLAY2, 'edited display name vs API');
      equal((await k8s.sessionCR(NS, name)).spec.displayName, DISPLAY2, 'edited display name vs CR');

      // (10) Stop: the session stops; the chip and the API agree.
      await sessions.openCockpit(agent, name);
      await sessions.stopSession(name);
      await runner.waitFor(
        async () => (await listPhase(name)) === 'Stopped',
        { timeout: 120000, message: `session ${name} to stop` },
      );
      equal(await sessions.sessionChip(name), 'Stopped', 'the cockpit chip says Stopped');

      // (11) Start: it runs again.
      await sessions.startSession(name);
      await runner.waitFor(
        async () => (await listPhase(name)) === 'Running',
        { timeout: 150000, message: `session ${name} to start` },
      );
      equal(await sessions.sessionChip(name), 'Running', 'the cockpit chip says Running again');

      // (12) Restart: the restart count advances.
      const before = (await listRestartCount(name)) || 0;
      await sessions.restartSession(name);
      await runner.waitFor(
        async () => ((await listRestartCount(name)) || 0) > before,
        { timeout: 150000, message: `session ${name} to restart` },
      );

      // (13) Delete: gone from the API and the list.
      await sessions.deleteFromCockpit(name);
      let code = null;
      try {
        await rest.agentSession(NS, name);
      } catch (e) {
        const mm = /-> (\d{3})/.exec(String(e.message));
        code = mm ? mm[1] : null;
      }
      equal(code, '404', 'the deleted session is gone from the API');
      equal((await listItem(name)) === null, true, 'the deleted session is gone from the API list');
    } finally {
      // The logged-in second viewer must have been clean (console + requests).
      if (viewer) {
        if (viewer.errors.length > 0) fail(`second viewer had console/network errors: ${viewer.errors.join(' | ').slice(0, 300)}`);
        await viewer.close();
      }
      if (stranger) await stranger.close();
      if (name) {
        if (shareOpen) await rest.deleteSessionShare(NS, name).catch(() => {});
        await rest.deleteAgentSession(NS, name).catch(() => {});
      }
    }
  },
);
