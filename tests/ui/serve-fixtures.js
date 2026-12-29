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
const reset = () => installMockRoutes({ route: async (_pattern, h) => { handler = h; } }, createFixtures());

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
  const pass = async () => sendFile(res, new URL(url).pathname);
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

reset().then(() => server.listen(Number(process.env.PORT || 18000), '0.0.0.0'));
