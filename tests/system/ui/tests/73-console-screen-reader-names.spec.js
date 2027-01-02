// Copyright Contributors to the kubeadp project
//
// "page of the console: every page has names for a screen reader".
// One loop over device (desktop / mobile) x theme (light / dark): the four
// Playwright projects each run this case. The pages come from the walk's route
// catalog (tests/system/ui/walk/pages.js) -- the list pages and the detail
// pages, the detail routes filled with a real object of the kind. For every
// page it reads the BROWSER's accessibility tree (locator.ariaSnapshot()) and
// proves that every interactive element -- a button, a link, a field, a
// checkbox -- carries a name a screen reader can announce. A name that is only
// a placeholder is not a name; a control with no name is an accessibility
// defect and fails the case with the page and the control named.

const { test, expect } = require('./fixtures');
const env = require('../lib/env');
const CATALOG = require('../walk/pages').buildPages();

// The roles a screen reader must be able to announce on their own.
const INTERACTIVE = new Set([
  'button', 'link', 'checkbox', 'radio', 'textbox', 'searchbox', 'combobox',
  'listbox', 'option', 'slider', 'spinbutton', 'switch', 'menuitem',
  'menuitemcheckbox', 'menuitemradio', 'tab',
]);

// The nodes of the ariaSnapshot() tree as { role, name } (a node with no
// quoted name is one the tree did not name).
function nodes(snapshot) {
  const out = [];
  for (const raw of String(snapshot).split('\n')) {
    const line = raw.trim();
    if (!line.startsWith('-')) continue;
    const m = line.slice(1).trim().match(/^([a-zA-Z]+)(?:\s+"((?:[^"\\]|\\.)*)")?/);
    if (!m) continue;
    out.push({ role: m[1], name: m[2] === undefined ? '' : m[2] });
  }
  return out;
}

// A field whose only name is its placeholder has no name: the tree does not
// count a placeholder as one, so check the field names itself.
async function fieldsNamedOnlyByPlaceholder(page) {
  const unnamed = [];
  const boxes = page.locator('input[type="text"], input:not([type]), input[type="search"], textarea');
  const n = await boxes.count();
  for (let i = 0; i < n; i++) {
    const box = boxes.nth(i);
    if (!(await box.isVisible())) continue;
    const labelled =
      (await box.getAttribute('aria-label')) ||
      (await box.getAttribute('aria-labelledby'));
    const wrapping = await box.locator('xpath=ancestor::label[1]').count();
    if (!labelled && !wrapping) {
      unnamed.push((await box.getAttribute('name')) || (await box.getAttribute('placeholder')) || ('field ' + i));
    }
  }
  return unnamed;
}

// The concrete address of a route: list routes are used as-is; a detail route
// is a /<base>/:ns/:name pattern filled with the first real object of the kind.
async function addressFor(route, facts, rest) {
  if (route.indexOf(':ns') < 0) return route;
  const [status, body] = await rest.get_json(
    '/api/v1/namespaces/' + env.ns + '/' + facts.resourcePlural);
  if (!status || status < 200 || status >= 300) return null;
  const items = (body && (body.items || body[facts.resourcePlural] || body)) || [];
  const first = (Array.isArray(items) ? items : []).find(
    (o) => o && o.metadata && o.metadata.name);
  if (!first) return null;
  return route.replace(':ns', env.ns).replace(':name', first.metadata.name);
}

test.describe('page of the console: names for a screen reader', () => {
  test('every page has names for a screen reader', async ({ page, runner, rest }) => {
    if (env.selfProof) {
      test.skip(true, 'needs the product');
      return;
    }
    const missing = [];
    for (const [route, facts] of Object.entries(CATALOG)) {
      const address = await addressFor(route, facts, rest);
      if (!address) continue; // the kind has no object, so the page has nothing to show
      await runner.goto(address);
      for (const { role, name } of nodes(await page.locator('body').ariaSnapshot())) {
        if (INTERACTIVE.has(role) && !String(name).trim()) {
          missing.push(route + ': an interactive ' + role + ' has no name');
        }
      }
      for (const field of await fieldsNamedOnlyByPlaceholder(page)) {
        missing.push(route + ': the field "' + field + '" is named only by its placeholder');
      }
    }
    expect(missing, 'names missing for a screen reader: ' + missing.join('; '))
      .toEqual([]);
  });
});
