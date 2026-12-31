// Copyright Contributors to the kubeadp project
'use strict';

const { test } = require('./fixtures.js');
const { fail, equal, includes } = require('../lib/assert');
const { env, newSuiteJobName } = require('../lib/env');
const { consoleRest, patchAllows } = require('../pages/console-rest');
const { chooseOption } = require('../pages/console-form');

const NS = env.ns;

function ok200(r) {
  return r.status >= 200 && r.status < 300;
}

async function scopeNs(runner) {
  await runner.page.addInitScript((ns) => {
    document.cookie = 'kubeadp_namespace=' + ns + ';path=/;SameSite=Lax';
  }, NS);
}

// Capture the POST bodies the form sends to the given API path.
function capturePost(page, pathname) {
  const posts = [];
  page
    .route('**' + pathname, (route) => {
      const req = route.request();
      if (req.method() === 'POST') {
        try {
          posts.push({ url: req.url(), body: JSON.parse(req.postData() || '{}') });
        } catch (e) {
          // not the create we are waiting for
        }
      }
      return route.continue();
    })
    .catch(() => {});
  return posts;
}

function firstOf(data, pick) {
  for (const x of data || []) {
    const v = pick(x);
    if (v) return v;
  }
  return null;
}

test('job create: the form creates the job with the typed values', async ({ runner }) => {
  const p = runner.page;
  await scopeNs(runner);

  // The case's own inputs: an agent of the namespace, one of its projects
  // and one of its models, the job name and the description.
  const agents = await consoleRest.get('/namespaces/' + NS + '/agents');
  if (!ok200(agents)) fail('job create: agent list refused (status ' + agents.status + ')');
  const names = (agents.data.agents || []).map((a) => a.name);
  const agent = names.includes(env.agentName) ? env.agentName : names[0];
  if (!agent) fail('job create: no agents in namespace ' + NS);

  const projs = await consoleRest.get('/namespaces/' + NS + '/agents/' + agent + '/worker/projects');
  if (!ok200(projs)) fail('job create: worker projects refused (status ' + projs.status + ')');
  const proj = firstOf(projs.data, (x) => x.name);
  if (!proj) fail('job create: agent ' + agent + ' has no projects');

  const models = await consoleRest.get('/namespaces/' + NS + '/agents/' + agent + '/worker/models');
  if (!ok200(models)) fail('job create: worker models refused (status ' + models.status + ')');
  const model = firstOf(models.data, (x) => x.id || x.name || x.model);
  if (!model) fail('job create: agent ' + agent + ' has no models');

  const jobName = newSuiteJobName();
  const description = 'spec 65 job created through the console';

  const restore = patchAllows(runner, [{ status: 404, re: new RegExp(jobName) }]);
  const posts = capturePost(p, '/api/v1/namespaces/' + NS + '/jobs');
  try {
    await runner.goto('/jobs/create');
    await p.getByRole('heading', { name: /New Job/ }).first().waitFor({ state: 'visible', timeout: 15000 });

    await p.fill('#description', description);
    await p.fill('#name', jobName);
    await chooseOption(p, 'agent', agent, 'Agent');
    await chooseOption(p, 'project', proj, 'Project');
    await chooseOption(p, 'job-model', model, 'Model');

    await p.getByRole('button', { name: /^Create$/ }).last().click();
    await runner.toastText(/created/);

    // The form sent exactly the typed job name.
    if (posts.length !== 1) fail('job create: expected 1 POST, saw ' + posts.length);
    equal(posts[0].body.name, jobName, 'submitted job name');

    // A successful create lands on the job detail page, which shows the job.
    await p.waitForURL('**/jobs/' + NS + '/' + jobName, { timeout: 15000 });
    const main = await p.locator('main').innerText();
    includes(main, jobName, 'job detail shows the created job');

    // The created job carries the typed values: the description, the chosen
    // agent, project and model.
    const job = await consoleRest.get('/namespaces/' + NS + '/jobs/' + jobName);
    if (!ok200(job)) fail('job create: readback refused (status ' + job.status + ')');
    equal(job.data.description, description, 'job description');
    equal(job.data.project, proj, 'job project');
    equal(job.data.model, model, 'job model');
    equal((job.data.agentRef && job.data.agentRef.name) || null, agent, 'job agent');
  } finally {
    const g = await consoleRest.get('/namespaces/' + NS + '/jobs/' + jobName);
    if (ok200(g)) await consoleRest.del('/namespaces/' + NS + '/jobs/' + jobName);
    restore();
  }
});
