import { describe, expect, it } from 'vitest';

// The MSW handlers mirror the server's can-message evaluation. These tests
// pin the rule matching (including label selectors, which use the hosting
// agent's labels) so a broken matcher cannot hide behind a silent default deny.
describe('mock can-message evaluation (MSW handlers)', () => {
  it('denies a staging principal talking to production by the label rule', async () => {
    const res = await fetch(
      '/api/v1/namespaces/staging/a2a/can-message?from=deploy-agent&to=prod-agent&toNamespace=production&action=send',
    );
    expect(res.status).toBe(200);
    const body = (await res.json()) as Record<string, unknown>;
    expect(body.allowed).toBe(false);
    expect(body.decision).toBe('denied_by_rule');
    expect(body.rule).toBe('default/deny-cross-env/block-staging-to-prod');
  });

  it('allows a call between two agents of the same team', async () => {
    const res = await fetch('/api/v1/namespaces/default/a2a/can-message?from=orchestrator-agent&to=audit-agent&action=send');
    const body = (await res.json()) as Record<string, unknown>;
    expect(body.allowed).toBe(true);
    expect(body.decision).toBe('allowed');
    expect(body.rule).toBe('default/team-platform/team-mesh');
  });

  it('denies by default when no rule matches the action', async () => {
    const res = await fetch('/api/v1/namespaces/default/a2a/can-message?from=orchestrator-agent&to=server-agent&toNamespace=test&action=send');
    const body = (await res.json()) as Record<string, unknown>;
    expect(body.allowed).toBe(false);
    expect(body.decision).toBe('denied_by_default');
  });
});
