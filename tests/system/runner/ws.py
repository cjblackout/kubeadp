"""Minimal RFC 6455 WebSocket client (stdlib only) for the system suite.

Talks to the kubeadp server's session terminal subresource
(``GET /api/v1/namespaces/{ns}/agentsessions/{name}/terminal``): the server
bridges binary frames (terminal output and keystrokes) and text frames
(state, resize, error) to the orchestrator's session attach endpoint.

The load journey (J17) keeps several terminals open at once — one with write
access and one slow reader — and the session journeys may reuse this module.

Frames are small (state JSON, PTY chunks), so fragmentation is answered by
reading on (fin==0 continuation frames are skipped, their payload dropped);
that is enough for a test client and keeps the parser simple.
"""

from __future__ import annotations

import base64
import hashlib
import os
import socket
import ssl
import struct
import urllib.parse

_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"


class WsError(Exception):
    """The handshake failed or the connection broke mid-frame."""


def connect(path: str, base: str = "", token: str = "",
            timeout_s: float = 10.0) -> "WsClient":
    """Open a WebSocket to ``<base><path>`` and complete the RFC 6455
    handshake. ``base``/``token`` default to KUBEADP_API_BASE and
    KUBEADP_API_TOKEN (the same endpoints the REST client uses). Raises
    WsError with the server's answer when the upgrade is refused."""
    base = base or os.environ.get("KUBEADP_API_BASE", "")
    token = token if token else os.environ.get("KUBEADP_API_TOKEN", "")
    if not base:
        raise WsError("no KUBEADP_API_BASE: a WebSocket needs the server address")
    u = urllib.parse.urlsplit(base if "://" in base else "http://" + base)
    secure = u.scheme == "https"
    host = u.hostname or "127.0.0.1"
    port = u.port or (443 if secure else 80)
    sock = socket.create_connection((host, port), timeout=timeout_s)
    if secure:
        ctx = ssl.create_default_context()
        ctx.check_hostname = False
        ctx.verify_mode = ssl.CERT_NONE
        sock = ctx.wrap_socket(sock, server_hostname=host)
    key = base64.b64encode(os.urandom(16)).decode()
    req = ("GET %s HTTP/1.1\r\nHost: %s:%s\r\nUpgrade: websocket\r\n"
           "Connection: Upgrade\r\nSec-WebSocket-Key: %s\r\n"
           "Sec-WebSocket-Version: 13\r\n" % (path, host, port, key))
    if token:
        req += "Authorization: Bearer %s\r\n" % token
    req += "\r\n"
    sock.sendall(req.encode("utf-8"))
    rfile = sock.makefile("rb")
    status_line = rfile.readline().decode("latin-1").strip()
    headers = {}
    while True:
        line = rfile.readline().decode("latin-1").strip()
        if not line:
            break
        k, _, v = line.partition(":")
        headers[k.strip().lower()] = v.strip()
    parts = status_line.split()
    code = int(parts[1]) if len(parts) > 1 else 0
    if code != 101:
        detail = b""
        try:
            detail = rfile.read(400)
        except Exception:  # noqa: BLE001
            pass
        sock.close()
        raise WsError("terminal handshake answered %s%s" % (
            status_line, (": " + detail.decode("utf-8", "replace")) if detail else ""))
    want = base64.b64encode(hashlib.sha1((key + _GUID).encode()).digest()).decode()
    if headers.get("sec-websocket-accept") != want:
        sock.close()
        raise WsError("terminal handshake: bad Sec-WebSocket-Accept")
    return WsClient(sock, rfile)


class WsClient:
    """One open WebSocket. recv() returns ``(opcode, payload)`` with the RFC
    6455 opcodes (0x1 text, 0x2 binary, 0x8 close); pings are answered
    automatically, pongs are swallowed."""

    def __init__(self, sock: socket.socket, rfile) -> None:
        self._sock = sock
        self._rfile = rfile
        self._closed = False

    def recv(self, timeout_s: float = 10.0) -> tuple:
        self._sock.settimeout(timeout_s)
        while True:
            head = self._rbytes(2)
            fin = head[0] & 0x80
            opcode = head[0] & 0x0F
            masked = head[1] & 0x80
            length = head[1] & 0x7F
            if length == 126:
                length = struct.unpack(">H", self._rbytes(2))[0]
            elif length == 127:
                length = struct.unpack(">Q", self._rbytes(8))[0]
            mask = self._rbytes(4) if masked else None
            payload = self._rbytes(length) if length else b""
            if mask:
                payload = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
            if opcode == 0x9:  # ping: answer pong, keep reading
                self._send(0xA, payload)
                continue
            if opcode == 0xA:  # pong: nothing to do
                continue
            if not fin:  # continuation of a fragmented message
                continue
            return opcode, payload

    def send_text(self, text: str) -> None:
        self._send(0x1, text.encode("utf-8"))

    def send_binary(self, data: bytes) -> None:
        self._send(0x2, data)

    def close(self) -> None:
        if self._closed:
            return
        self._closed = True
        try:
            self._send(0x8, b"")
        except Exception:  # noqa: BLE001
            pass
        try:
            self._sock.close()
        except Exception:  # noqa: BLE001
            pass

    def _rbytes(self, n: int) -> bytes:
        buf = b""
        while len(buf) < n:
            chunk = self._rfile.read(n - len(buf))
            if not chunk:
                raise WsError("terminal closed by the peer")
            buf += chunk
        return buf

    def _send(self, opcode: int, payload: bytes) -> None:
        if self._closed:
            raise WsError("terminal is closed")
        mask = os.urandom(4)
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        head = bytearray([0x80 | opcode])
        n = len(payload)
        if n < 126:
            head.append(0x80 | n)
        elif n <= 0xFFFF:
            head.append(0x80 | 126)
            head += struct.pack(">H", n)
        else:
            head.append(0x80 | 127)
            head += struct.pack(">Q", n)
        self._sock.sendall(bytes(head) + mask + masked)
