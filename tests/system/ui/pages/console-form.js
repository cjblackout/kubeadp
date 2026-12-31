'use strict';

// Shared console form primitives for the console cases (specs 30-34).
//
// The create/edit forms of Agents, Projects, Teams and Templates all share the
// same shell (a FormShell with collapsible <section>s, a sticky action bar,
// label-addressed controls and ItemEditorTable/ListEditor row editors), so the
// low-level "how do I fill this control" logic lives here and the per-resource
// page objects (agents.page.js, projects.page.js, ...) build on it.
//
// Selectors are by role and visible name / label, with the real console's
// stable ids as a fallback, so the same page object drives the real console
// and the stub (which mirrors the console DOM).

const { fail } = require('../lib/assert');

// Fill a text/number/textarea control by id or by its visible label.
async function fillControl(page, id, value, label) {
  let loc = null;
  if (id) {
    loc = page.locator('#' + id).first();
    if (await loc.count().catch(() => 0)) {
      // fall through only if it is a real form control
      const tag = (await loc.evaluate((e) => e.tagName).catch(() => '')) || '';
      if (tag && tag !== 'LABEL') return loc.fill(value);
    }
  }
  if (label) {
    loc = page.getByLabel(label, { exact: false }).first();
    if (await loc.count().catch(() => 0)) return loc.fill(value);
  }
  fail('fillControl: no control found for id=' + id + ' label=' + label);
}

// Toggle a checkbox by id or label to a target state.
async function checkControl(page, id, checked, label) {
  let loc = null;
  if (id) {
    loc = page.locator('#' + id).first();
    if (await loc.count().catch(() => 0)) loc = loc;
    else loc = null;
  }
  if (!loc && label) loc = page.getByLabel(label, { exact: false }).first();
  if (!loc || !(await loc.count().catch(() => 0))) {
    fail('checkControl: no checkbox for id=' + id + ' label=' + label);
  }
  const cur = await loc.isChecked().catch(() => false);
  if (cur !== checked) {
    const cls = (await loc.evaluate((e) => String(e.className || '')).catch(() => '')) || '';
    // The console renders checkbox inputs sr-only; the visible label is the
    // real click target.
    if (cls.indexOf('sr-only') >= 0 && id) {
      await page.locator('label[for="' + id + '"]').first().click();
    } else {
      await loc.click();
    }
  }
}

// Choose an option in a picker field. The console renders pickers two ways:
// a native <select> (choose by option label) or a button that opens a
// dropdown/portal of options (click the field, click the option text).
async function chooseOption(page, id, optionText, label) {
  let el = null;
  if (id) {
    el = page.locator('#' + id).first();
    if (!(await el.count().catch(() => 0))) el = null;
  }
  if (!el && label) el = page.getByLabel(label, { exact: false }).first();
  if (!el || !(await el.count().catch(() => 0))) {
    fail('chooseOption: no picker for id=' + id + ' label=' + label);
  }
  const tag = (await el.evaluate((e) => e.tagName).catch(() => '')) || '';
  if (tag === 'SELECT') {
    await el.selectOption({ label: optionText });
    return;
  }
  // Button-style picker: open, then click the option by its visible text.
  await el.click();
  const opt = page.getByRole('option', { name: optionText }).first();
  if (await opt.count().catch(() => 0)) {
    await opt.click();
    return;
  }
  // Fallback: a portal/dropdown of buttons or role=option elements.
  const portalOpt = page
    .locator('[data-portal="true"] button, [role="listbox"] [role="option"], [role="listbox"] button')
    .filter({ hasText: optionText })
    .first();
  if (await portalOpt.count().catch(() => 0)) {
    await portalOpt.click();
    return;
  }
  fail('chooseOption: option "' + optionText + '" not found for id=' + id);
}

// Find an open ItemEditorTable draft region by its aria-label ('New <Title>').
async function findDraft(page, title) {
  const regions = page.locator('[role="region"][data-open-draft]');
  const n = await regions.count().catch(() => 0);
  for (let i = 0; i < n; i++) {
    const lbl = (await regions.nth(i).getAttribute('aria-label').catch(() => '')) || '';
    if (lbl === 'New ' + title) return regions.nth(i);
  }
  return null;
}

// Add one row to an ItemEditorTable row editor and fill the draft by visible
// label. An empty editor shows its (empty) draft as soon as the section is
// expanded — no add button then; once it is cancelled the empty marker with
// the '+ Add <Item>' button appears. Both states are handled: an already-open
// matching draft is used, otherwise the add button opens it.
// labels is an ordered list of { label, value } or { label, choose: text }.
async function addRow(page, addLabel, confirmText, labels) {
  const title = confirmText.replace(/^Add /, '');
  let scope = await findDraft(page, title);
  if (!scope) {
    const add = page.getByRole('button', { name: addLabel }).first();
    if (!(await add.count().catch(() => 0))) {
      fail('addRow: no "' + addLabel + '" button');
    }
    await add.click();
    await page
      .waitForFunction(
        (t) =>
          Array.from(document.querySelectorAll('[role="region"][data-open-draft]')).some(
            (r) => r.getAttribute('aria-label') === 'New ' + t,
          ),
        title,
        { timeout: 5000 },
      )
      .catch(() => {});
    scope = (await findDraft(page, title)) || page;
  }
  for (const f of labels) {
    if (f.choose !== undefined) {
      await chooseOptionIn(scope, f.label, f.choose);
    } else if (f.ref !== undefined) {
      await fillReference(scope, f.label, f.ref);
    } else {
      await fillIn(scope, f.label, f.value);
    }
  }
  const confirm = scope.getByRole('button', { name: confirmText }).first();
  if (!(await confirm.count().catch(() => 0))) {
    fail('addRow: no "' + confirmText + '" button in the draft');
  }
  await confirm.click();
}

// fill/choose scoped to a container (the draft region).
async function fillIn(scope, label, value) {
  const loc = scope.getByLabel(label, { exact: false }).first();
  if (!(await loc.count().catch(() => 0))) fail('fillIn: no control labeled "' + label + '"');
  await loc.fill(value);
}

// Fill a reference field (a ConfigMap/Secret picker). The real console renders
// a ReferencePicker (button + portal options, with an 'Other' option that
// enables a custom text input labelled 'Custom <Kind>'); the stub mirrors the
// picker with a plain input. Both are handled: a plain input is filled
// directly, a button is opened and the named option (or 'Other' + custom
// input) is used.
async function fillReference(scope, label, value) {
  const loc = scope.getByLabel(label, { exact: false }).first();
  if (!(await loc.count().catch(() => 0))) fail('fillReference: no control labeled "' + label + '"');
  const tag = (await loc.evaluate((e) => e.tagName).catch(() => '')) || '';
  if (tag !== 'BUTTON') {
    await loc.fill(value);
    return;
  }
  await loc.click();
  // Portals render at the document root; search page-level.
  const portal = scope.page().locator('[data-portal="true"]').first();
  await portal.waitFor({ state: 'visible', timeout: 5000 }).catch(() => {});
  const opt = portal
    .locator('button, [role="option"]')
    .filter({ hasText: value })
    .first();
  if (await opt.count().catch(() => 0)) {
    await opt.click();
    return;
  }
  // 'Other' enables a plain custom input.
  const other = portal
    .locator('button, [role="option"]')
    .filter({ hasText: /^Other/ })
    .first();
  if (await other.count().catch(() => 0)) {
    await other.click();
  }
  const custom = scope.page().locator('input[aria-label^="Custom"]').first();
  if (!(await custom.count().catch(() => 0))) {
    fail('fillReference: no option or custom input for "' + value + '" in "' + label + '"');
  }
  await custom.fill(value);
}

async function chooseOptionIn(scope, label, optionText) {
  const el = scope.getByLabel(label, { exact: false }).first();
  if (!(await el.count().catch(() => 0))) fail('chooseOptionIn: no control labeled "' + label + '"');
  const tag = (await el.evaluate((e) => e.tagName).catch(() => '')) || '';
  if (tag === 'SELECT') {
    await el.selectOption({ label: optionText });
    return;
  }
  await el.click();
  // Portal dropdowns render at the document root, outside the draft region,
  // so the option is searched on the page, not in the scope.
  const page = el.page();
  const opt = page_globalOption(page, optionText);
  if (!(await opt.count().catch(() => 0))) {
    fail('chooseOptionIn: option "' + optionText + '" not found for label "' + label + '"');
  }
  await opt.click();
}

// Option locator for a portal/listbox dropdown rendered at the page level.
function page_globalOption(page, optionText) {
  return page
    .locator('[role="option"], [data-portal="true"] button, [role="listbox"] button')
    .filter({ hasText: optionText })
    .first();
}

// Read the validation error (if any) that the form has rendered near a field.
// FormField renders errors in a small <p> below the control.
async function fieldError(page, label) {
  const wrap = page
    .locator('label', { hasText: label })
    .first()
    .locator('xpath=following-sibling::p[1]')
    .first();
  if (await wrap.count().catch(() => 0)) {
    return (await wrap.innerText().catch(() => '')).trim();
  }
  return '';
}

// Submit the form by its sticky action-bar button (Create / Save Changes).
async function submitForm(page, submitLabel) {
  const btn = page.getByRole('button', { name: submitLabel }).last();
  if (!(await btn.count().catch(() => 0))) fail('submitForm: no "' + submitLabel + '" button');
  await btn.click();
}

// Click the 'Expand All' control of a FormShell and wait for all sections open.
async function expandAll(page) {
  const btn = page.getByRole('button', { name: /^Expand All$/ }).first();
  if (await btn.isVisible().catch(() => false)) {
    await btn.click();
    await page
      .waitForFunction(
        () => {
          const btns = Array.from(document.querySelectorAll('form section > button[aria-expanded]'));
          return btns.length === 0 || btns.every((b) => b.getAttribute('aria-expanded') === 'true');
        },
        { timeout: 8000 },
      )
      .catch(() => {});
  }
}

// Add a value to a ListEditor field (sandbox grants, env vars): type in the
// labelled input and commit with Enter, then read back the committed chip.
async function addListValue(page, id, value, label) {
  let loc = id ? page.locator('#' + id).first() : null;
  if (!loc || !(await loc.count().catch(() => 0))) {
    loc = label ? page.getByLabel(label, { exact: false }).first() : null;
  }
  if (!loc || !(await loc.count().catch(() => 0))) {
    fail('addListValue: no input for id=' + id + ' label=' + label);
  }
  await loc.fill(value);
  await loc.press('Enter');
}

// The committed values of a ListEditor field, read from its chip row.
async function listValues(page, id, label) {
  let wrap = id ? page.locator('#' + id).first().locator('xpath=ancestor::div[1]').first() : null;
  if (!wrap || !(await wrap.count().catch(() => 0))) {
    wrap = label
      ? page.locator('label', { hasText: label }).first().locator('xpath=following-sibling::*[1]').first()
      : null;
  }
  if (!wrap || !(await wrap.count().catch(() => 0))) return [];
  return wrap.locator('span span').allInnerTexts().catch(() => []);
}

module.exports = {
  fillControl,
  checkControl,
  chooseOption,
  fillReference,
  addRow,
  fieldError,
  submitForm,
  expandAll,
  addListValue,
  listValues,
};
