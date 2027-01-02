'use strict';

// objects.test.js — offline proof of the A3(b)/A3(c) object lifecycle.
//
// The real run creates one object per kind (from export_objects.py) before the
// first page and removes them in reverse in a finally. Here we drive the SAME
// lifecycle module (walk/objects.js) against the SAME in-memory REST handlers
// the offline server answers through (serve-fixtures.js handleCrud), so the
// create -> poll-list -> delete-reverse -> no-leftover round-trip is proven
// without a cluster:
//   1. objects.js is the code the run uses (createRunObjects / removeRunObjects
//      / assertNoPrefixLeftovers), not a re-implementation.
//   2. handleCrud is the offline mirror of the real REST API (A2).
//   3. A handler that refuses one delete must make the run FAIL (A3b requirement).
//
// Exit 0 = all checks pass; exit 1 = a check failed.

const assert = require('assert');
const { seedStore, crudStore, handleCrud } = require('../../../ui/serve-fixtures');
const {
  createRunObjects,
  removeRunObjects,
  assertNoPrefixLeftovers,
  loadBodies,
} = require('./objects');

// kind -> REST plural the offline CRUD owns (see serve-fixtures CRUD_PLURAL).
const PLURAL = {
  project: 'projects', team: 'teams', a2apolicy: 'a2apolicies', role: 'roles',
  agenttemplate: 'agenttemplates', agent: 'agents', agentsession: 'agentsessions',
  job: 'jobs', cronjob: 'cronjobs',
};

let checks = 0;
const check = (name, cond) => {
  checks++;
  assert(cond, `FAIL: ${name}`);
  console.log(`  ok: ${name}`);
};

// Drive handleCrud with a minimal req/res; return the parsed payload or null.
function call(method, ns, plural, name, body) {
  const urlPath = `/api/v1/namespaces/${ns}/${plural}` + (name ? `/${name}` : '');
  const req = { method, headers: { authorization: 'Bearer operator-token' } };
  let status = 0;
  let payload = null;
  const res = {
    writeHead(s) { status = s; },
    end(s) { if (s) payload = JSON.parse(s); },
  };
  handleCrud(req, res, body ? JSON.stringify(body) : '', urlPath);
  return { status, payload };
}

// The `rest` adapter the lifecycle module expects (create/list/remove).
const makeRest = ({ refuseKind = null } = {}) => ({
  create(kind, ns, obj) {
    const { status } = call('POST', ns, PLURAL[kind], null, obj);
    assert(status === 201, `POST ${kind} -> ${status}`);
    return obj;
  },
  list(kind, ns) {
    const { status, payload } = call('GET', ns, PLURAL[kind], null, null);
    assert(status === 200, `GET list ${kind} -> ${status}`);
    return payload;
  },
  remove: async (kind, ns, name) => {
    if (kind === refuseKind) return { status: 403 }; // handler refuses this delete
    const { status } = call('DELETE', ns, PLURAL[kind], name, null);
    assert(status === 204, `DELETE ${kind}/${name} -> ${status}`);
    return { status };
  },
});

async function main() {
  // 0. loadBodies() runs export_objects.py and returns one body per kind with
  //    the {run} placeholder already replaced by the run prefix.
  const bodies = await loadBodies({ prefix: 'wtest1', ns: 'default' });
  const kinds = Object.keys(bodies);
  for (const k of ['project', 'team', 'a2apolicy', 'role', 'agenttemplate',
    'agent', 'agentsession', 'job', 'cronjob']) {
    check(`export_objects.py provided a body for ${k}`, bodies[k] != null && bodies[k].body);
  }

  // 1. Happy path: create -> poll list -> delete reverse -> no leftovers.
  seedStore(); // fresh in-memory CRUD (wipes prior runs)
  const rest = makeRest();
  const { objects, created } = await createRunObjects(rest, { ns: 'default', prefix: 'wtest1' });
  check('createRunObjects returned one object per kind', created.length === kinds.length);
  for (const k of kinds) {
    check(`object ${k} = ${objects[k].ns}/${objects[k].name} listed`,
      crudStore[`${objects[k].ns}/${PLURAL[k]}`][objects[k].name] != null);
  }
  // Every created name carries the run prefix (so A3c's leftover scan keys on it).
  for (const k of created) {
    check(`name of ${k} has run prefix wtest1`, objects[k].name.startsWith('wtest1'));
  }

  await removeRunObjects(rest, { objects, created, ns: 'default' });
  await assertNoPrefixLeftovers(rest, { created, ns: 'default', prefix: 'wtest1' });
  check('removeRunObjects + assertNoPrefixLeftovers clean (happy path)', true);

  // 2. Negative: a handler that refuses one delete makes the run FAIL. The
  //    refused object stays listed, so the leftover check throws.
  seedStore();
  const rest2 = makeRest({ refuseKind: 'job' });
  const r2 = await createRunObjects(rest2, { ns: 'default', prefix: 'wtest2' });
  let failError = null;
  try {
    await removeRunObjects(rest2, { objects: r2.objects, created: r2.created, ns: 'default' });
    await assertNoPrefixLeftovers(rest2, { created: r2.created, ns: 'default', prefix: 'wtest2' });
  } catch (e) {
    failError = e;
  }
  check('refused delete FAILS the run (lifecycle or leftover check throws)',
    failError != null);

  seedStore(); // leave no residue
  console.log(`\nALL ${checks} lifecycle checks passed`);
  process.exit(0);
}

main().catch((e) => {
  console.error(e && e.message ? e.message : e);
  process.exit(1);
});
