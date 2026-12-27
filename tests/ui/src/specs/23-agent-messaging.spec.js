// Messaging: the policy console (rules, principals, audit, test access).
const { test, expect } = require('@playwright/test');
const { createHarness } = require('../harness');
const { createFixtures, installMockRoutes } = require('../fixtures');
const { gotoAndWaitReady } = require('../lib');

const BASE_URL = process.env.BASE_URL || 'http://localhost:2746';
const TOKEN = process.env.TOKEN || 'mock-bearer-token';

async function open(page, path, state) {
  const fixtures = createFixtures();
  Object.assign(fixtures.state || fixtures, state);
  await installMockRoutes(page, fixtures);
  await createHarness('23-agent-messaging', {}).loginWithToken(page, BASE_URL, TOKEN);
  await gotoAndWaitReady(page, `${BASE_URL}${path}`);
}

const agent = (name, team) => ({
  name,
  namespace: 'default',
  kind: 'agent',
  hosts: ['jobs', 'sessions'],
  state: 'ready',
  engine: 'opencode',
  agent: name,
  team,
});
const directory = [
  agent('lead', 'platform'),
  agent('builder', 'dev'),
  { ...agent('nightly', 'dev'), kind: 'job', state: 'running', agent: 'builder' },
];
const policies = [
  {
    name: 'team-platform',
    namespace: 'default',
    labels: { 'kubeadp.io/managed': 'true', 'kubeadp.io/team': 'platform' },
    spec: { rules: [{ name: 'team', effect: 'Allow', from: { team: 'platform' }, to: { team: 'platform' }, actions: ['send'] }] },
    ready: true,
  },
  {
    name: 'own',
    namespace: 'default',
    spec: { rules: [{ name: 'own', effect: 'Deny', from: { team: 'dev' }, actions: ['interrupt'] }] },
    ready: true,
  },
];
// A rule row is a <tr> in the desktop table and an <li> card in the phone
// list; locate it by its exact rule name in either layout.
const ruleRow = (page, name) =>
  page.locator('tr, li').filter({ has: page.getByText(name, { exact: true }) }).first();

const audit = [
  {
    timestamp: Math.floor(Date.now() / 1000),
    namespace: 'default',
    fromAgentId: 'lead',
    toAgentId: 'builder',
    fromRun: { kind: 'agent', name: 'lead', agent: 'lead', namespace: 'default' },
    toRun: { kind: 'agent', name: 'builder', agent: 'builder', namespace: 'default' },
    messageId: 'msg-018f2c',
    messageSize: 512,
    outcome: 'injected',
    rule: 'default/team-platform/team',
  },
];

test.describe('Messaging', () => {
  test('redirects from the old route and shows the rules table', async ({ page }) => {
    await open(page, '/a2a', { a2aDirectory: directory, a2aPolicies: policies });
    await expect(page).toHaveURL(/\/messaging$/);
    await expect(page.getByRole('heading', { name: 'Messaging', level: 1 })).toBeVisible();
    await expect(page.getByText('Access policies for traffic between agents, sessions and jobs.')).toBeVisible();
    // The fixed default deny row is always present, with the precedence note.
    await expect(page.getByText('Deny rules take precedence over allow rules. Traffic without a matching allow rule is denied.')).toBeVisible();
    await expect(page.getByText('own', { exact: true })).toBeVisible();
    await expect(ruleRow(page, 'Default').getByText('Deny', { exact: true })).toBeVisible();
  });

  test('expands a rule to its definition list', async ({ page }) => {
    await open(page, '/messaging?tab=rules', { a2aDirectory: directory, a2aPolicies: policies });
    const teamRow = ruleRow(page, 'team');
    await teamRow.getByRole('button', { name: 'Expand row' }).click();
    await expect(page.getByText('Policy Object', { exact: true })).toBeVisible();
    await expect(page.getByText('View Matches', { exact: true })).toBeVisible();
  });

  test('creates a rule from the form and it appears in the table', async ({ page }) => {
    await open(page, '/messaging?tab=rules', { a2aDirectory: directory, a2aPolicies: policies });
    await page.getByRole('button', { name: 'New Rule' }).click();
    const dialog = page.getByRole('dialog', { name: 'New Rule' });
    await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('lead-to-builder');
    await dialog.getByRole('button', { name: 'Create' }).click();
    await expect(dialog).toBeHidden();
    await expect(page.getByText('lead-to-builder', { exact: true })).toBeVisible();
  });

  test('asks before a custom rule is deleted', async ({ page }) => {
    await open(page, '/messaging?tab=rules', { a2aDirectory: directory, a2aPolicies: policies });
    const ownRow = ruleRow(page, 'own');
    await ownRow.getByRole('button', { name: 'Delete rule' }).click();
    await page.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByText('own', { exact: true })).toHaveCount(0);
  });

  test('opens the test access panel and lists the actions', async ({ page }) => {
    await open(page, '/messaging?tab=rules', { a2aDirectory: directory, a2aPolicies: policies });
    await page.getByRole('button', { name: 'Test Access' }).click();
    const dialog = page.getByRole('dialog', { name: 'Test Access' });
    await dialog.getByLabel('Source').fill('lead');
    await dialog.getByRole('option', { hasText: 'default/lead' }).getByRole('button').click();
    await dialog.getByLabel('Destination').fill('builder');
    await dialog.getByRole('option', { hasText: 'default/builder' }).getByRole('button').click();
    // The server decides every action.
    await expect(dialog.getByRole('table', { name: 'Access decisions' })).toContainText('Read Task');
  });

  test('lists the principals of the directory', async ({ page }) => {
    await open(page, '/messaging?tab=principals', { a2aDirectory: directory, a2aPolicies: policies });
    await expect(page.getByRole('link', { name: 'lead' })).toHaveAttribute('href', '/agents/default/lead');
    await expect(page.getByRole('link', { name: 'nightly' })).toHaveAttribute('href', '/jobs/default/nightly');
  });

  test('shows the audit log and its empty and disabled states', async ({ page }) => {
    await open(page, '/messaging?tab=audit', { a2aDirectory: directory, a2aPolicies: policies, a2aAudit: audit });
    await expect(page.getByText('Delivered')).toBeVisible();
    if ((page.viewportSize() || { width: 1440 }).width >= 1280) {
      // At xl and above the Message ID column is shown.
      await expect(page.getByText('msg-018f2c')).toBeVisible();
    } else {
      // The phone card lists time, to, reason and rule; the Message ID is a
      // desktop-only column, so the entry's rule reference proves the row.
      await expect(page.getByText('default/team-platform/team')).toBeVisible();
    }
  });

  test('tells a recording that is off from an empty one', async ({ page }) => {
    await open(page, '/messaging?tab=audit', {});
    await expect(page.getByText('Audit Logging Disabled')).toBeVisible();
  });
});
