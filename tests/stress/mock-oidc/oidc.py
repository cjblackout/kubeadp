#!/usr/bin/env python3
"""An OpenID Connect provider for one test client: discovery, keys and tokens."""

import base64
import hashlib
import json
import os
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ISSUER = os.environ["ISSUER"]
CLIENT_ID = os.environ["CLIENT_ID"]
with open(os.path.join(os.path.dirname(__file__), "key.json"), encoding="utf-8") as f:
    KEY = {name: int(value, 16) for name, value in json.load(f).items()}
SIZE = (KEY["n"].bit_length() + 7) // 8
# The DER prefix of a SHA-256 digest in a PKCS #1 v1.5 signature.
SHA256_PREFIX = bytes.fromhex("3031300d060960864801650304020105000420")


def b64(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def number(value):
    return b64(value.to_bytes((value.bit_length() + 7) // 8, "big"))


def sign(claims):
    head = b64(json.dumps({"alg": "RS256", "typ": "JWT", "kid": "stress"}).encode())
    body = f"{head}.{b64(json.dumps(claims).encode())}"
    digest = SHA256_PREFIX + hashlib.sha256(body.encode()).digest()
    block = b"\x00\x01" + b"\xff" * (SIZE - len(digest) - 3) + b"\x00" + digest
    signature = pow(int.from_bytes(block, "big"), KEY["d"], KEY["n"])
    return f"{body}.{b64(signature.to_bytes(SIZE, 'big'))}"


class Handler(BaseHTTPRequestHandler):
    def answer(self, body, status=200):
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/.well-known/openid-configuration":
            self.answer({
                "issuer": ISSUER,
                "authorization_endpoint": f"{ISSUER}/authorize",
                "token_endpoint": f"{ISSUER}/token",
                "jwks_uri": f"{ISSUER}/keys",
                "response_types_supported": ["code"],
                "subject_types_supported": ["public"],
                "id_token_signing_alg_values_supported": ["RS256"],
            })
        elif self.path == "/keys":
            self.answer({"keys": [{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "stress",
                                   "n": number(KEY["n"]), "e": number(KEY["e"])}]})
        else:
            self.answer({"error": "not_found"}, 404)

    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if self.path != "/token":
            self.answer({"error": "not_found"}, 404)
            return
        now = int(time.time())
        self.answer({"token_type": "Bearer", "expires_in": 600, "access_token": "none", "id_token": sign({
            "iss": ISSUER, "aud": CLIENT_ID, "sub": "stress-user", "preferred_username": "stress-user",
            "groups": ["stress-admins"], "iat": now, "exp": now + 600})})

    def log_message(self, *args):
        pass


ThreadingHTTPServer(("", 8080), Handler).serve_forever()
