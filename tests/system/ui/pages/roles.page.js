'use strict';

// Page object for the Roles pages: list (resource table), create/edit form
// (RoleForm with the rules editor) and detail. Selectors are role + visible
// name. The resource table renders a <table> on desktop and a <ul> on phone
// widths, so row readers handle both.

const { fail } = require('../lib/assert');
const { fillControl, checkControl, addListValue, submitForm } = require('./console-form');

class RolesPage {
  constructor(runner, page, ns) {
    this.r = runner;
    this.page = page;
    this.ns = ns;
  }

  // --- list ------------------------------------------------------------------

  openList() {
    this.r.goto('/roles');
    return this.page
      .getByRole('heading', { name: /^Roles$/ })
      .first()
      .waitFor({ state: 'visible', timeout: 15000 });
  }

  // Raw rows: desktop -> array of cell texts per row; mobile -> innerText per
  // row. null when the table is not rendered at all.
  rows() {
    return this.page.evaluate(() => {
      const table = document.querySelector('main table[aria-label="Roles and Cluster Roles"]');
      if (table) {
        return Array.from(table.querySelectorAll('tbody tr')).map((tr) =>
          Array.from(tr.querySelectorAll('td')).map((td) => td.innerText.trim()),
        );
      }
      const ul = document.querySelector('main ul[aria-label="Roles and Cluster Roles"]');
      if (ul) {
        return Array.from(ul.querySelectorAll(':scope > li')).map((li) => li.innerText.trim());
      }
      return null;
    });
  }

  // Normalized rows: { name, scope, rules, available, usedBy } (scope/usedBy
  // may be null on phone widths where those columns are not rendered).
  async normRows() {
    const raw = await this.rows();
    if (!raw) return null;
    if (Array.isArray(raw[0])) {
      return raw.map((cells) => ({
        name: cells[0],
        scope: cells[1] || null,
        rules: cells[2] !== undefined ? cells[2] : null,
        available: cells[3] || null,
        usedBy: cells[4] || null,
      }));
    }
    return raw.map((text) => {
      const lines = text.split('\n').map((s) => s.trim()).filter(Boolean);
      const first = (lines[0] || '').replace(/\bSystem\b/g, '').trim();
      const tok = first.split(/\s+/);
      return {
        name: tok[0] || '',
        scope: tok.length > 1 && tok[1] !== first ? tok[1] : null,
        rules: (text.match(/Rules:\s*(\d+)/) || [])[1] || null,
        available: (text.match(/Available:\s*([^\s]+)/) || [])[1] || null,
        usedBy: null,
      };
    });
  }

  rowFor(name) {
    const rows = this.normRows();
    return (rows || []).find((r) => r.name === name) || null;
  }

  async waitForRow(name, { timeout = 15000 } = {}) {
    await this.r.waitFor(async () => (await this.rowFor(name)) !== null, {
      timeout,
      message: 'role row "' + name + '" appears in the list',
    });
    return this.rowFor(name);
  }

  filterByName(name) {
    return this.page.getByPlaceholder('Filter by role name').fill(name);
  }

  clearFilter() {
    return this.page.getByPlaceholder('Filter by role name').fill('');
  }

  async setSystemRoles(checked) {
    const box = this.page.getByLabel('System Roles', { exact: true }).first();
    const state = await box.isChecked().catch(() => null);
    if (state === null) {
      const alt = this.page.locator('label', { hasText: 'System Roles' }).first().getByRole('checkbox');
      const s2 = await alt.isChecked().catch(() => null);
      if (s2 === null) fail('System Roles toggle not found on the roles list');
      if (s2 !== checked) await alt.setChecked(checked);
      return;
    }
    if (state !== checked) await box.setChecked(checked);
  }

  // --- form (create / edit) ----------------------------------------------------

  openCreate() {
    this.r.goto('/roles/create');
    return this.page
      .getByRole('heading', { name: /^New Role$/ })
      .first()
      .waitFor({ state: 'visible', timeout: 15000 });
  }

  openEdit(name) {
    this.r.goto('/roles/' + this.ns + '/' + name + '/edit');
    return this.page
      .getByRole('heading', { name: new RegExp('^Edit ' + name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '$') })
      .first()
      .waitFor({ state: 'visible', timeout: 15000 });
  }

  fillName(value) {
    return fillControl(this.page, 'role-name', value, 'Name');
  }

  checkAssignable(checked) {
    return checkControl(
      this.page,
      'role-assignable',
      checked,
      'Assignable to Sessions, Jobs and Cron Jobs',
    );
  }

  // Add one rule to the rules editor. resources: chip values to set (default
  // draft has no resources); groups: API group chips to set (default draft is
  // core); verbs: verbs to ensure are checked (the draft checks get+list).
  async addRule({ resources, groups, verbs } = {}) {
    const p = this.page;
    await p.getByRole('button', { name: /^\+ Add Rule$/ }).click();
    const draft = p.locator('[role=region][data-open-draft="rule"]').first();
    await draft.waitFor({ state: 'visible', timeout: 5000 });

    // Resources chips: the draft starts empty.
    if (resources) {
      for (const value of resources) {
        await addListValue(p, 'role-form-rules-resources', value, 'Resources');
      }
    }
    // API group chips: the draft starts with core (empty string).
    if (groups) {
      const remove = draft.getByRole('button', { name: /^Remove / });
      for (let i = await remove.count(); i > 0; i--) {
        await remove.first().click();
        await p.waitForTimeout(150);
      }
      for (const value of groups) {
        await addListValue(p, 'role-form-rules-groups', value, 'API Groups');
      }
    }
    // Verb checkboxes (labelled by the verb itself).
    if (verbs) {
      for (const verb of verbs) {
        const box = draft.getByLabel(verb, { exact: true }).first();
        await box.waitFor({ state: 'visible', timeout: 5000 });
        if (!(await box.isChecked())) await box.check();
      }
    }
    await draft.getByRole('button', { name: /^Add Rule$/ }).last().click();
    await draft.waitFor({ state: 'hidden', timeout: 5000 });
  }

  // The rules currently shown as rows in the form's rules editor.
  formRuleRows() {
    return this.page.evaluate(() => {
      const t = document.querySelector('main table');
      if (!t) return null;
      return Array.from(t.querySelectorAll('tbody tr')).map((tr) =>
        Array.from(tr.querySelectorAll('td')).map((td) => td.innerText.trim()),
      );
    });
  }

  submit() {
    return submitForm(this.page, 'Save Changes');
  }

  submitCreate() {
    return submitForm(this.page, 'Create');
  }

  // --- detail ------------------------------------------------------------------

  openDetail(name) {
    this.r.goto('/roles/' + this.ns + '/' + name);
    return this.page
      .getByRole('heading', { name: new RegExp('^' + name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '$') })
      .first()
      .waitFor({ state: 'visible', timeout: 15000 });
  }

  detailText() {
    return this.page.locator('main').innerText();
  }

  // Text of the Available for Access card (the badge), or null if the card is
  // not rendered.
  availableState() {
    return this.page.evaluate(() => {
      const hs = Array.from(document.querySelectorAll('main h3'));
      const h = hs.find((x) => (x.textContent || '').trim() === 'Available for Access');
      if (!h) return null;
      const card = h.parentElement;
      return (card.innerText || '').replace(/Available for Access/g, '').trim();
    });
  }

  // Rules table rows as cell arrays (desktop) or joined text (phone).
  detailRules() {
    return this.page.evaluate(() => {
      const t = document.querySelector('main table[aria-label="Rules"]');
      if (t) {
        return Array.from(t.querySelectorAll('tbody tr')).map((tr) =>
          Array.from(tr.querySelectorAll('td')).map((td) => td.innerText.trim()),
        );
      }
      const ul = document.querySelector('main ul[aria-label="Rules"]');
      if (ul) return Array.from(ul.querySelectorAll(':scope > li')).map((li) => li.innerText.replace(/\n/g, ' | '));
      return null;
    });
  }

  // Used By card: { empty: true } or { empty: false, items: [{kind,name,text}] }.
  detailUsedBy() {
    return this.page.evaluate(() => {
      const hs = Array.from(document.querySelectorAll('main h3'));
      const h = hs.find((x) => (x.textContent || '').trim().startsWith('Used By'));
      if (!h) return null;
      const card = h.parentElement;
      const items = Array.from(card.querySelectorAll('ul li')).map((li) => {
        const a = li.querySelector('a');
        const badge = li.querySelector('span');
        return {
          kind: badge ? (badge.textContent || '').trim() : '',
          name: a ? a.textContent.trim() : '',
          text: li.innerText.replace(/\n/g, ' '),
        };
      });
      if (!items.length) return { empty: true };
      return { empty: false, items };
    });
  }

  // --- delete ------------------------------------------------------------------

  // Opens the Delete Role confirm dialog from the row (or detail) action.
  // Returns the dialog locator; the spec asserts on its text and confirms.
  async openDeleteDialog(name) {
    const p = this.page;
    const row = p.locator('main tbody tr, main ul li').filter({ hasText: name }).first();
    const btn = row.getByRole('button', { name: 'Delete role' });
    if (!(await btn.count())) {
      // detail page: the action is not inside a row
      const alt = p.getByRole('button', { name: 'Delete role' }).first();
      if (!(await alt.count())) fail('no Delete role action found for ' + name);
      await alt.click();
    } else {
      await btn.click();
    }
    const dlg = p.locator('[role=alertdialog], [role=dialog]').last();
    await dlg.waitFor({ state: 'visible', timeout: 5000 });
    return dlg;
  }

  async confirmDelete() {
    const dlg = this.page.locator('[role=alertdialog], [role=dialog]').last();
    await dlg.getByRole('button', { name: /^Delete$/ }).click();
  }

  dialogText() {
    return this.page.locator('[role=alertdialog], [role=dialog]').last().innerText();
  }
}

module.exports = { RolesPage };
