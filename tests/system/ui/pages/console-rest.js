'use strict';

// Independent REST reads for the console cases (specs 30-34).
//
// The dashboard suite compares every value the console shows with an
// independent source of truth. lib/rest.js does not cover the Project /
// Team / AgentTemplate resources, so these page objects read them directly
// against the server API with the runner's own token (raw fetch, no browser,
// no dashboard code). This module is the "independent source" half of those
// comparisons; the page objects read what the UI rendered.
//
// request() does NOT throw on non-2xx: the callers assert the status
// explicitly (e.g. a 404 after delete, a 409 for an in-use project).

const { env } = require('../lib/env');

function headers(withBody) {
  const h = { 'X-Requested-With': 'kubeadp' };
  if (env.token) h.Authorization = 'Bearer ' + env.token;
  if (withBody) h['Content-Type'] = 'application/json';
  return h;
}

async function request(method, path, body) {
  const url = env.serverUrl + '/api/v1' + path;
  const res = await fetch(url, {
    method,
    headers: headers(Boolean(body)),
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = await res.text();
  let data = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = text;
    }
  }
  return { status: res.status, data };
}

const consoleRest = {
  request,
  get: (path) => request('GET', path),
  post: (path, body) => request('POST', path, body),
  patch: (path, body) => request('PATCH', path, body),
  del: (path) => request('DELETE', path),
  project: (ns, name) => request('GET', `/namespaces/${ns}/projects/${name}`),
  projects: (ns) => request('GET', `/namespaces/${ns}/projects`),
  team: (ns, name) => request('GET', `/namespaces/${ns}/teams/${name}`),
  teams: (ns) => request('GET', `/namespaces/${ns}/teams`),
  template: (ns, name) => request('GET', `/namespaces/${ns}/agenttemplates/${name}`),
  templates: (ns) => request('GET', `/namespaces/${ns}/agenttemplates`),
};

// The zero-tolerance page hygiene (pagebase.assertClean) fails a test on ANY
// >=400 response. Two kinds of >=400 are EXPECTED in these console cases and
// are asserted on their value by the test, not treated as hygiene failures:
//   - a 409 for the deliberate in-use project delete refusal / forced-409 edit
//   - 404s from react-query refetches of the suite's own uitest-* objects
//     after it deletes them
// patchAllows() wraps runner._allowed with these extra patterns and returns a
// restore function; call it at the start of the test and restore in a
// finally block (the base allow-list always still applies).
function patchAllows(runner, patterns) {
  const original = runner._allowed.bind(runner);
  runner._allowed = (url, status) => {
    if (original(url, status)) return true;
    for (const p of patterns) {
      if (status === p.status && p.re.test(url)) return true;
    }
    return false;
  };
  return () => {
    runner._allowed = original;
  };
}

module.exports = { consoleRest, patchAllows };
