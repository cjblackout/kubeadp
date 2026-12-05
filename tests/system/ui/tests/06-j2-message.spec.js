'use strict';

// J2 dashboard journey, step 1: the Message action on a finished job. The typed
// message must be recorded as a durable action request (type 'message') that the
// dashboard, the REST API and the kubectl CR all agree on — never verified from
// the toast alone. Order matters: the toast and the durable record are checked
// in sequence; the durable record is the source of truth.
//
//   Message  -> action request recorded (type message), state sent
//              recorded prompt == typed prompt (API + CR)
//              actions panel shows the message entry

const { test } = require('./fixtures.js');
const { equal, includes, fail } = require('../lib/assert');

test.describe('J2 job detail — message', () => {
  test('message is recorded with the typed prompt (API + CR + panel agree)', async ({
    fixture: fx,
    rest,
    k8s,
    runner,
    jobDetail,
  }) => {
    const ns = fx.namespace;
    const name = fx.job.name;
    const text = 'j1-ui message probe: confirm durable record';

    // Load the detail page (overview tab) so the action bar is present.
    await jobDetail.open('overview');

    // ================= message =================
    {
      const before = await rest.job(ns, name);
      const beforeMsgs = (before.actionRequests || []).filter((r) => r.type === 'message').length;
      await jobDetail.switchTab('overview');
      await jobDetail.submitPromptModal('message', text);
      const toast = await runner.toastText(/message/i).catch(() => null);
      if (!toast) fail('no message success toast after submitting the message modal');

      // the typed message must be durably recorded via the API
      const after = await rest.job(ns, name);
      const msgs = (after.actionRequests || []).filter((r) => r.type === 'message');
      if (msgs.length <= beforeMsgs) {
        fail(`message action not recorded via API; before=${beforeMsgs} after requests=${JSON.stringify((after.actionRequests || []).map((r) => r.type))}`);
      }
      equal(msgs[msgs.length - 1].prompt, text, 'recorded message prompt vs typed text');

      // the kubectl CR must agree on the recorded message
      const cr = await k8s.jobCR(ns, name);
      const crMsgs = ((cr.spec && cr.spec.actionRequests) || []).filter((r) => r.type === 'message');
      if (!crMsgs.length) fail('CR spec.actionRequests has no message entry after the action');
      equal(crMsgs[crMsgs.length - 1].prompt, text, 'CR message prompt vs typed text');

      // the actions panel now shows the message entry as sent
      await jobDetail.reload();
      const panel = await jobDetail.actionsPanel();
      const mline = (panel || []).find((l) => l.includes('message'));
      if (!mline) fail(`actions panel does not show the message entry; panel=${JSON.stringify(panel)}`);
      includes(mline, 'sent', 'message action state is sent');
    }
  });
});
