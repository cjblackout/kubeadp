// Copyright Contributors to the kubeadp project
//
// "page of the console: every page has names for a screen reader".
// One loop over device (desktop / mobile) x theme (light / dark): the four
// Playwright projects each run this case. For every console page it proves,
// from the rendered DOM (not a status), that the page carries a main heading
// and that every visible interactive control is named for a screen reader --
// an aria-label, a title, a placeholder, its own text, or an associated
// <label>. A control that is not named is an accessibility defect and fails
// the case with the page and the control named.

const { test, expect } = require('./fixtures');
const env = require('../lib/env');
const P = require('../lib/pagebase');

const PAGES = [
  [P.dashboard, 'dashboard'],
  [P.jobs, 'jobs'],
  [P.agents, 'agents'],
  [P.projects, 'projects'],
  [P.teams, 'teams'],
  [P.templates, 'templates'],
  [P.cronJobs, 'cron jobs'],
  [P.sessions, 'sessions'],
];

// Every element a screen reader must be able to name on its own.
const CONTROLS =
  'button:visible, a[href]:visible, input:visible, textarea:visible, ' +
  'select:visible, [role="button"]:visible';

async function accessibleName(page, control) {
  const direct =
    (await control.getAttribute('aria-label')) ||
    (await control.getAttribute('title')) ||
    (await control.getAttribute('placeholder')) ||
    (await control.textContent()) ||
    '';
  if (direct.trim()) return direct.trim();
  const id = await control.getAttribute('id');
  if (id) {
    const label = page.locator('label[for="' + id + '"]').first();
    if (await label.count()) {
      const text = (await label.textContent()) || '';
      if (text.trim()) return text.trim();
    }
  }
  return '';
}

test.describe('page of the console: names for a screen reader', () => {
  test('every page has names for a screen reader', async ({ page, runner }) => {
    if (env.selfProof) {
      test.skip(true, 'needs the product');
      return;
    }
    const missing = [];
    for (const [path, label] of PAGES) {
      await runner.goto(path);
      const heading = page.locator('h1, h2, h3, [role="heading"]').first();
      if (!(await heading.count())) {
        missing.push(label + ': the page has no main heading');
      } else if (!((await heading.textContent()) || '').trim()) {
        missing.push(label + ': the main heading has no name');
      }
      const controls = page.locator(CONTROLS);
      const n = await controls.count();
      for (let i = 0; i < n; i++) {
        if (!(await accessibleName(page, controls.nth(i)))) {
          missing.push(label + ': control #' + i + ' has no accessible name');
        }
      }
    }
    expect(missing, 'names missing for a screen reader: ' + missing.join('; '))
      .toEqual([]);
  });
});
