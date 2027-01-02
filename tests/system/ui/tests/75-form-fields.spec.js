'use strict';

// Single data-driven console form sweep across all 10 form kinds.
//
// Generated purely in loops from manifests/form-fields.json (built from
// tests/coverage/surfaces.py + tests/system/model/rows/live_values.py).
// - One independent test per (kind, section, branch) for parallel browser pods.
// - Generic setField(page, kind, path, value) discovers every control from the
//   field path itself (ui/src/forms/specFields.tsx conventions); only genuine
//   console deviations live in CONTROL_OVERRIDES in lib/form-sweep.js.
// - Reads the saved object directly from the Kubernetes API server via the
//   `k8s` fixture (never the console's own REST view).
// - Collects every missing-control / mismatch failure across all paths in the
//   section/branch and reports them all together at the end.

const { test } = require('./fixtures.js');
const { equal, fail } = require('../lib/assert');
const { env } = require('../lib/env');
const {
  loadFormFields,
  setField,
  readApiObject,
  compareObjectPaths,
  assertNoUnexpectedChanges,
} = require('../lib/form-sweep');

const NS = env.ns;
const DATA = loadFormFields();

function uniqueName(kind, section, branch) {
  const slug = `${kind}-${section}-${branch}`
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/-+/g, '-')
    .slice(0, 36);
  return `uitest-${slug}-${Date.now().toString(36)}`.slice(0, 58).replace(/-+$/, '');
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

async function submitPrimary(page) {
  const btn = page.locator('form button[type="submit"]').first();
  if ((await btn.count().catch(() => 0)) > 0 && await btn.isVisible().catch(() => false)) {
    await btn.click();
    return true;
  }
  const fallback = page.getByRole('button', { name: /^(Create|Save Changes|Save)$/i }).first();
  if ((await fallback.count().catch(() => 0)) > 0 && await fallback.isVisible().catch(() => false)) {
    await fallback.click();
    return true;
  }
  return false;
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
        await scopeNs(runner);

        try {
          // Capture pre-edit snapshot for cluster-scoped KubeadpConfig.
          const beforeObj = !created ? await waitForApiObject(k8s, kind, NS, name, p, 3) : null;

          // 1. Open the kind's create/settings route as a user.
          const createRoute = routeFor(entry.create, name);
          await runner.goto(createRoute);
          await p.locator('main').waitFor({ state: 'visible', timeout: 15000 });

          // Set metadata name when creating a namespaced resource.
          if (created) {
            const nameInput = p.locator('#name').first();
            if ((await nameInput.count().catch(() => 0)) > 0 && await nameInput.isVisible().catch(() => false)) {
              await nameInput.fill(name);
            }
          }

          // 2. Drive every leaf path in this (section, branch) via generic setField.
          for (const fieldPath of branch.paths) {
            const fmeta = entry.fields[fieldPath] || {};
            const good = fmeta.good || [];
            const val = good.length > 0 ? good[0] : undefined;
            const res = await setField(p, kind, fieldPath, val);
            if (!res.ok) {
              failures.push(res.error);
              continue;
            }
            expected[fieldPath] = val;
            controls[fieldPath] = res.id;
          }

          // 3. Submit and read the saved object directly from the API server (k8s fixture).
          const submitted = await submitPrimary(p);
          if (!submitted) {
            failures.push(`${kind}: no submit button found on ${createRoute}`);
          } else {
            const actualObj = await waitForApiObject(k8s, kind, NS, name, p, 15);
            if (!actualObj) {
              failures.push(`${kind}.${name}: object not found via k8s after save`);
            } else {
              // Compare every field that was set against the real API server object.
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
            try {
              k8s.deleteResource(kind, NS, name);
            } catch (_e) {
              // Best-effort cleanup after failed create.
            }
          }
        }
      });
    }
  }
}

// Sanity check helper export so static checks see an explicit failure path.
if (Object.keys(DATA.kinds).length !== 10) {
  fail('expected 10 form kinds in form-fields.json');
}
