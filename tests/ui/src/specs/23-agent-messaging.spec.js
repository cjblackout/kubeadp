// Agent Messaging: who can talk, the check, rules (add, edit, delete) and activity.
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
  await page.route('**/a2a/can-message?**', (route) =>
    route.fulfill({
      json: {
        from: { kind: 'agent', name: 'lead', agent: 'lead', namespace: 'default' },
        to: { kind: 'agent', name: 'builder', agent: 'builder', namespace: 'default' },
        action: 'send',
        allowed: false,
        decision: 'denied_by_default',
        reason: 'No rule allows this; everything that no rule allows is refused.',
      },
    })
  );
  await createHarness('23-agent-messaging', {}).loginWithToken(page, BASE_URL, TOKEN);
  await gotoAndWaitReady(page, `${BASE_URL}${path}`);
}

const agent = (name, team) => ({
  name,
  namespace: 'default',
  kind: 'agent',
  role: 'worker',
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

test.describe('Agent Messaging', () => {
  test('shows who can talk and leads from a refused check to a new rule', async ({ page }) => {
    await open(page, '/a2a', { a2aDirectory: directory, a2aPolicies: policies });
    await expect(page).toHaveURL(/\/messaging$/);
    await expect(page.getByRole('heading', { name: 'Agent Messaging', level: 1 })).toBeVisible();
    await expect(page.getByTestId('talk-group')).toHaveCount(2);
    await expect(page.getByRole('link', { name: 'nightly' })).toHaveAttribute('href', '/jobs/default/nightly');
    for (const [side, name] of [['Sender', 'lead'], ['Receiver', 'builder']]) {
      await page.getByRole('button', { name: side }).or(page.getByRole('combobox', { name: side })).first().click();
      await page.getByRole('option', { name, exact: true }).click();
    }
    await expect(page.getByTestId('can-message-answer')).toContainText('No rule allows this');
    await page.getByTestId('can-message-answer').getByRole('button', { name: 'Add Rule' }).click();
    const dialog = page.getByRole('dialog', { name: 'Add Rule' });
    await expect(dialog.getByTestId('rule-preview')).toContainText('Agent lead may message agent builder and reply to them.');
    await dialog.getByRole('button', { name: 'Save Rule' }).click();
    await expect(dialog).toBeHidden();
  });

  test('keeps automatic rules read-only and asks before a rule is deleted', async ({ page }) => {
    await open(page, '/messaging?tab=rules', { a2aDirectory: directory, a2aPolicies: policies });
    await expect(page.getByRole('region', { name: 'Automatic Rules' }).getByRole('button', { name: /Edit|Delete/ })).toHaveCount(0);
    const own = page.getByRole('region', { name: 'Your Rules' });
    await expect(own).toContainText('Members of team dev may not interrupt everyone.');
    await own.getByRole('button', { name: 'Delete rule own' }).click();
    await page.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(page.getByText('No Rules of Your Own')).toBeVisible();
  });

  test('tells a recording that is off from an empty one', async ({ page }) => {
    await open(page, '/messaging?tab=activity', {});
    await expect(page.getByText('Recording Is Off')).toBeVisible();
  });
});
