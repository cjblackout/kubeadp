// Serves the built dashboard (ui/dist) and answers its API from src/fixtures.js,
// for a browser that cannot intercept routes itself (Playwright MCP).
// Usage: PORT=18000 node serve-fixtures.js; GET /__reset restores the fixtures.
const http = require('http');
const crypto = require('crypto');
const fs = require('fs');
const path = require('path');
const { createFixtures, installMockRoutes } = require('./src/fixtures');

const dist = path.resolve(process.env.DIST || path.join(__dirname, '../../ui/dist'));
const types = { '.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html', '.svg': 'image/svg+xml', '.png': 'image/png' };

let handler;
const reset = () => {
  seedStore();
  return installMockRoutes({ route: async (_pattern, h) => { handler = h; } }, createFixtures());
};

// -- Generic in-memory CRUD for /api/v1/namespaces/NS/KINDs[/NAME] ----------
// The Step B walk creates, reads, updates and deletes one object per kind with
// a run prefix via these REST routes. This is the offline mirror: a map in
// memory, seeded with today's fixtures, that answers GET/POST/PUT/PATCH/DELETE
// for every kind. Unknown name -> 404; viewer token -> 403 on any mutation.
const CRUD_PLURAL = {
  agents: 'agent', agenttemplates: 'agenttemplate', a2apolicies: 'a2apolicy',
  agentsessions: 'agentsession', cronjobs: 'cronjob', jobs: 'job',
  projects: 'project', roles: 'role', teams: 'team',
  sessions: 'agentsession', // UI list path alias for sessions
};
const crudStore = {}; // `${ns}/${plural}` -> { name: object, viewer: bool }

function seedStore() {
  const f = createFixtures();
  for (const key of Object.keys(crudStore)) delete crudStore[key];
  const arrs = {
    agents: f.agents || [], jobs: f.jobs || [], cronjobs: f.cronjobs || [],
    projects: f.projects || [], teams: f.teams || [], roles: f.roles || [],
    templates: f.templates || [], sessions: f.sessions || [],
  };
  for (const [plural, list] of Object.entries(arrs)) {
    for (const it of list) {
      const ns = (it.namespace || 'default');
      const key = `${ns}/${plural}`;
      crudStore[key] = crudStore[key] || { viewer: false };
      crudStore[key][it.name] = it;
    }
  }
}
seedStore(); // seed so reads of today's fixtures work before the first /__reset

// Handle a namespaced kind REST route purely from the in-memory map. Returns
// true when handled (wrote a response) and false when the route is not a kind
// CRUD route (let the fixture handler answer it).
async function handleCrud(req, res, body, urlPath) {
  const m = urlPath.match(/^\/api\/v1\/namespaces\/([^/]+)\/([a-z0-9]+)(?:\/([^/]+))?$/);
  if (!m) return false;
  const ns = m[1];
  const plural = m[2];
  if (!CRUD_PLURAL[plural]) return false; // not a kind we own
  const name = m[3];
  const key = `${ns}/${plural}`;
  const bucket = (crudStore[key] = crudStore[key] || { viewer: false });
  const method = req.method;
  const viewer = /^Bearer\s+(viewer|readonly|view)/i.test(req.headers.authorization || '');
  const MUT = ['POST', 'PUT', 'PATCH', 'DELETE'];
  const write = (status, data) => {
    res.writeHead(status, { 'content-type': 'application/json' });
    res.end(JSON.stringify(data));
    return true;
  };
  if (MUT.includes(method)) {
    if (viewer) return write(403, { error: 'Forbidden: read-only token' });
    if (method === 'POST') {
      let obj;
      try { obj = JSON.parse(body); } catch { return write(400, { error: 'bad body' }); }
      const n = obj.name || obj.spec?.name;
      bucket[n] = obj;
      return write(201, obj);
    }
    if (!name) return write(400, { error: 'name required' });
    if (!(name in bucket)) return write(404, { error: 'not found' });
    if (method === 'DELETE') { delete bucket[name]; return write(204, {}); }
    // PUT replaces the object; PATCH merges shallowly.
    try {
      const obj = JSON.parse(body);
      bucket[name] = method === 'PUT' ? obj : { ...bucket[name], ...obj };
      return write(200, bucket[name]);
    } catch { return write(400, { error: 'bad body' }); }
  }
  // GET
  if (method !== 'GET') return write(405, { error: 'method not allowed' });
  if (name != null) {
    if (name in bucket) return write(200, bucket[name]);
    return write(404, { error: 'not found' });
  }
  const items = Object.keys(bucket)
    .filter((k) => k !== 'viewer')
    .map((k) => bucket[k]);
  return write(200, { [plural]: items, total: items.length, pagination: {} });
}

function sendFile(res, pathname) {
  let file = path.join(dist, path.normalize(pathname));
  if (!fs.existsSync(file) || fs.statSync(file).isDirectory()) file = path.join(dist, 'index.html');
  res.writeHead(200, { 'content-type': types[path.extname(file)] || 'application/octet-stream' });
  fs.createReadStream(file).pipe(res);
}

const server = http.createServer(async (req, res) => {
  if (req.url === '/__reset') {
    await reset();
    return res.end('ok');
  }
  const chunks = [];
  for await (const chunk of req) chunks.push(chunk);
  const body = Buffer.concat(chunks).toString();
  const url = `http://${req.headers.host}${req.url}`;
  const urlPath = new URL(url).pathname;
  if (urlPath.startsWith('/api/v1/namespaces/')) {
    if (await handleCrud(req, res, body, urlPath)) return;
  }
  const pass = async () => sendFile(res, urlPath);
  await handler({
    request: () => ({
      url: () => url,
      method: () => req.method,
      headers: () => req.headers,
      postData: () => body || null,
      postDataJSON: () => (body ? JSON.parse(body) : null),
    }),
    continue: pass,
    fallback: pass,
    abort: async () => res.destroy(),
    fulfill: async (o = {}) => {
      res.writeHead(o.status || 200, { 'content-type': o.contentType || 'application/json', ...o.headers });
      res.end(o.json !== undefined ? JSON.stringify(o.json) : o.body || '');
    },
  });
});

// Terminal-style WebSocket endpoints (session/job attach): complete the
// handshake and keep the socket open. The fixture has no live worker to
// mirror, but a refused upgrade would surface as a console error in the UI.
server.on('upgrade', (req, socket) => {
  const key = req.headers['sec-websocket-key'];
  if (!key || !req.url.startsWith('/api/')) {
    socket.write('HTTP/1.1 404 Not Found\r\nConnection: close\r\n\r\n');
    return socket.end();
  }
  const accept = crypto
    .createHash('sha1')
    .update(key + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11')
    .digest('base64');
  socket.write(
    'HTTP/1.1 101 Switching Protocols\r\n' +
      'Upgrade: websocket\r\n' +
      'Connection: Upgrade\r\n' +
      `Sec-WebSocket-Accept: ${accept}\r\n\r\n`
  );
  socket.on('error', () => {});
});

reset().then(() => {
  if (require.main === module) server.listen(Number(process.env.PORT || 18000), '0.0.0.0');
});

// Exported so the walk's offline lifecycle self-test can drive the SAME
// in-memory CRUD handlers the offline server answers through (A3b): it proves
// create -> list-poll -> delete-reverse -> no-leftover round-trips, and that a
// refused delete fails the run.
module.exports = { handleCrud, crudStore, seedStore, reset, CRUD_PLURAL, createFixtures };
