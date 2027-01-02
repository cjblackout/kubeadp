"""Throwaway Gitea provisioning and seeding for real-mode system tests (J3)."""

from __future__ import annotations

import atexit
import base64
import json
import os
import random
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Dict, List, Optional, Tuple

_SYSTEM_DIR = os.path.normpath(os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from lib.wait import poll_until

_MANIFEST_PATH = os.path.normpath(
    os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "manifests", "gitea.yaml")
)
_DEFAULT_NAMESPACE = "test-git"
_ADMIN_SECRET = "gitea-admin"
_ORG = "mock"
_REPOS = [
    ("repo-a", False),
    ("repo-b", False),
    ("repo-c", False),
    ("repo-d", True),
    ("repo-e", False),
    ("repo-s", False),
]


def git_namespace() -> str:
    return os.environ.get("KUBEADP_TEST_GIT_NAMESPACE") or _DEFAULT_NAMESPACE


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def _kubectl(args: list, input_text: Optional[str] = None, check: bool = True) -> subprocess.CompletedProcess:
    proc = subprocess.run(
        ["kubectl"] + args,
        input=input_text,
        text=True,
        capture_output=True,
    )
    if check and proc.returncode != 0:
        raise RuntimeError("kubectl %s failed (%d): %s" % (" ".join(args), proc.returncode, proc.stderr.strip()))
    return proc


_FORWARDED: Dict[str, str] = {}


def _reachable(base_url: str) -> str:
    """The address under which this process reaches *base_url*. The name of a
    Service exists only inside the cluster: outside, one port-forward serves
    the whole run and ends with it."""
    host = urllib.parse.urlsplit(base_url).hostname or ""
    if not host.endswith(".svc.cluster.local"):
        return base_url
    if base_url not in _FORWARDED:
        try:
            socket.getaddrinfo(host, None)
            _FORWARDED[base_url] = base_url
        except socket.gaierror:
            name, ns = host.split(".")[:2]
            port = _free_port()
            pf = subprocess.Popen(
                ["kubectl", "port-forward", "-n", ns, "svc/" + name,
                 "%d:%d" % (port, urllib.parse.urlsplit(base_url).port or 80)],
                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            atexit.register(pf.terminate)
            _FORWARDED[base_url] = "http://127.0.0.1:%d" % port

            def _up() -> bool:
                with urllib.request.urlopen(_FORWARDED[base_url] + "/api/healthz", timeout=2) as resp:
                    return resp.status == 200
            poll_until(_up, timeout=30.0, interval=0.5, desc="port-forward to " + host)
    return _FORWARDED[base_url]


def _api_request(base_url: str, path: str, auth_header: str, method: str = "GET",
                 body: Optional[Dict[str, Any]] = None) -> Tuple[int, Any]:
    data = json.dumps(body).encode("utf-8") if body is not None else None
    headers = {"Authorization": auth_header, "Accept": "application/json"}
    if data is not None:
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(_reachable(base_url) + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            raw = resp.read().decode("utf-8")
            return resp.status, (json.loads(raw) if raw else {})
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", errors="replace")
        try:
            parsed = json.loads(raw) if raw else {}
        except ValueError:
            parsed = {"raw": raw}
        return e.code, parsed


def _ensure_admin_secret(ns: str) -> Tuple[str, str]:
    proc = _kubectl(["get", "secret", _ADMIN_SECRET, "-n", ns, "-o", "json"], check=False)
    if proc.returncode == 0:
        data = (json.loads(proc.stdout) or {}).get("data") or {}
        if data.get("username") and data.get("password"):
            user = base64.b64decode(data["username"]).decode("utf-8")
            pw = base64.b64decode(data["password"]).decode("utf-8")
            return user, pw

    user = "gitea-admin"
    pw = secrets.token_urlsafe(24)
    secret_obj = {
        "apiVersion": "v1",
        "kind": "Secret",
        "metadata": {"name": _ADMIN_SECRET, "namespace": ns},
        "type": "Opaque",
        "stringData": {"username": user, "password": pw},
    }
    _kubectl(["apply", "-f", "-"], input_text=json.dumps(secret_obj))
    return user, pw


def _ensure_admin_user(ns: str, user: str, pw: str) -> None:
    proc = _kubectl(
        [
            "exec", "-n", ns, "deployment/gitea", "--",
            "gitea", "admin", "user", "create",
            "--username", user,
            "--password", pw,
            "--email", "admin@test.local",
            "--admin",
            "--must-change-password=false",
        ],
        check=False,
    )
    if proc.returncode != 0:
        combined = (proc.stdout + "\n" + proc.stderr).lower()
        if "already exists" not in combined:
            raise RuntimeError("gitea admin user create failed: %s" % proc.stderr.strip())


def _seed_repos(base_url: str, user: str, pw: str) -> None:
    token = base64.b64encode(("%s:%s" % (user, pw)).encode("utf-8")).decode("ascii")
    auth = "Basic " + token

    code, _ = _api_request(base_url, "/api/v1/orgs", auth, method="POST", body={"username": _ORG})
    if code not in (200, 201, 409, 422):
        raise RuntimeError("failed to create org %s: status=%d" % (_ORG, code))

    for repo, private in _REPOS:
        code, _ = _api_request(
            base_url,
            "/api/v1/orgs/%s/repos" % _ORG,
            auth,
            method="POST",
            body={"name": repo, "private": private, "auto_init": False, "default_branch": "main"},
        )
        if code not in (200, 201, 409):
            raise RuntimeError("failed to create repo %s/%s: status=%d" % (_ORG, repo, code))

        readme_main = "repo %s @ HEAD\n" % repo
        code, body = _api_request(base_url, "/api/v1/repos/%s/%s/contents/README.md?ref=main" % (_ORG, repo), auth)
        # an empty repository answers 200 with an empty list instead of 404
        if code == 404 or (code == 200 and not isinstance(body, dict)):
            code, _ = _api_request(
                base_url,
                "/api/v1/repos/%s/%s/contents/README.md" % (_ORG, repo),
                auth,
                method="POST",
                body={
                    "content": base64.b64encode(readme_main.encode("utf-8")).decode("ascii"),
                    "message": "init",
                    "branch": "main",
                },
            )
            if code not in (200, 201):
                raise RuntimeError("failed to seed README.md on %s/main: status=%d" % (repo, code))

        code, _ = _api_request(base_url, "/api/v1/repos/%s/%s/branches/release" % (_ORG, repo), auth)
        if code == 404:
            code, _ = _api_request(
                base_url,
                "/api/v1/repos/%s/%s/branches" % (_ORG, repo),
                auth,
                method="POST",
                body={"new_branch_name": "release", "old_branch_name": "main"},
            )
            if code not in (200, 201, 409):
                raise RuntimeError("failed to create release branch on %s: status=%d" % (repo, code))

    # repo-e's release branch has distinct README content.
    target = "repo repo-e @ release\n"
    code, body = _api_request(base_url, "/api/v1/repos/%s/repo-e/contents/README.md?ref=release" % _ORG, auth)
    if code == 200 and isinstance(body, dict):
        current = base64.b64decode(body.get("content", "")).decode("utf-8", errors="replace")
        if current != target:
            code, _ = _api_request(
                base_url,
                "/api/v1/repos/%s/repo-e/contents/README.md" % _ORG,
                auth,
                method="PUT",
                body={
                    "content": base64.b64encode(target.encode("utf-8")).decode("ascii"),
                    "message": "release readme",
                    "branch": "release",
                    "sha": body.get("sha", ""),
                },
            )
            if code not in (200, 201):
                raise RuntimeError("failed to update repo-e release README.md: status=%d" % code)

    # Seed user-owned j1-proj repository used by the UI fixture's j1-agent.
    code, _ = _api_request(
        base_url,
        "/api/v1/user/repos",
        auth,
        method="POST",
        body={"name": "j1-proj", "private": False, "auto_init": False, "default_branch": "main"},
    )
    if code not in (200, 201, 409):
        raise RuntimeError("failed to create repo %s/j1-proj: status=%d" % (user, code))

    code, body = _api_request(base_url, "/api/v1/repos/%s/j1-proj/contents/README.md?ref=main" % user, auth)
    if code == 404 or (code == 200 and not isinstance(body, dict)):
        code, _ = _api_request(
            base_url,
            "/api/v1/repos/%s/j1-proj/contents/README.md" % user,
            auth,
            method="POST",
            body={
                "content": base64.b64encode(b"repo j1-proj @ HEAD\n").decode("ascii"),
                "message": "init",
                "branch": "main",
            },
        )
        if code not in (200, 201):
            raise RuntimeError("failed to seed README.md on %s/j1-proj/main: status=%d" % (user, code))


def push_readme(base_url: str, creds, org_repo: str, content: str,
                branch: str = "main") -> None:
    """Overwrite README.md on <org_repo>@<branch> with content: the sync and
    re-clone probes push a fresh commit this way before they read the mount."""
    user, pw = creds
    token = base64.b64encode(("%s:%s" % (user, pw)).encode("utf-8")).decode("ascii")
    auth = "Basic " + token
    data = {
        "content": base64.b64encode(content.encode("utf-8")).decode("ascii"),
        "message": "probe push",
        "branch": branch,
    }
    code, body = _api_request(
        base_url, "/api/v1/repos/%s/contents/README.md?ref=%s" % (org_repo, branch), auth)
    if code == 200 and isinstance(body, dict):
        data["sha"] = body.get("sha", "")
        method = "PUT"
    else:
        method = "POST"
    code, _ = _api_request(base_url, "/api/v1/repos/%s/contents/README.md" % org_repo,
                           auth, method=method, body=data)
    if code not in (200, 201):
        raise RuntimeError("failed to push README.md on %s@%s: status=%d" % (org_repo, branch, code))


def push_file(base_url: str, creds, org_repo: str, path: str, content: str,
              branch: str = "main") -> None:
    """Create <path> on <org_repo>@<branch> with content (a fresh file in the
    probe's own repository; overwriting an existing path is not needed)."""
    data = {
        "content": base64.b64encode(content.encode("utf-8")).decode("ascii"),
        "message": "probe push",
        "branch": branch,
    }
    code, _ = _api_request(
        base_url, "/api/v1/repos/%s/contents/%s" % (org_repo, path),
        _auth(creds), method="POST", body=data)
    if code not in (200, 201):
        raise RuntimeError("failed to push %s on %s@%s: status=%d" % (path, org_repo, branch, code))


def _auth(creds) -> str:
    user, pw = creds
    return "Basic " + base64.b64encode(("%s:%s" % (user, pw)).encode("utf-8")).decode("ascii")


def create_repo(base_url: str, creds, org: str, name: str, private: bool = False) -> None:
    """Create <org>/<name> with an auto-initialized default branch, so a
    probe that mutates a repository owns one instead of renaming a shared
    seeded one."""
    code, _ = _api_request(base_url, "/api/v1/orgs/%s/repos" % org, _auth(creds),
                           method="POST",
                           body={"name": name, "private": private, "auto_init": True})
    if code not in (200, 201):
        raise RuntimeError("failed to create repo %s/%s: status=%d" % (org, name, code))


def delete_repo(base_url: str, creds, org_repo: str) -> None:
    """Delete <org_repo> (a probe's own repository, never a seeded one)."""
    code, _ = _api_request(base_url, "/api/v1/repos/%s" % org_repo, _auth(creds),
                           method="DELETE")
    if code not in (200, 204):
        raise RuntimeError("failed to delete repo %s: status=%d" % (org_repo, code))


def rename_repo(base_url: str, creds, org_repo: str, new_name: str) -> None:
    """Rename <org_repo> to <org>/<new_name>; the old URL stops resolving."""
    code, _ = _api_request(base_url, "/api/v1/repos/%s" % org_repo, _auth(creds),
                           method="PATCH", body={"name": new_name})
    if code not in (200, 201):
        raise RuntimeError("failed to rename %s: status=%d" % (org_repo, code))


def create_branch(base_url: str, creds, org_repo: str, branch: str,
                  from_branch: str = "main") -> None:
    """Create <branch> on <org_repo> from <from_branch>."""
    code, _ = _api_request(base_url, "/api/v1/repos/%s/branches" % org_repo, _auth(creds),
                           method="POST",
                           body={"new_branch_name": branch, "old_branch_name": from_branch})
    if code not in (200, 201):
        raise RuntimeError("failed to create branch %s on %s: status=%d"
                           % (branch, org_repo, code))


def delete_branch(base_url: str, creds, org_repo: str, branch: str) -> None:
    """Delete a branch of <org_repo>; a repository pinned to it keeps its
    last worktree while the fetch of the missing ref fails."""
    code, _ = _api_request(base_url, "/api/v1/repos/%s/branches/%s" % (org_repo, branch),
                           _auth(creds), method="DELETE")
    if code not in (200, 204):
        raise RuntimeError("failed to delete branch %s on %s: status=%d"
                           % (branch, org_repo, code))


def list_branches(base_url: str, creds, org_repo: str) -> List[str]:
    """The branch names of <org_repo>, read from the git host (an independent
    source: a branch a run pushed appears here only if the push landed)."""
    code, body = _api_request(base_url, "/api/v1/repos/%s/branches" % org_repo,
                              _auth(creds))
    if code != 200:
        raise RuntimeError("failed to list branches of %s: status=%d"
                           % (org_repo, code))
    return [b.get("name") for b in (body or []) if isinstance(b, dict)]


def ensure_gitea() -> Tuple[str, Optional[Tuple[str, str]]]:
    """Ensure the throwaway Gitea server is running and seeded.

    Returns (base_url, (username, password)) where credentials are None if
    KUBEADP_TEST_GIT_URL is set externally.
    """
    override = os.environ.get("KUBEADP_TEST_GIT_URL", "").strip()
    if override:
        return override.rstrip("/"), None

    ns = git_namespace()
    proc = _kubectl(["get", "deployment", "gitea", "-n", ns], check=False)
    if proc.returncode != 0:
        with open(_MANIFEST_PATH, "r", encoding="utf-8") as f:
            manifest = f.read()
        if ns != _DEFAULT_NAMESPACE:
            manifest = manifest.replace(_DEFAULT_NAMESPACE, ns)
        _kubectl(["apply", "-f", "-"], input_text=manifest)

    _kubectl(["rollout", "status", "deployment/gitea", "-n", ns, "--timeout=180s"])
    user, pw = _ensure_admin_secret(ns)
    _ensure_admin_user(ns, user, pw)

    port = _free_port()
    pf = subprocess.Popen(
        ["kubectl", "port-forward", "-n", ns, "svc/gitea", "%d:3000" % port],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    try:
        local_url = "http://127.0.0.1:%d" % port

        def _gitea_healthy() -> bool:
            with urllib.request.urlopen(local_url + "/api/healthz", timeout=2) as resp:
                return resp.status == 200

        try:
            poll_until(_gitea_healthy, timeout=30.0, interval=0.5, desc="gitea port-forward healthz")
        except TimeoutError as exc:
            raise RuntimeError("timed out waiting for gitea port-forward") from exc
        _seed_repos(local_url, user, pw)
    finally:
        pf.terminate()
        try:
            pf.wait(timeout=5)
        except subprocess.TimeoutExpired:
            pf.kill()

    return "http://gitea.%s.svc.cluster.local:3000" % ns, (user, pw)


def ensure_git_secret(run_namespace: str, secret_name: str, creds: Optional[Tuple[str, str]]) -> None:
    """Create or update a username/password Secret in run_namespace for private repo access."""
    if creds is None:
        return
    user, pw = creds
    secret_obj = {
        "apiVersion": "v1",
        "kind": "Secret",
        "metadata": {"name": secret_name, "namespace": run_namespace},
        "type": "Opaque",
        "stringData": {"username": user, "password": pw},
    }
    _kubectl(["apply", "-f", "-"], input_text=json.dumps(secret_obj))


_REPO_LEGACY = "repo-heavy"
_REPO_LEGACY_TAG = "v1.0"
# A repository that is large and long by the measure of the seeded ones: a
# payload of 64 MiB and hundreds of commits (the seeded repos have ~two).
_REPO_LEGACY_PAYLOAD_MIB = 64  # size of the payload file
_REPO_LEGACY_COMMITS = 300     # count.txt ticks this many times


def _git(dirname: str, config: str, *args: str) -> None:
    env = dict(os.environ)
    env.update(GIT_TERMINAL_PROMPT="0", GIT_CONFIG_GLOBAL=config)
    proc = subprocess.run(["git", "-C", dirname] + list(args), env=env, text=True, capture_output=True)
    if proc.returncode != 0:
        raise RuntimeError("git %s failed (%d): %s" % (args[0], proc.returncode, proc.stderr.strip()))


def _git_available() -> bool:
    try:
        return subprocess.run(["git", "--version"], capture_output=True).returncode == 0
    except Exception:
        return False


def ensure_repo_legacy(base_url: str, creds) -> str:
    """Seed (or reuse) org mock/repo-heavy: a repository with a submodule (-> the
    seeded mock/repo-s), a large deterministic payload file and a long history,
    tagged _REPO_LEGACY_TAG. Built with a local git client and pushed over the
    in-cluster Git server URL *base_url* that the world/environment provided
    (the REST contents API cannot make a gitlink, a big blob or a long
    history). Returns the clone URL of the Service.
    """
    user, pw = creds
    token = base64.b64encode(("%s:%s" % (user, pw)).encode("utf-8")).decode("ascii")
    auth = "Basic " + token
    if not _git_available():
        raise RuntimeError("ensure_repo_legacy needs a local git client, none found")

    # Reuse an already-seeded repository: a few checks before the local
    # rebuild (which is slow), so repeated case runs do not rebuild it.
    code, _ = _api_request(base_url, "/api/v1/repos/%s/%s/tags/%s"
                           % (_ORG, _REPO_LEGACY, _REPO_LEGACY_TAG), auth)
    if code == 200:
        return "%s/%s/%s.git" % (base_url, _ORG, _REPO_LEGACY)
    code, _ = _api_request(base_url, "/api/v1/orgs/%s/repos" % _ORG, auth, method="POST",
                           body={"name": _REPO_LEGACY, "private": False,
                                 "auto_init": False, "default_branch": "main"})
    if code not in (200, 201, 409):
        raise RuntimeError("failed to create repo %s/%s: status=%d"
                           % (_ORG, _REPO_LEGACY, code))

    work = tempfile.mkdtemp(prefix="repleg-")
    try:
        repo = os.path.join(work, "repo")
        os.makedirs(repo)
        # One configuration file for git and the git of its submodules. The
        # repository keeps the address of the Service; the transfer uses the
        # address that this process reaches.
        config = os.path.join(work, "gitconfig")
        with open(config, "w", encoding="utf-8") as f:
            f.write('[user]\n\tname = gitea-admin\n\temail = admin@test.local\n'
                    '[http]\n\textraHeader = "Authorization: %s"\n' % auth)
            if _reachable(base_url) != base_url:
                f.write('[url "%s/"]\n\tinsteadOf = "%s/"\n' % (_reachable(base_url), base_url))
        _git(repo, config, "init", "-b", "main")
        # long history: count.txt ticks each turn
        for i in range(_REPO_LEGACY_COMMITS):
            with open(os.path.join(repo, "count.txt"), "w", encoding="utf-8") as f:
                f.write("%d\n" % i)
            _git(repo, config, "add", "count.txt")
            _git(repo, config, "commit", "-qm", "commit %d" % i)
        # large file: does not compress, the same in every run
        with open(os.path.join(repo, "payload.bin"), "wb") as f:
            f.write(random.Random(0).randbytes(_REPO_LEGACY_PAYLOAD_MIB << 20))
        _git(repo, config, "add", "payload.bin")
        _git(repo, config, "commit", "-qm", "add the large payload")
        # submodule -> the seeded repo-s; base_url is already the svc URL, so
        # .gitmodules points at the service URL (what repo-sync will use)
        _git(repo, config, "submodule", "add", "%s/%s/repo-s.git" % (base_url, _ORG),
             "vendor/lib")
        _git(repo, config, "commit", "-qm", "add the submodule")
        _git(repo, config, "tag", "-a", _REPO_LEGACY_TAG, "-m", _REPO_LEGACY_TAG)
        _git(repo, config, "push", "%s/%s/%s.git" % (base_url, _ORG, _REPO_LEGACY),
             "main:main", "--tags")
    finally:
        shutil.rmtree(work, ignore_errors=True)
    return "%s/%s/%s.git" % (base_url, _ORG, _REPO_LEGACY)
