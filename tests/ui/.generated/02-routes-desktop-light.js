async (page) => {
  const BASE_URL = "http://127.0.0.1:2746";
  const TOKEN = "check-placeholder-token";
  const KNOWN_DEFECTS = {"case_crds_05_invalid_duration":"KA-79","case_crds_06_quota_provider_and_empty_workspacedir":"KA-80","case_quota_03_provider_warn_strict":"KA-83","case_jobs_11_persistent_restart_converges":"KA-82","case_parity_01_opencode_endpoints":"KA-84","case_teams_01_create_team_cr":"KA-87","case_teams_02_agent_requires_teamref":"KA-87","case_teams_03_delete_blocked_with_members":"KA-87","case_features_01_get_features":"KA-91","case_features_02_worker_capabilities":"KA-91","case_jobs_12_wrong_role_rejected":"KA-81","case_sessions_02_wrong_role_rejected":"KA-81","case_agents_03_orchestrator_status":"KA-85-orch","case_projects_04_teams_no_orchestrator":"KA-85-teams","ui_jobs_lost_explanation":"KA-85-ui-lost","ui_agents_storage_free":"KA-85-ui-storage","ui_agents_executor_image_name":"KA-85-ui-exec","ui_theme_switch_desktop_mobile":"KA-85-ui-theme","ui_a11y_dark_mode_contrast":"KA-85-ui-contrast","ui_forms_dropdown_consistency":"KA-85-ui-dropdown","ui_forms_prefill_and_disabled_reason":"KA-85-ui-defaults","ui_forms_create_session_all_ns_orchestrators":"KA-85-ui-sessions","ui_quota_tab_no_fresh_on_open":"KA-85-ui-quota","case_logs_01_data_plane_only":"KA-92","case_logs_02_control_plane_only":"KA-92","case_logs_03_plane_all_and_sse":"KA-92","case_logs_04_engine_parity_typed_entries":"KA-92","case_logs_05_cli_color_and_no_color":"KA-92","ui_logs_job_tab_transcript_only":"KA-92","ui_logs_agent_tab_control_plane":"KA-92","ui_logs_prefiltered_link_from_job":"KA-92","ui_logs_color_coded_kinds_distinct":"KA-92","ui_logs_collapsible_tools_and_folded_reasoning":"KA-92","ui_logs_search_jump_error_follow_tail":"KA-92"};
  const STRESS_NS = "kubeadp-stress";
  // Mini harness for kubeadp UI Playwright & MCP execution.
// Works both standalone (inlined by build-mcp.js) and under @playwright/test.

function createHarness(section, knownDefects, opts = {}) {
  const cases = [];
  const consoleErrors = [];
  const networkFailures = [];
  let ignoredSession401 = false;

  function attachListeners(page) {
    page.on('console', (msg) => {
      if (msg.type() === 'error') {
        consoleErrors.push(msg.text());
      }
    });
    page.on('response', (res) => {
      const status = res.status();
      if (status >= 400) {
        const url = res.url();
        if (status === 401 && url.includes('/auth/session') && !ignoredSession401) {
          ignoredSession401 = true;
          return;
        }
        networkFailures.push(`${status} ${url}`);
      }
    });
  }

  async function step(id, fn) {
    const t0 = Date.now();
    const defect = knownDefects[id] || null;
    try {
      await fn();
      const ms = Date.now() - t0;
      if (defect) {
        cases.push({ id, status: 'xpass', ms, message: `Known defect ${defect} passed unexpectedly; remove the xfail` });
      } else {
        cases.push({ id, status: 'pass', ms, message: '' });
      }
    } catch (err) {
      const ms = Date.now() - t0;
      const msg = err && err.message ? err.message : String(err);
      if (defect) {
        cases.push({ id, status: 'xfail', ms, message: `Known defect ${defect}: ${msg}` });
      } else {
        cases.push({ id, status: 'fail', ms, message: msg });
      }
    }
  }

  function assert(cond, msg) {
    if (!cond) throw new Error(msg || 'Assertion failed');
  }

  function guardStressName(name) {
    assert(typeof name === 'string' && name.startsWith('stress-'),
      `SAFETY GUARD: refused destructive action on non-stress object '${name}'`);
  }

  async function loginWithToken(page, baseUrl, token) {
    await page.goto(baseUrl, { waitUntil: 'domcontentloaded' });
    const tokenBtn = page.getByRole('button', { name: /Use a Kubernetes bearer token instead/i });
    if (await tokenBtn.isVisible({ timeout: 3000 }).catch(() => false)) {
      await tokenBtn.click();
      const input = page.locator('input[type="password"], input[name="token"], input[placeholder*="token" i]').first();
      await input.fill(token);
      await page.getByRole('button', { name: /Sign in/i }).click();
      await page.waitForLoadState('networkidle', { timeout: 10000 }).catch(() => {});
    }
  }

  return {
    section,
    cases,
    consoleErrors,
    networkFailures,
    attachListeners,
    step,
    assert,
    guardStressName,
    loginWithToken,
    result: () => ({ section, cases, consoleErrors: consoleErrors.length, networkFailures: networkFailures.length }),
  };
}


  async function runSection(page, h, ctx) {
  await page.setViewportSize({ width: 1440, height: 900 });
  await h.loginWithToken(page, ctx.baseUrl, ctx.token);

  const routes = [
    ['ui_route_dashboard', '/'],
    ['ui_route_jobs', '/jobs'],
    ['ui_route_cronjobs', '/cronjobs'],
    ['ui_route_agents', '/agents'],
    ['ui_route_teams', '/teams'],
    ['ui_route_sessions', '/sessions'],
    ['ui_route_templates', '/templates'],
    ['ui_route_registries', '/registries'],
    ['ui_route_projects', '/projects'],
    ['ui_route_config', '/config'],
  ];

  for (const [id, route] of routes) {
    await h.step(id, async () => {
      await page.goto(`${ctx.baseUrl}${route}`, { waitUntil: 'domcontentloaded' });
      await page.waitForTimeout(300);
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth > window.innerWidth + 2);
      h.assert(!overflow, `Horizontal overflow on ${route}`);
      const h1 = await page.locator('h1, h2').first().innerText().catch(() => '');
      h.assert(h1.trim().length > 0, `Heading present on ${route}`);
    });
  }
}



  const h = createHarness("02-routes-desktop-light", KNOWN_DEFECTS);
  h.attachListeners(page);
  await runSection(page, h, { baseUrl: BASE_URL, token: TOKEN, ns: STRESS_NS });
  return JSON.stringify(h.result());
}