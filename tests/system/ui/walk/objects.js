'use strict';

// objects.js — the A3b object lifecycle of the Step B walk.
//
// The walk does NOT rely on named fixtures for the objects it enacts (details,
// filters, row deletes, refused mutations). Before the first page it creates
// ONE set of run-created objects of its own, prefixed with a run id:
//   - it loads the golden per-kind objects from export_objects.py (the A1
//     exporter) and substitutes its `{run}` placeholder with the run prefix;
//   - it creates each through the SAME REST client the walk uses (lib/rest),
//     so the create/list/delete round-trips are real and roles/refusals apply;
//   - it polls each list until the created name is present (eventual list
//     consistency), and builds `objects = { kind: { ns, name } }` that fill()
//     uses to turn effect-table PATTERNS/placeholders into concrete addresses;
//   - in `finally` it deletes them in reverse creation order, polls until each
//     is gone, and (c) lists every kind again, failing the walk when a name
//     carrying the run prefix is left behind.
//
// The effect table and the generator therefore contain NO object names: every
// place a concrete object would appear carries the {ns} / {name} / {prefix}
// placeholders that walk.js's _fill() substitutes against `objects`.

const { execFileSync } = require('child_process');
const path = require('path');

// The exporter emits one object per supported kind, named `{run}-<kind>`.
// Drain it in dependency order (a job references its agent + project, a
// session its agent + project, a cronjob its job, an agent on the cluster
// depends on its team/projects) so create succeeds on a real cluster.
function createOrder() {
  return ['project', 'team', 'a2apolicy', 'role', 'agenttemplate', 'agent', 'agentsession', 'job', 'cronjob'];
}

// Run prefix: env WALK_PREFIX, else a time+random default (unique per run).
function runPrefix(explicit) {
  if (explicit) return explicit;
  if (process.env.WALK_PREFIX) return process.env.WALK_PREFIX;
  return `w${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`;
}

// Load the golden objects from export_objects.py and substitute `{run}` (and
// NS) with the run prefix + ns. Returns { kind: { path, body } }.
function loadBodies({ prefix, ns }) {
  const sysDir = path.resolve(__dirname, '..', '..'); // tests/system (walk is ui/walk)
  const out = execFileSync('python3', ['model/export_objects.py'], {
    cwd: sysDir,
    env: { ...process.env, PYTHONPATH: `${sysDir}:${sysDir}/runner` },
    encoding: 'utf8',
  });
  const raw = JSON.parse(out);
  const filled = {};
  for (const [kind, { path: p, body }] of Object.entries(raw)) {
    const text = JSON.stringify({ path: p, body })
      .split('{run}').join(prefix)
      .split('{ns}').join(ns);
    filled[kind] = JSON.parse(text);
  }
  return filled;
}

// The resource plural that a kind's LIST response is keyed by.
function pluralOf(kind) {
  if (kind === 'agentsession') return 'agentsessions';
  if (kind === 'a2apolicy') return 'a2apolicies';
  if (kind === 'agenttemplate') return 'agenttemplates';
  return kind === 'project' ? 'projects' : kind === 'team' ? 'teams' : kind === 'role' ? 'roles' : `${kind}s`;
}

// The list of item names currently returned for a kind (robust to both the
// classes list shape and the namespaced CRUD list shape the server uses).
function listNames(rest, kind, ns) {
  const data = rest.list(kind, ns);
  // list() returns a resolved body object (name-keyed plural array), or the
  // object may itself be the {plural: [...], total} envelope.
  if (!data) return [];
  const plural = pluralOf(kind);
  const arr = Array.isArray(data) ? data : Array.isArray(data[plural]) ? data[plural] : Array.isArray(data.items) ? data.items : null;
  if (!arr) return [];
  return arr.map((it) => (it && it.name) || '').filter(Boolean);
}

// Create one object per kind and build objects = { kind: { ns, name } }.
// Polls each list until the created name is present. Throws if a create or a
// list wait fails; nothing is removed here (removeRunObjects owns cleanup).
async function createRunObjects(rest, { ns, prefix }) {
  const bodies = loadBodies({ prefix, ns });
  const order = createOrder();
  const objects = {};
  const created = [];
  for (const kind of order) {
    const src = bodies[kind];
    if (!src) continue;
    const body = src.body;
    const name = (body && (body.name || (body.spec && body.spec.name))) || `${prefix}-${kind}`;
    await rest.create(kind, ns, body);
    objects[kind] = { ns, name };
    created.push(kind);
  }
  // Wait until every created name is listed (eventual list consistency).
  for (const kind of created) {
    await waitUntil(
      () => listNames(rest, kind, ns).includes(objects[kind].name),
      `created ${kind} ${objects[kind].name} never appeared in its list`
    );
  }
  return { objects, created };
}

// Delete the created objects in REVERSE creation order and poll until each is
// gone. The walk calls this from a `finally`.
async function removeRunObjects(rest, { objects, created, ns }) {
  const order = [...(created || Object.keys(objects))].reverse();
  for (const kind of order) {
    const o = objects[kind];
    if (!o) continue;
    await rest.remove(kind, ns, o.name).catch(() => {});
    await waitUntil(
      () => !listNames(rest, kind, ns).includes(o.name),
      `removed ${kind} ${o.name} never disappeared from its list`
    );
  }
}

// (c) End-of-run check that nothing with the run prefix remains. Lists EVERY
// created kind and fails when a name carrying the prefix is still present (a
// delete that was refused leaves its object -> the run fails here).
async function assertNoPrefixLeftovers(rest, { created, ns, prefix }) {
  const leaked = [];
  for (const kind of created) {
    for (const name of listNames(rest, kind, ns)) {
      if (name.startsWith(prefix)) leaked.push(`${kind}/${name}`);
    }
  }
  if (leaked.length) throw new Error(`A3c leftover check failed: objects with run prefix '${prefix}' remain: ${leaked.join(', ')}`);
}

async function waitUntil(fn, timeoutMsg, { intervalMs = 250, limitMs = 8000 } = {}) {
  const start = Date.now();
  for (;;) {
    let ok = false;
    try { ok = await fn(); } catch { ok = false; }
    if (ok) return;
    if (Date.now() - start > limitMs) throw new Error(timeoutMsg);
    await new Promise((r) => setTimeout(r, intervalMs));
  }
}

module.exports = {
  runPrefix,
  loadBodies,
  createRunObjects,
  removeRunObjects,
  assertNoPrefixLeftovers,
  createOrder,
  listNames,
};
