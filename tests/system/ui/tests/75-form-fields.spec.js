'use strict';

// Single data-driven console form sweep across all 10 form kinds.
//
// Generated purely in loops from manifests/form-fields.json (built from
// tests/coverage/surfaces.py + tests/system/model/rows/live_values.py).
// - One independent test per (kind, section, branch) for parallel browser pods.
// - Pre-creates prerequisite objects (Project, Team) when a kind needs them.
// - Clicks "Expand All" once and fills required fields (Name, etc.) by role
//   and label first, reporting any visible validation errors immediately.
// - Takes ONE DOM snapshot of all rendered controls (snapshotFormControls) so
//   missing-control checks are instantaneous (< 10 ms) instead of timing out
//   per field.
// - Reads the saved object directly from the Kubernetes API server via the
//   `k8s` fixture (never the console's own REST view).

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');
const { env } = require('../lib/env');
const { consoleRest } = require('../pages/console-rest');
const {
  loadFormFields,
  expandAllSections,
  snapshotFormControls,
  readValidationMessages,
  setRequiredName,
  findSubmitButton,
  setField,
  readApiObject,
  compareObjectPaths,
  assertNoUnexpectedChanges,
} = require('../lib/form-sweep');

const NS = env.ns;
const DATA = loadFormFields();
const NEEDS_REFS = new Set(['Agent', 'AgentTemplate', 'CronJob', 'Job', 'AgentSession']);

function uniqueName(kind, section, branch) {
  const slug = `${kind}-${section}-${branch}`
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/-+/g, '-')
    .slice(0, 32);
  return `uitest-${slug}-${Date.now().toString(36)}`.slice(0, 56).replace(/-+$/, '');
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

function routeFor(template, name) {
  return String(template || '')
    .replace(/\{ns\}/g, NS)
    .replace(/\{name\}/g, name);
}

async function waitForApiObject(k8s, kind, ns, name, page, tries) {
  const max = tries || 15;
  for (let i = 0; i < max; i++) {
    try {
      const obj = await readApiObject(k8s, kind, ns, name);
      if (obj) return obj;
    } catch (_e) {
      // Wait for API persistence before reporting failure.
    }
    await page.waitForTimeout(1000);
  }
  return null;
}

async function ensurePrereqs(kind, baseName) {
  if (!NEEDS_REFS.has(kind)) return { project: null, team: null };
  const project = `${baseName}-p`;
  const team = `${baseName}-t`;
  await consoleRest.post('/namespaces/' + NS + '/projects', {
    name: project, displayName: project,
  }).catch(() => {});
  await consoleRest.post('/namespaces/' + NS + '/teams', {
    name: team, displayName: team,
  }).catch(() => {});
  return { project, team };
}

async function cleanupPrereqs(k8s, refs) {
  if (refs.team) {
    try { k8s.deleteResource('Team', NS, refs.team); } catch (_e) { /* best effort */ }
  }
  if (refs.project) {
    try { k8s.deleteResource('Project', NS, refs.project); } catch (_e) { /* best effort */ }
  }
}

// Generate one independent test per (kind, section, branch).
for (const kind of Object.keys(DATA.kinds)) {
  const entry = DATA.kinds[kind];
  const sections = Object.keys(entry.sections || {});
  for (const section of sections) {
    const sec = entry.sections[section];
    for (const branch of sec.branches || []) {
      const title = `${kind} / ${section} / ${branch.name}`;
      test(title, async ({ runner, k8s }) => {
        const p = runner.page;
        const name = entry.namespaced ? uniqueName(kind, section, branch.name) : 'cluster';
        const failures = [];
        const expected = {};
        const controls = {};
        const created = entry.namespaced;
        let refs = { project: null, team: null };
        await scopeNs(runner);

        try {
          if (created) refs = await ensurePrereqs(kind, name);

          // Capture pre-edit snapshot for cluster-scoped KubeadpConfig.
          const beforeObj = !created ? await waitForApiObject(k8s, kind, NS, name, p, 3) : null;

          // 1. Open the kind's create/settings route and expand every section once.
          const createRoute = routeFor(entry.create, name);
          await runner.goto(createRoute);
          await p.locator('main').waitFor({ state: 'visible', timeout: 15000 });
          await expandAllSections(p);

          // Set required metadata Name by role/label (throws immediately if missing).
          if (created && kind !== 'A2APolicy') {
            await setRequiredName(p, name);
          }

          // 2. Capture ONE DOM snapshot of all rendered controls for instant lookup.
          const snapshot = await snapshotFormControls(p);

          // Drive every leaf path in this (section, branch) via generic setField.
          for (const fieldPath of branch.paths) {
            const fmeta = entry.fields[fieldPath] || {};
            const good = fmeta.good || [];
            const val = good.length > 0 ? good[0] : undefined;
            const res = await setField(p, kind, fieldPath, val, snapshot);
            if (!res.ok) {
              failures.push(res.error);
              continue;
            }
            expected[fieldPath] = val;
            controls[fieldPath] = res.id;
          }

          // 3. Submit and inspect validation messages immediately if refused.
          const submitBtn = await findSubmitButton(p);
          if (!submitBtn) {
            const errs = await readValidationMessages(p);
            const heading = (await p.locator('main h1, main h2').first().innerText().catch(() => '')).trim();
            failures.push(`${kind}: no submit button found on ${createRoute} (heading=${JSON.stringify(heading)}, validation=${errs.join(' | ') || 'none'})`);
          } else {
            await submitBtn.click();
            await p.waitForTimeout(500);
            const actualObj = await waitForApiObject(k8s, kind, NS, name, p, 12);
            if (!actualObj) {
              const errs = await readValidationMessages(p);
              failures.push(`${kind}.${name}: object not found via k8s after save (validation=${errs.join(' | ') || 'none'})`);
            } else {
              for (const fieldPath of Object.keys(expected)) {
                try {
                  compareObjectPaths(
                    runner,
                    kind,
                    { [fieldPath]: expected[fieldPath] },
                    actualObj,
                    { route: createRoute, state: 'create', controls },
                  );
                } catch (err) {
                  failures.push(String((err && err.message) || err));
                }
              }
              if (beforeObj) {
                try {
                  assertNoUnexpectedChanges(kind, beforeObj, actualObj, Object.keys(expected));
                } catch (err) {
                  failures.push(String((err && err.message) || err));
                }
              }
            }
          }

          // Report ALL collected failures for this (kind, section, branch) together.
          equal(failures.length, 0, `${title} failures:\n- ${failures.join('\n- ')}`);
        } finally {
          if (created) {
            try { k8s.deleteResource(kind, NS, name); } catch (_e) { /* best effort */ }
          }
          await cleanupPrereqs(k8s, refs);
        }
      });
    }
  }
}

if (Object.keys(DATA.kinds).length !== 10) {
  fail('expected 10 form kinds in form-fields.json');
}
