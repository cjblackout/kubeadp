#!/usr/bin/env python3
# Lightweight strict HTTP client for the kubeadp-agent worker API (test helper).
#
# Replaces the old curl + jq helper `worker-cli.sh`. It talks directly to the
# worker daemon HTTP API (/api/v1/...) with the operator bearer token
# (AGENT_RUN_TOKEN) so the black-box suite keeps verifying the worker API.
#
# Unlike the bash helper it is faithful to the worker-plane client contract:
#   - it renders CommandOutput from stdout_lines / stderr_lines / data /
#     exit_code (the bash helper read the non-existent `stdout`/`stderr`
#     fields and so printed nothing);
#   - unknown and invalid options are hard errors, never silently ignored;
#   - error, debug (AGENT_RUN_DEBUG) and --json error output match the
#     deleted `kubeadp-cli` worker client, and exit codes follow it.
#
# The suite invokes it exactly as it invoked worker-cli.sh:
#   worker_cli.py --remote <URL> [--json] <verb> [args...]

import json
import os
import re
import socket
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime, timezone

API_PREFIX = "/api/v1"

VERSION = "kubeadp-cli (worker test helper)"


class Ctx:
    def __init__(self):
        self.remote = ""
        self.base = ""
        self.json_mode = False
        self.yes_mode = False
        self.token = os.environ.get("AGENT_RUN_TOKEN") or ""
        self.debug = os.environ.get("AGENT_RUN_DEBUG") or ""

    @property
    def debug_on(self):
        d = self.debug
        return bool(d) and d != "0"


ctx = Ctx()


# ---------------------------------------------------------------------------
# URL encoding (per byte, matching the deleted client exactly).
# ---------------------------------------------------------------------------
def urlencode(value):
    out = []
    for b in value.encode("utf-8"):
        if (
            (0x41 <= b <= 0x5A)
            or (0x61 <= b <= 0x7A)
            or (0x30 <= b <= 0x39)
            or chr(b) in "-_.~"
        ):
            out.append(chr(b))
        else:
            out.append("%%%02X" % b)
    return "".join(out)


def job_url(job_id, subpath=""):
    return "{}{}/jobs/{}{}".format(ctx.base, API_PREFIX, urlencode(job_id), subpath)


def normalize_base_url(base):
    base = base.strip() if base else ""
    if not base:
        return ""
    return base.rstrip("/")


# ---------------------------------------------------------------------------
# Output helpers.
# ---------------------------------------------------------------------------
def write_stdout(data):
    if isinstance(data, str):
        data = data.encode("utf-8", "surrogateescape")
    try:
        sys.stdout.buffer.write(data)
        sys.stdout.buffer.flush()
    except BrokenPipeError:
        sys.exit(0)


def fatal(message, json_mode=None):
    if json_mode is None:
        json_mode = ctx.json_mode
    sys.stderr.write("Error: %s\n" % message)
    if json_mode:
        sys.stderr.write(json.dumps({"error": message, "code": "internal"}) + "\n")
    sys.exit(1)


def body_error_message(raw, url):
    try:
        obj = json.loads(raw.decode("utf-8"))
    except Exception:
        obj = None
    if isinstance(obj, dict):
        for key in ("error", "message"):
            val = obj.get(key)
            if isinstance(val, str) and val:
                return val
    text = raw.decode("utf-8", "replace").strip()
    if text:
        return text
    return "worker API request to %s failed" % url


def body_error_code(raw):
    try:
        obj = json.loads(raw.decode("utf-8"))
    except Exception:
        return None
    if isinstance(obj, dict):
        val = obj.get("code")
        if isinstance(val, str) and val:
            return val
    return None


class TransportError(Exception):
    pass


# ---------------------------------------------------------------------------
# HTTP.
# ---------------------------------------------------------------------------
def raw_request(method, url, body=None, long_timeout=False, headers=None):
    req = urllib.request.Request(url, method=method)
    if ctx.token:
        req.add_header("Authorization", "Bearer %s" % ctx.token)
    for key, value in (headers or {}).items():
        req.add_header(key, value)
    data = None
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        req.add_header("Content-Type", "application/json")
    timeout = 120.0 if long_timeout else 30.0
    try:
        with urllib.request.urlopen(req, data=data, timeout=timeout) as resp:
            return resp.status, resp.headers, resp.read()
    except urllib.error.HTTPError as err:
        return err.code, err.headers, err.read()
    except urllib.error.URLError as err:
        raise TransportError(reason_text(err.reason))
    except socket.timeout:
        raise TransportError("connection timed out")
    except OSError as err:
        raise TransportError(str(err))


def reason_text(reason):
    if isinstance(reason, Exception):
        return str(reason)
    return str(reason)


def http_error(url, status, headers, raw, json_mode=False):
    message = body_error_message(raw, url)
    sys.stderr.write("Error: %s\n" % message)
    if json_mode:
        code = body_error_code(raw) or "internal"
        sys.stderr.write(json.dumps({"error": message, "code": code}) + "\n")
    elif ctx.debug_on:
        code = body_error_code(raw) or "internal"
        sys.stderr.write(
            "kubeadp-cli: HTTP %s (code %s): %s\n" % (status, code, message)
        )
    sys.exit(1)


def transport_error(url, reason, json_mode=False):
    message = "cannot reach worker API at %s: %s" % (url, reason)
    sys.stderr.write("Error: %s\n" % message)
    if json_mode:
        sys.stderr.write(json.dumps({"error": message, "code": "internal"}) + "\n")
    sys.exit(1)


def command_output(obj):
    return {
        "stdout_lines": obj.get("stdout_lines") or [],
        "stderr_lines": obj.get("stderr_lines") or [],
        "exit_code": int(obj.get("exit_code") or 0),
        "data": obj.get("data"),
    }


def call(method, path, body=None, json_mode=False, long_timeout=False):
    url = ctx.base + API_PREFIX + path
    try:
        status, headers, raw = raw_request(
            method, url, body=body, long_timeout=long_timeout
        )
    except TransportError as err:
        transport_error(url, err.args[0], json_mode)
    if status >= 400:
        http_error(url, status, headers, raw, json_mode)
    try:
        obj = json.loads(raw.decode("utf-8"))
    except Exception:
        fatal("invalid JSON in response from worker API at %s" % url, json_mode)
    return command_output(obj)


def render_exit(output):
    for line in output["stdout_lines"]:
        sys.stdout.write(line + "\n")
    sys.stdout.flush()
    for line in output["stderr_lines"]:
        sys.stderr.write(line + "\n")
    sys.stderr.flush()
    sys.exit(output["exit_code"])


def exit_output(output, json_mode=False):
    if json_mode:
        data = output["data"] if output["data"] is not None else {}
        sys.stdout.write(json.dumps(data, indent=2) + "\n")
        sys.stdout.flush()
        sys.exit(output["exit_code"])
    render_exit(output)


def raw_to_stdout(url, method="GET"):
    try:
        status, headers, raw = raw_request(method, url)
    except TransportError as err:
        transport_error(url, err.args[0], False)
    if status >= 400:
        sys.stderr.write("Error: %s\n" % body_error_message(raw, url))
        sys.exit(1)
    write_stdout(raw)
    note = headers.get("X-Agent-Run-Diff-Worktree-Note")
    if note:
        sys.stderr.write(note + "\n")
        sys.stderr.flush()
    sys.exit(0)


# ---------------------------------------------------------------------------
# Quota rendering (ported from the deleted client's render_unified_quota).
# ---------------------------------------------------------------------------
WINDOW_NAMES = {
    "five_hour": "Five Hour Limit Remaining",
    "weekly": "Weekly Limit Remaining",
    "weekly_opus": "Weekly Opus Limit Remaining",
    "weekly_sonnet": "Weekly Sonnet Limit Remaining",
    "weekly_oauth_apps": "Weekly OAuth Apps Remaining",
    "extra_usage": "Extra Usage Remaining",
    "requests_per_minute": "Requests/min",
    "tokens_per_minute": "Tokens/min",
    "budget": "Budget",
}


def format_percent(pct):
    if abs(pct - round(pct)) < 0.05:
        return "%d%%" % round(pct)
    return "%.1f%%" % pct


def parse_utc(ts):
    try:
        return datetime.fromisoformat(ts.replace("Z", "+00:00")).astimezone(timezone.utc)
    except Exception:
        return None


def format_human_until(resets_at, now):
    dt = parse_utc(resets_at)
    if dt is None:
        return "-"
    secs = int((dt - now).total_seconds())
    if secs <= 0:
        return "unknown"
    days = secs // 86400
    hours = (secs % 86400) // 3600
    mins = (secs % 3600) // 60
    if days > 0:
        return "%dd %dh" % (days, hours)
    if hours > 0:
        return "%dh %dm" % (hours, mins)
    if secs < 60:
        return "%ds" % secs
    return "%dm" % mins


def is_reset_passed(resets_at, now):
    dt = parse_utc(resets_at)
    return dt is not None and dt <= now


def format_age(fetched_at, now):
    dt = parse_utc(fetched_at)
    if dt is None:
        return "unknown"
    secs = max(int((now - dt).total_seconds()), 0)
    days = secs // 86400
    hours = (secs % 86400) // 3600
    mins = (secs % 3600) // 60
    if days > 0:
        return "%dd %dh ago" % (days, hours)
    if hours > 0:
        return "%dh %dm ago" % (hours, mins)
    if mins > 0:
        return "%dm ago" % mins
    return "%ds ago" % secs


def weekly_pace(used_percent, resets_at, now):
    reset = parse_utc(resets_at)
    if reset is None:
        return None
    secs = max(int((reset - now).total_seconds()), 0)
    d = secs // 86400
    window_day = min(max(7 - d, 1), 7)
    allowed_used = min(window_day * 100.0 / 7.0, 100.0)
    return {
        "window_day": window_day,
        "allowed_used": allowed_used,
        "over_pace": used_percent >= allowed_used,
    }


def build_quota_output(obj, raw):
    output = {
        "stdout_lines": [],
        "stderr_lines": [],
        "exit_code": 0,
        "data": raw,
    }
    snapshots = obj.get("snapshots") or []
    decision = obj.get("decision")
    rows = []
    notes = []
    for snap in snapshots:
        engine = snap.get("engine") or ""
        fetched_at = snap.get("fetched_at") or ""
        age = format_age(fetched_at or "", datetime.now(timezone.utc))
        provider = snap.get("provider")
        for w in snap.get("windows") or []:
            group = w.get("group") or ""
            if engine != "antigravity":
                if provider:
                    group = "%s/%s" % (provider, group)
                elif group in ("account", "default"):
                    group = "%s/%s" % (engine, group)
            rows.append(
                {
                    "group": group,
                    "limit": WINDOW_NAMES.get(w.get("name") or "", w.get("name") or ""),
                    "remaining_percent": float(w.get("remaining_percent") or 0.0),
                    "used_percent": float(w.get("used_percent") or 0.0),
                    "expired": is_reset_passed(w.get("resets_at") or "", datetime.now(timezone.utc)),
                    "resets_at": w.get("resets_at") or "",
                    "age": age,
                    "is_weekly": (w.get("name") or "") == "weekly",
                }
            )
        if engine != "antigravity":
            note = "%s (%s, via %s)" % (
                provider or engine,
                snap.get("source"),
                snap.get("via"),
            )
            if snap.get("note"):
                note += ": %s" % snap["note"]
            notes.append(note)

    if not rows:
        output["stdout_lines"].append("no cached snapshot; run with --fresh")
    else:
        group_w = max([len(r["group"]) for r in rows] + [len("GROUP")])
        limit_w = max([len(r["limit"]) for r in rows] + [len("LIMIT")])
        output["stdout_lines"].append(
            "%-*s  %-*s  %9s  %20s  %7s  %10s"
            % (group_w, "GROUP", limit_w, "LIMIT", "REMAINING", "RESETS (UTC)", "IN", "AGE")
        )
        now = datetime.now(timezone.utc)
        for r in rows:
            remaining = "unknown" if r["expired"] else format_percent(r["remaining_percent"])
            output["stdout_lines"].append(
                "%-*s  %-*s  %9s  %20s  %7s  %10s"
                % (
                    group_w,
                    r["group"],
                    limit_w,
                    r["limit"],
                    remaining,
                    r["resets_at"],
                    format_human_until(r["resets_at"], now),
                    r["age"],
                )
            )
        for r in rows:
            if r["is_weekly"]:
                pace = weekly_pace(r["used_percent"], r["resets_at"], now)
                if r["expired"]:
                    output["stdout_lines"].append(
                        "pacing: %s weekly: unknown (reset time %s has passed; run refresh)"
                        % (r["group"], r["resets_at"])
                    )
                elif pace:
                    verdict = "OVER PACE" if pace["over_pace"] else "within pace"
                    output["stdout_lines"].append(
                        "pacing: %s weekly: used %d%%, day %d of 7, allowance %.1f%% -> %s"
                        % (
                            r["group"],
                            round(r["used_percent"]),
                            pace["window_day"],
                            pace["allowed_used"],
                            verdict,
                        )
                    )
        for r in rows:
            if not r["expired"] and r["remaining_percent"] <= 10.0:
                output["stderr_lines"].append(
                    "warning: %s %s is at %s (resets %s)"
                    % (
                        r["group"],
                        r["limit"],
                        format_percent(r["remaining_percent"]),
                        r["resets_at"],
                    )
                )
        for r in rows:
            if r["is_weekly"] and not r["expired"]:
                pace = weekly_pace(r["used_percent"], r["resets_at"], now)
                if pace and pace["over_pace"]:
                    output["stderr_lines"].append(
                        "warning: %s weekly quota is over its daily pace (used %d%%, allowance %.1f%% on day %d of 7): delegate to a Qwen task instead"
                        % (
                            r["group"],
                            round(r["used_percent"]),
                            pace["allowed_used"],
                            pace["window_day"],
                        )
                    )

    for note in notes:
        output["stdout_lines"].append("source: %s" % note)

    if decision is not None:
        mode = decision.get("mode") or ""
        line = "decision: mode=%s, can_use=%.1f%%, allowed=%s" % (
            mode,
            float(decision.get("can_use_percent") or 0.0),
            decision.get("allowed"),
        )
        reasons = decision.get("reasons") or []
        if reasons:
            line += " (%s)" % "; ".join(reasons)
        output["stdout_lines"].append(line)

    return output


# ---------------------------------------------------------------------------
# Diff / export query builders.
# ---------------------------------------------------------------------------
def diff_query(only, exclude, base, stat):
    parts = []
    if base:
        parts.append("base=true")
    if stat:
        parts.append("stat=true")
    for p in only:
        parts.append("only=%s" % urlencode(p))
    for p in exclude:
        parts.append("exclude=%s" % urlencode(p))
    qs = "&".join(parts)
    return ("?%s" % qs) if qs else ""


def export_query(fmt, message, only, exclude, allow_large):
    parts = ["format=%s" % urlencode(fmt)]
    if message is not None and message != "":
        parts.append("message=%s" % urlencode(message))
    for p in only:
        parts.append("only=%s" % urlencode(p))
    for p in exclude:
        parts.append("exclude=%s" % urlencode(p))
    if allow_large:
        parts.append("allow_large=true")
    return "?" + "&".join(parts)


def human_size(n):
    n = float(n)
    for unit in ("B", "KiB", "MiB", "GiB", "TiB"):
        if n < 1024 or unit == "TiB":
            if unit == "B":
                return "%d B" % int(n)
            return "%.1f %s" % (n, unit)
        n /= 1024.0
    return "%.1f TiB" % n


# ---------------------------------------------------------------------------
# Tail (client-side log polling; raw text, ignores --json).
# ---------------------------------------------------------------------------
TAIL_LOG_WAIT_RETRIES = 20
TAIL_LOG_WAIT_INTERVAL = 0.1
TAIL_POLL_INTERVAL = 0.15


def tail_status_check_due(poll_count):
    return poll_count == 1 or poll_count % 7 == 0


def read_log(url):
    try:
        status, headers, raw = raw_request("GET", url)
    except TransportError as err:
        transport_error(url, err.args[0], False)
    if status == 404:
        return ("missing", body_error_message(raw, url))
    if status >= 400:
        http_error(url, status, headers, raw, False)
    try:
        new_pos = int(headers.get("Agent-Run-Log-Offset") or "0")
    except ValueError:
        new_pos = 0
    return ("bytes", raw, new_pos)


def cmd_tail(job_id, timeout):
    deadline = parse_deadline(timeout)
    # 1. Resolve the job (surfaces a 404 with the server's message).
    status = call("GET", "/jobs/%s" % urlencode(job_id), json_mode=False)
    # 2. Wait for the log to appear.
    pos = 0
    retries = 0
    while True:
        kind = read_log(
            "%s%s/jobs/%s/log?offset=%d" % (ctx.base, API_PREFIX, urlencode(job_id), pos)
        )
        if kind[0] == "bytes":
            write_stdout(kind[1])
            pos = kind[2]
            break
        retries += 1
        if retries >= TAIL_LOG_WAIT_RETRIES:
            fatal(kind[1], False)
        if deadline and time.time() >= deadline:
            sys.stderr.write(
                "\nTimed out waiting for the job to finish: job still running (exit code 3).\n"
            )
            sys.stderr.flush()
            sys.exit(3)
        time.sleep(TAIL_LOG_WAIT_INTERVAL)
    # 3. Poll for new bytes; check status on the local tail cadence.
    poll_count = 0
    while True:
        kind = read_log(
            "%s%s/jobs/%s/log?offset=%d" % (ctx.base, API_PREFIX, urlencode(job_id), pos)
        )
        if kind[0] == "bytes":
            write_stdout(kind[1])
            pos = kind[2]
        poll_count += 1
        deadline_reached = bool(deadline) and time.time() >= deadline
        if tail_status_check_due(poll_count) or deadline_reached:
            status_output = call("GET", "/jobs/%s" % urlencode(job_id), json_mode=False)
            status_str = (status_output["data"] or {}).get("status")
            if isinstance(status_str, str) and status_str != "running":
                kind2 = read_log(
                    "%s%s/jobs/%s/log?offset=%d"
                    % (ctx.base, API_PREFIX, urlencode(job_id), pos)
                )
                if kind2[0] == "bytes":
                    write_stdout(kind2[1])
                sys.stderr.write(
                    "\n[Job %s transitioned to terminal state: %s]\n" % (job_id, status_str)
                )
                sys.stderr.flush()
                sys.exit(0 if status_str == "done" else 2)
            if deadline:
                if time.time() >= deadline:
                    sys.stderr.write(
                        "\nTimed out waiting for the job to finish: job still running (exit code 3).\n"
                    )
                    sys.stderr.flush()
                    sys.exit(3)
        time.sleep(TAIL_POLL_INTERVAL)


def parse_deadline(timeout):
    if not timeout:
        return None
    dur = parse_duration(timeout)
    return time.time() + dur


def parse_duration(text):
    m = re.fullmatch(r"(\d+(?:\.\d+)?)(ms|s|m|h)?", text.strip())
    if not m:
        fatal("invalid duration '%s'" % text, ctx.json_mode)
    value = float(m.group(1))
    unit = m.group(2) or "s"
    mult = {"ms": 0.001, "s": 1.0, "m": 60.0, "h": 3600.0}[unit]
    return value * mult


# ---------------------------------------------------------------------------
# Watch (SSE consumer).
# ---------------------------------------------------------------------------
def cmd_watch(job_id, timeout):
    deadline = parse_deadline(timeout)
    url = "%s%s/jobs/%s/events" % (ctx.base, API_PREFIX, urlencode(job_id))
    try:
        status, headers, raw = raw_request("GET", url)
    except TransportError as err:
        transport_error(url, err.args[0], False)
    if status != 200:
        http_error(url, status, headers, raw, False)
    content_type = headers.get("Content-Type") or ""
    if not content_type.startswith("text/event-stream"):
        sys.stderr.write(
            "watch: the server did not open an events stream for the job "
            "(content-type: '%s'); the job may be unknown\n" % content_type
        )
        sys.exit(1)

    stream = WatchStream(url)
    last_printed = None
    while True:
        if deadline and time.time() >= deadline:
            sys.stderr.write(
                "Timed out waiting for the job to finish: job still running (exit code 3).\n"
            )
            sys.stderr.flush()
            sys.exit(3)
        event = stream.next_event()
        if event is None:
            # stream closed before an `end` event
            sys.stderr.write(
                "watch: the connection to the job-event stream was closed before the "
                "job reached a terminal state -- the job status is unknown\n"
            )
            sys.stderr.flush()
            sys.exit(1)
        name, data = event
        if name == "log":
            write_stdout(data.get("text") or "")
        elif name == "status":
            s = data.get("status")
            if isinstance(s, str):
                sys.stderr.write("status: %s\n" % s)
                sys.stderr.flush()
                last_printed = s
        elif name == "end":
            s = data.get("status")
            if isinstance(s, str) and s != last_printed:
                sys.stderr.write("status: %s\n" % s)
                sys.stderr.flush()
            sys.exit(0 if s == "done" else 2)


class WatchStream:
    """Reads and parses the SSE body incrementally on one connection."""

    def __init__(self, url):
        self.req = urllib.request.Request(url, method="GET")
        if ctx.token:
            self.req.add_header("Authorization", "Bearer %s" % ctx.token)
        self.resp = urllib.request.urlopen(self.req, timeout=0.5)
        self.buf = b""

    def next_event(self):
        # Returns (name, data) for one complete SSE event, or None on EOF.
        while True:
            terminator = self.buf.find(b"\n\n")
            if terminator == -1:
                line = self._readline()
                if line is None:
                    if self.buf.strip() == b"":
                        return None
                    # partial trailing data: drop it
                    return None
                self.buf += line
                continue
            block = self.buf[:terminator].decode("utf-8", "replace")
            self.buf = self.buf[terminator + 2:]
            event = self._parse_block(block)
            if event is not None:
                return event
            # a keepalive/empty block: keep reading

    def _readline(self):
        idx = self.buf.find(b"\n")
        if idx != -1:
            line = self.buf[: idx + 1]
            self.buf = self.buf[idx + 1 :]
            return line
        try:
            chunk = self.resp.read(1)
        except socket.timeout:
            return b""
        except Exception:
            return None
        if chunk == b"":
            return None
        # accumulate until newline
        while chunk and not chunk.endswith(b"\n"):
            try:
                nxt = self.resp.read(256)
            except socket.timeout:
                nxt = b""
            except Exception:
                nxt = b""
            if not nxt:
                break
            chunk += nxt
        return chunk

    def _parse_block(self, block):
        name = None
        data = None
        for line in block.split("\n"):
            if line.startswith(":"):
                continue
            if ":" in line:
                field, _, value = line.partition(":")
                field = field.strip()
                value = value.strip()
                if field == "event":
                    name = value
                elif field == "data":
                    data = value
        if name is None or data is None:
            return None
        try:
            return (name, json.loads(data))
        except Exception:
            return None


# ---------------------------------------------------------------------------
# Body builders (mirror the deleted client's arg structs, snake_case; omit
# unset fields).
# ---------------------------------------------------------------------------
def resolve_prompt(prompt):
    if isinstance(prompt, str) and prompt.startswith("@"):
        try:
            with open(prompt[1:], "r") as fh:
                return fh.read()
        except OSError:
            fatal("Could not read prompt file %s" % prompt[1:], ctx.json_mode)
    return prompt


def start_body(project, prompt, opts):
    body = {
        "project": project,
        "prompt": resolve_prompt(prompt),
        "sandbox": bool(opts.get("sandbox")),
    }
    if opts.get("plan"):
        body["plan"] = True
    for key in (
        "hindsight",
        "hindsight_query",
        "hindsight_turn_sync",
        "proxy",
        "git_ref",
        "model",
        "effort",
        "print_timeout",
        "max_runtime",
        "engine",
        "from_worktree",
        "from_patch_content",
    ):
        val = opts.get(key)
        if val is not None and val != "":
            body[key] = val
    if opts.get("add_dirs"):
        body["add_dirs"] = opts["add_dirs"]
    return body


# ---------------------------------------------------------------------------
# Option helpers.
# ---------------------------------------------------------------------------
def take_value(args, i, flag):
    if i + 1 >= len(args):
        fatal("a value is required for '%s'" % flag, ctx.json_mode)
    return args[i + 1], i + 2


def parse_rep(values, flag):
    return values


# ---------------------------------------------------------------------------
# Argument-error forms (clap-style strictness).
# ---------------------------------------------------------------------------
def usage_error(message):
    sys.stderr.write("error: %s\n" % message)
    sys.exit(2)


POSSIBLE_VALUES = {
    "effort": ("low", "medium", "high"),
    "hindsight": ("on", "off"),
}


def validate_start(rest):
    if len(rest) < 2:
        usage_error("start requires <PROJECT> and <PROMPT>")
    project = rest[0]
    prompt = rest[1]
    opts = {"sandbox": False, "add_dirs": []}
    i = 2
    while i < len(rest):
        arg = rest[i]
        if arg == "--effort":
            val, i = take_value(rest, i, arg)
            if val not in POSSIBLE_VALUES["effort"]:
                usage_error(
                    "invalid value '%s' for '--effort <EFFORT>' [possible values: low, medium, high]"
                    % val
                )
            opts["effort"] = val
        elif arg == "--hindsight":
            val, i = take_value(rest, i, arg)
            if val not in POSSIBLE_VALUES["hindsight"]:
                usage_error(
                    "invalid value '%s' for '--hindsight <HINDSIGHT>' [possible values: on, off]"
                    % val
                )
            opts["hindsight"] = val
        elif arg in ("--idempotency-key", "--ref", "--model", "--hindsight-query",
                     "--hindsight-turn-sync", "--proxy", "--from-worktree",
                     "--from-patch", "--print-timeout", "--max-runtime", "--engine"):
            val, i = take_value(rest, i, arg)
            key = {
                "--ref": "git_ref",
                "--from-worktree": "from_worktree",
                "--from-patch": "from_patch_content",
            }.get(arg, arg[2:])
            opts[key] = val
        elif arg == "--sandbox":
            opts["sandbox"] = True
            i += 1
        elif arg == "--plan":
            opts["plan"] = True
            i += 1
        elif arg == "--add-dir":
            val, i = take_value(rest, i, arg)
            opts["add_dirs"].append(val)
        else:
            usage_error(
                "unexpected argument '%s' found\n\n  tip: to pass '--%s' as a value, use '--%s=value'"
                % (arg, arg.lstrip("-"), arg.lstrip("-"))
            )
    return project, prompt, opts


# ---------------------------------------------------------------------------
# Dispatch.
# ---------------------------------------------------------------------------
def run(verb, rest):
    if verb == "start":
        project, prompt, opts = validate_start(rest)
        if opts.get("from_patch_content") is not None:
            patch = opts["from_patch_content"]
            path = patch
            if not os.path.exists(path):
                fatal("Patch file not found: %s" % path, ctx.json_mode)
            try:
                with open(path, "r") as fh:
                    opts["from_patch_content"] = fh.read()
            except OSError as err:
                fatal("Failed to read patch file %s: %s" % (path, err), ctx.json_mode)
        else:
            opts.pop("from_patch_content", None)
        body = start_body(project, prompt, opts)
        output = call("POST", "/jobs", body=body, json_mode=ctx.json_mode, long_timeout=True)
        exit_output(output, ctx.json_mode)

    elif verb == "status":
        output = call("GET", "/jobs/%s" % urlencode(rest[0]), json_mode=ctx.json_mode)
        exit_output(output, ctx.json_mode)

    elif verb == "log":
        raw_to_stdout(
            "%s%s/jobs/%s/log?offset=0&plane=all" % (ctx.base, API_PREFIX, urlencode(rest[0]))
        )

    elif verb == "tail":
        job_id, timeout = parse_id_timeout(rest)
        cmd_tail(job_id, timeout)

    elif verb == "watch":
        job_id, timeout = parse_id_timeout(rest)
        cmd_watch(job_id, timeout)

    elif verb == "cat":
        if len(rest) < 2:
            usage_error("cat requires <JOB_ID> and <PATH>")
        job_id = rest[0]
        path = rest[1]
        qs = ["path=%s" % urlencode(path)]
        i = 2
        while i < len(rest):
            arg = rest[i]
            if arg == "--lines":
                val, i = take_value(rest, i, arg)
                qs.append("lines=%s" % urlencode(val))
            elif arg == "--max-bytes":
                val, i = take_value(rest, i, arg)
                qs.append("max_bytes=%s" % urlencode(val))
            else:
                usage_error("unexpected argument '%s' found" % arg)
        output = call(
            "GET",
            "/jobs/%s/cat?%s" % (urlencode(job_id), "&".join(qs)),
            json_mode=False,
        )
        render_exit(output)

    elif verb == "files":
        job_id = rest[0]
        qs = []
        i = 1
        while i < len(rest):
            arg = rest[i]
            if arg == "--depth":
                val, i = take_value(rest, i, arg)
                qs.append("depth=%s" % urlencode(val))
            else:
                qs.append("path=%s" % urlencode(arg))
                i += 1
        path_part = ("?" + "&".join(qs)) if qs else ""
        output = call(
            "GET", "/jobs/%s/files%s" % (urlencode(job_id), path_part), json_mode=ctx.json_mode
        )
        exit_output(output, ctx.json_mode)

    elif verb == "diff":
        job_id = rest[0]
        only, exclude, base, stat = [], [], False, False
        i = 1
        while i < len(rest):
            arg = rest[i]
            if arg == "--only":
                val, i = take_value(rest, i, arg)
                only.append(val)
            elif arg == "--exclude":
                val, i = take_value(rest, i, arg)
                exclude.append(val)
            elif arg == "--base":
                base = True
                i += 1
            elif arg == "--stat":
                stat = True
                i += 1
            else:
                usage_error("unexpected argument '%s' found" % arg)
        qs = diff_query(only, exclude, base, stat)
        if stat:
            output = call(
                "GET", "/jobs/%s/diff%s" % (urlencode(job_id), qs), json_mode=ctx.json_mode
            )
            exit_output(output, ctx.json_mode)
        raw_to_stdout("%s%s/jobs/%s/diff%s" % (ctx.base, API_PREFIX, urlencode(job_id), qs))

    elif verb == "result":
        output = call("GET", "/jobs/%s/result" % urlencode(rest[0]), json_mode=ctx.json_mode)
        exit_output(output, ctx.json_mode)

    elif verb == "list":
        qs = []
        project = None
        statuses = []
        engine = None
        i = 0
        while i < len(rest):
            arg = rest[i]
            if arg == "--project":
                project, i = take_value(rest, i, arg)
            elif arg == "--status":
                val, i = take_value(rest, i, arg)
                for part in val.split(","):
                    if part:
                        statuses.append(part)
            elif arg == "--engine":
                engine, i = take_value(rest, i, arg)
            else:
                usage_error("unexpected argument '%s' found" % arg)
        if project:
            qs.append("project=%s" % urlencode(project))
        for s in statuses:
            qs.append("status=%s" % urlencode(s))
        if engine:
            qs.append("engine=%s" % urlencode(engine))
        path_part = ("?" + "&".join(qs)) if qs else ""
        output = call("GET", "/jobs%s" % path_part, json_mode=ctx.json_mode)
        exit_output(output, ctx.json_mode)

    elif verb == "info":
        output = call("GET", "/info", json_mode=ctx.json_mode)
        exit_output(output, ctx.json_mode)

    elif verb == "projects":
        output = call("GET", "/projects", json_mode=ctx.json_mode)
        exit_output(output, ctx.json_mode)

    elif verb == "models":
        output = call("GET", "/models", json_mode=ctx.json_mode)
        exit_output(output, ctx.json_mode)

    elif verb == "quota":
        fresh = False
        i = 0
        while i < len(rest):
            arg = rest[i]
            if arg == "--fresh":
                fresh = True
                i += 1
            else:
                usage_error("unexpected argument '%s' found" % arg)
        url = "%s%s/quota?fresh=%s" % (ctx.base, API_PREFIX, "true" if fresh else "false")
        try:
            status, headers, raw = raw_request("GET", url)
        except TransportError as err:
            transport_error(url, err.args[0], ctx.json_mode)
        if status >= 400:
            http_error(url, status, headers, raw, ctx.json_mode)
        try:
            obj = json.loads(raw.decode("utf-8"))
        except Exception:
            fatal("invalid JSON in response from worker API at %s" % url, ctx.json_mode)
        if "stdout_lines" in obj:
            output = command_output(obj)
        else:
            output = build_quota_output(obj, obj)
        exit_output(output, ctx.json_mode)

    elif verb == "clean":
        job_id = rest[0]
        force = False
        purge_log = False
        for arg in rest[1:]:
            if arg == "--force":
                force = True
            elif arg == "--purge-log":
                purge_log = True
            else:
                usage_error("unexpected argument '%s' found" % arg)
        path = "/jobs/%s/clean?force=%s&purge_log=%s" % (
            urlencode(job_id),
            "true" if force else "false",
            "true" if purge_log else "false",
        )
        output = call("DELETE", path, json_mode=ctx.json_mode)
        exit_output(output, ctx.json_mode)

    elif verb in ("kill", "interrupt", "fork", "compact"):
        if len(rest) != 1:
            usage_error("%s requires exactly one <JOB_ID>" % verb)
        output = call("POST", "/jobs/%s/%s" % (urlencode(rest[0]), verb), body=None,
                      json_mode=ctx.json_mode, long_timeout=(verb == "compact"))
        exit_output(output, ctx.json_mode)

    elif verb == "pause":
        job_id = rest[0]
        paused = True
        i = 1
        while i < len(rest):
            arg = rest[i]
            if arg == "--paused":
                if i + 1 < len(rest) and rest[i + 1] in ("true", "false"):
                    paused = rest[i + 1] == "true"
                    i += 2
                else:
                    paused = True
                    i += 1
            elif arg.startswith("--paused="):
                paused = arg.split("=", 1)[1] == "true"
                i += 1
            else:
                usage_error("unexpected argument '%s' found" % arg)
        output = call(
            "POST",
            "/jobs/%s/pause" % urlencode(job_id),
            body={"paused": paused},
            json_mode=ctx.json_mode,
        )
        exit_output(output, ctx.json_mode)

    elif verb == "message":
        if len(rest) < 2:
            usage_error("message requires <JOB_ID> and <TEXT>")
        job_id = rest[0]
        text = resolve_prompt(rest[1])
        output = call(
            "POST",
            "/jobs/%s/message" % urlencode(job_id),
            body={"message": text},
            json_mode=ctx.json_mode,
        )
        exit_output(output, ctx.json_mode)

    elif verb == "revert":
        job_id = rest[0]
        commit = ""
        i = 1
        while i < len(rest):
            arg = rest[i]
            if arg == "--commit":
                commit, i = take_value(rest, i, arg)
            else:
                usage_error("unexpected argument '%s' found" % arg)
        output = call(
            "POST",
            "/jobs/%s/revert" % urlencode(job_id),
            body={"commit": commit},
            json_mode=ctx.json_mode,
        )
        exit_output(output, ctx.json_mode)

    elif verb == "todo":
        output = call("GET", "/jobs/%s/todo" % urlencode(rest[0]), json_mode=ctx.json_mode)
        exit_output(output, ctx.json_mode)

    elif verb == "retry":
        job_id = rest[0]
        body = {"job_id": rest[0]}
        i = 1
        while i < len(rest):
            arg = rest[i]
            if arg == "--prompt":
                val, i = take_value(rest, i, arg)
                body["prompt"] = resolve_prompt(val)
            elif arg == "--hindsight":
                val, i = take_value(rest, i, arg)
                if val not in POSSIBLE_VALUES["hindsight"]:
                    usage_error(
                        "invalid value '%s' for '--hindsight <HINDSIGHT>' [possible values: on, off]"
                        % val
                    )
                body["hindsight"] = val
            elif arg == "--hindsight-query":
                val, i = take_value(rest, i, arg)
                body["hindsight_query"] = val
            elif arg == "--hindsight-turn-sync":
                val, i = take_value(rest, i, arg)
                body["hindsight_turn_sync"] = val
            else:
                usage_error("unexpected argument '%s' found" % arg)
        output = call(
            "POST", "/jobs/%s/retry" % urlencode(job_id), body=body, json_mode=ctx.json_mode
        )
        exit_output(output, ctx.json_mode)

    elif verb == "repair":
        all_mode = False
        job_id = None
        for arg in rest:
            if arg == "--all":
                all_mode = True
            elif arg.startswith("-"):
                usage_error("unexpected argument '%s' found" % arg)
            else:
                if job_id is not None:
                    usage_error("unexpected extra argument '%s' found" % arg)
                job_id = arg
        if all_mode:
            output = call("POST", "/jobs/repair", body={"all": True}, json_mode=ctx.json_mode)
        else:
            if job_id is None:
                usage_error("repair requires a <JOB_ID> or --all")
            output = call(
                "POST",
                "/jobs/%s/repair" % urlencode(job_id),
                body={"job_id": job_id, "all": False},
                json_mode=ctx.json_mode,
            )
        exit_output(output, ctx.json_mode)

    elif verb == "review":
        job_id = rest[0]
        body = {"job_id": rest[0]}
        i = 1
        while i < len(rest):
            arg = rest[i]
            if arg == "--reviewer-model":
                val, i = take_value(rest, i, arg)
                body["reviewer_model"] = val
            else:
                usage_error("unexpected argument '%s' found" % arg)
        output = call(
            "POST", "/jobs/%s/review" % urlencode(job_id), body=body, json_mode=ctx.json_mode
        )
        exit_output(output, ctx.json_mode)

    elif verb == "commit":
        job_id = rest[0]
        body = {"job_id": rest[0]}
        only = []
        exclude = []
        message = None
        i = 1
        while i < len(rest):
            arg = rest[i]
            if arg in ("-m", "--message"):
                message, i = take_value(rest, i, arg)
            elif arg == "--only":
                val, i = take_value(rest, i, arg)
                only.append(val)
            elif arg == "--exclude":
                val, i = take_value(rest, i, arg)
                exclude.append(val)
            else:
                usage_error("unexpected argument '%s' found" % arg)
        if message is not None:
            body["message"] = message
        if only:
            body["only"] = only
        if exclude:
            body["exclude"] = exclude
        output = call(
            "POST", "/jobs/%s/commit" % urlencode(job_id), body=body, json_mode=ctx.json_mode
        )
        exit_output(output, ctx.json_mode)

    elif verb == "discard":
        if len(rest) < 2:
            usage_error("discard requires <JOB_ID> and at least one <PATH>")
        job_id = rest[0]
        paths = [p for p in rest[1:] if not p.startswith("-")]
        if len(paths) != len(rest) - 1:
            usage_error("discard paths must not start with '-'")
        output = call(
            "POST",
            "/jobs/%s/discard" % urlencode(job_id),
            body={"job_id": job_id, "paths": paths},
            json_mode=ctx.json_mode,
        )
        exit_output(output, ctx.json_mode)

    elif verb == "export":
        cmd_export(rest)

    elif verb == "gc":
        body = {}
        i = 0
        while i < len(rest):
            arg = rest[i]
            if arg == "--older-than":
                val, i = take_value(rest, i, arg)
                body["older_than"] = val
            elif arg == "--project":
                val, i = take_value(rest, i, arg)
                body["project"] = val
            elif arg == "--max-jobs":
                val, i = take_value(rest, i, arg)
                body["max_jobs"] = val
            elif arg == "--dry-run":
                body["dry_run"] = True
                i += 1
            elif arg == "--purge-logs":
                body["purge_logs"] = True
                i += 1
            else:
                usage_error("unexpected argument '%s' found" % arg)
        output = call("POST", "/gc", body=body, json_mode=ctx.json_mode, long_timeout=True)
        exit_output(output, ctx.json_mode)

    elif verb == "wait":
        job_ids = []
        any_mode = False
        all_mode = False
        timeout = None
        i = 0
        while i < len(rest):
            arg = rest[i]
            if arg == "--any":
                any_mode = True
                i += 1
            elif arg == "--all":
                all_mode = True
                i += 1
            elif arg == "--timeout":
                timeout, i = take_value(rest, i, arg)
            elif arg.startswith("-"):
                usage_error("unexpected argument '%s' found" % arg)
            else:
                job_ids.append(arg)
                i += 1
        if not job_ids:
            usage_error("wait requires at least one <JOB_ID>")
        body = {"job_ids": job_ids, "any": any_mode, "all": all_mode}
        if timeout is not None:
            body["timeout"] = timeout
        output = call("POST", "/jobs/wait", body=body, json_mode=ctx.json_mode, long_timeout=True)
        exit_output(output, ctx.json_mode)

    elif verb == "remote-control":
        sub = rest[0] if rest else "status"
        if sub == "status":
            output = call("GET", "/remote-control/status", json_mode=ctx.json_mode)
        elif sub == "enable":
            output = call("POST", "/remote-control/enable", body=None, json_mode=ctx.json_mode)
        elif sub == "disable":
            output = call("POST", "/remote-control/disable", body=None, json_mode=ctx.json_mode)
        else:
            sys.stderr.write("unknown remote-control action: %s\n" % sub)
            sys.exit(2)
        exit_output(output, ctx.json_mode)

    # Worker-plane auth: the server owns the credentials and drives the flow.
    # These verbs mirror the deleted client (worker auth status/start/cancel).
    elif verb == "auth":
        sub = rest[0] if rest else "status"
        if sub == "status":
            output = call("GET", "/auth/status", json_mode=ctx.json_mode)
        elif sub == "start":
            output = call("POST", "/auth", body={}, long_timeout=True,
                          json_mode=ctx.json_mode)
        elif sub == "cancel":
            output = call("POST", "/auth/cancel", body=None, json_mode=ctx.json_mode)
        elif sub == "code":
            if len(rest) < 2:
                usage_error("auth code requires a <CODE>")
            output = call("POST", "/auth/code", body={"code": rest[1]},
                          long_timeout=True, json_mode=ctx.json_mode)
        else:
            sys.stderr.write("unknown auth action: %s\n" % sub)
            sys.exit(2)
        exit_output(output, ctx.json_mode)

    # Raw HTTP primitives for the black-box suite, which previously used curl.
    # They let the suite probe the worker API surface directly (health checks,
    # typed-error bodies, the SSE event stream) without needing curl on PATH.
    elif verb == "__get":
        if not rest:
            usage_error("__get requires a <PATH>")
        url = ctx.base + rest[0]
        try:
            status, headers, raw = raw_request("GET", url)
        except TransportError as err:
            transport_error(url, err.args[0], ctx.json_mode)
        sys.stdout.write(raw.decode("utf-8", "replace"))
        sys.stdout.flush()
        sys.exit(0)

    elif verb == "__post":
        if len(rest) < 2:
            usage_error("__post requires a <PATH> and a <JSON BODY>")
        path, body_text = rest[0], rest[1]
        url = ctx.base + path
        try:
            body = json.loads(body_text)
        except ValueError:
            fatal("__post body is not valid JSON", ctx.json_mode)
        try:
            status, headers, raw = raw_request("POST", url, body=body)
        except TransportError as err:
            transport_error(url, err.args[0], ctx.json_mode)
        sys.stdout.write(raw.decode("utf-8", "replace"))
        sys.stdout.flush()
        sys.exit(0)

    elif verb == "__sse":
        if not rest:
            usage_error("__sse requires a <JOB_ID>")
        job_id = rest[0]
        url = "%s%s/jobs/%s/events" % (ctx.base, API_PREFIX, urlencode(job_id))
        try:
            with urllib.request.urlopen(url, timeout=10) as resp:
                for rawline in resp:
                    line = rawline.decode("utf-8", "replace").rstrip("\r\n")
                    if line.startswith("event:"):
                        sys.stdout.write(line[6:].strip() + "\n")
                        sys.stdout.flush()
        except (urllib.error.URLError, socket.timeout, OSError):
            pass
        sys.exit(0)

    elif verb == "__healthz":
        path = rest[0] if rest else "/healthz"
        url = ctx.base + path
        try:
            status, headers, raw = raw_request("GET", url)
            sys.exit(0 if status < 400 else 1)
        except TransportError:
            sys.exit(1)

    elif verb == "__curl":
        # Minimal curl-compatible subset for the black-box orchestrate suite:
        # -s, -X METHOD, -H 'Name: value' (repeatable), -d 'body' (repeatable),
        # -o FILE, -w FORMAT, -D FILE, and a URL token. The URL is used as-is
        # (absolute) so --remote is not required for this verb.
        method = None
        headers = {}
        body_parts = []
        out_file = None
        write_fmt = None
        dump_headers_file = None
        url = None
        j = 0
        while j < len(rest):
            a = rest[j]
            if a == "-s":
                j += 1
            elif a in ("-X", "-H", "-d", "-o", "-w", "-D"):
                if j + 1 >= len(rest):
                    fatal("__curl: %s requires a value" % a, ctx.json_mode)
                val = rest[j + 1]
                if a == "-X":
                    method = val
                elif a == "-H":
                    if ":" in val:
                        name, value = val.split(":", 1)
                        headers[name.strip()] = value.strip()
                elif a == "-d":
                    body_parts.append(val)
                elif a == "-o":
                    out_file = val
                elif a == "-w":
                    write_fmt = val
                elif a == "-D":
                    dump_headers_file = val
                j += 2
            else:
                url = a
                j += 1
        if url is None:
            fatal("__curl: missing URL", ctx.json_mode)
        if not url.startswith("http"):
            url = ctx.base + url
        if method is None:
            method = "POST" if body_parts else "GET"
        data = None
        if body_parts:
            data = "&".join(body_parts).encode("utf-8")
        req = urllib.request.Request(url, method=method)
        for name, value in headers.items():
            req.add_header(name, value)
        try:
            with urllib.request.urlopen(req, data=data, timeout=30) as resp:
                status = resp.status
                resp_headers = resp.headers
                raw = resp.read()
        except urllib.error.HTTPError as err:
            status = err.code
            resp_headers = err.headers
            raw = err.read()
        except (urllib.error.URLError, socket.timeout):
            sys.exit(1)
        if out_file is not None:
            if out_file != "/dev/null":
                try:
                    with open(out_file, "wb") as fh:
                        fh.write(raw)
                except OSError:
                    pass
        else:
            sys.stdout.buffer.write(raw)
            sys.stdout.flush()
        if dump_headers_file:
            try:
                with open(dump_headers_file, "w") as fh:
                    fh.write("HTTP/1.1 %d\r\n" % status)
                    for hname, hval in resp_headers.items():
                        fh.write("%s: %s\r\n" % (hname, hval))
            except OSError:
                pass
        if write_fmt is not None:
            fmt = write_fmt.replace("%{http_code}", str(status))
            sys.stdout.write(fmt)
            sys.stdout.flush()
        sys.exit(0)

    else:
        sys.stderr.write("worker-cli: unknown verb '%s'\n" % verb)
        sys.exit(2)


def parse_id_timeout(rest):
    if not rest:
        usage_error("this command requires a <JOB_ID>")
    job_id = rest[0]
    timeout = None
    i = 1
    while i < len(rest):
        arg = rest[i]
        if arg == "--timeout":
            timeout, i = take_value(rest, i, arg)
        else:
            usage_error("unexpected argument '%s' found" % arg)
    return job_id, timeout


def cmd_export(rest):
    job_id = rest[0]
    message = None
    only = []
    exclude = []
    out = None
    tar = False
    allow_large = False
    force = False
    i = 1
    while i < len(rest):
        arg = rest[i]
        if arg in ("-m", "--message"):
            message, i = take_value(rest, i, arg)
        elif arg == "--only":
            val, i = take_value(rest, i, arg)
            only.append(val)
        elif arg == "--exclude":
            val, i = take_value(rest, i, arg)
            exclude.append(val)
        elif arg in ("--out", "-o"):
            out, i = take_value(rest, i, arg)
        elif arg == "--tar":
            tar = True
            i += 1
        elif arg == "--allow-large":
            allow_large = True
            i += 1
        elif arg == "--force":
            force = True
            i += 1
        else:
            usage_error("unexpected argument '%s' found" % arg)
    fmt = "tar" if tar else "patch"
    if out is None:
        out = "%s.%s" % (job_id, fmt)
    qs = export_query(fmt, message, only, exclude, allow_large)
    url = "%s%s/jobs/%s/export%s" % (ctx.base, API_PREFIX, urlencode(job_id), qs)
    if os.path.exists(out) and not force:
        fatal("refusing to overwrite existing file %s (use --force)" % out, ctx.json_mode)
    try:
        status, headers, raw = raw_request("GET", url)
    except TransportError as err:
        transport_error(url, err.args[0], ctx.json_mode)
    if status >= 400:
        # Errors surface as typed errors (export_uncommitted, job_running,
        # export_empty). In json mode they go to stderr as one JSON line.
        http_error(url, status, headers, raw, ctx.json_mode)
    with open(out, "wb") as fh:
        fh.write(raw)

    def hdr(name):
        val = headers.get(name)
        try:
            return int(val) if val not in (None, "") else 0
        except (TypeError, ValueError):
            return 0

    commits = hdr("X-Agent-Run-Export-Commits")
    files = hdr("X-Agent-Run-Export-Files")
    insertions = hdr("X-Agent-Run-Export-Insertions")
    deletions = hdr("X-Agent-Run-Export-Deletions")
    committed = hdr("X-Agent-Run-Export-Committed-Files")
    deleted = hdr("X-Agent-Run-Export-Deleted")
    project = headers.get("X-Agent-Run-Export-Project") or ""

    if ctx.json_mode:
        obj = {
            "file": out,
            "commits": commits,
            "files": files,
            "insertions": insertions,
            "deletions": deletions,
            "deleted_paths": deleted,
            "bytes": len(raw),
            "committed": bool(committed > 0),
        }
        sys.stdout.write(json.dumps(obj, indent=2) + "\n")
        sys.stdout.flush()
        sys.exit(0)

    lines = []
    if committed > 0:
        lines.append("  Committed %d file(s) in job %s." % (committed, job_id))
    lines.append(
        "  Wrote %s  (%d commit(s), %d file(s), +%d -%d, %s)"
        % (out, commits, files, insertions, deletions, human_size(len(raw)))
    )
    lines.append("")
    lines.append("  To apply and push from your clone of %s:" % (project or job_id))
    lines.append("    git switch -c agent-run/%s origin/main" % job_id)
    if tar:
        lines.append("    tar -xf %s && git add -A && git commit" % out)
        if deleted > 0:
            lines.append(
                "    # removed %d path(s); commit the deletion and amend" % deleted
            )
    else:
        lines.append("    git am %s" % out)
    lines.append("    git push -u origin HEAD")
    for line in lines:
        sys.stdout.write(line + "\n")
    sys.stdout.flush()
    sys.exit(0)


# ---------------------------------------------------------------------------
# Entry point: global flags + verb dispatch.
# ---------------------------------------------------------------------------
USAGE = (
    "usage: worker_cli.py --remote <URL> [--json] <verb> [args...]\n"
    "verbs: start status result log tail watch cat files diff list info projects\n"
    "       models quota clean kill interrupt pause message fork compact revert\n"
    "       todo retry repair review commit discard export gc wait remote-control\n"
    "       __get __post __sse __healthz __curl (raw HTTP probes for the black-box suite)\n"
)


def main(argv):
    global ctx
    args = list(argv)
    rest = []
    i = 0
    while i < len(args):
        arg = args[i]
        if arg == "--remote":
            if i + 1 >= len(args):
                fatal("--remote requires a value", False)
            ctx.remote = args[i + 1]
            i += 2
        elif arg.startswith("--remote="):
            ctx.remote = arg.split("=", 1)[1]
            i += 1
        elif arg == "--json":
            ctx.json_mode = True
            i += 1
        elif arg in ("--yes", "-y"):
            ctx.yes_mode = True
            i += 1
        elif arg in ("--version", "-V"):
            sys.stdout.write(VERSION + "\n")
            sys.exit(0)
        elif arg in ("--help", "-h", "help"):
            sys.stdout.write(USAGE)
            sys.exit(0)
        else:
            rest.append(arg)
            i += 1

    if not ctx.remote:
        ctx.remote = os.environ.get("AGENT_RUN_REMOTE") or ""

    if not rest:
        sys.stderr.write("missing verb\n")
        sys.exit(2)
    verb = rest[0]

    # `__curl` carries its own absolute URL, so it works without --remote.
    if verb != "__curl":
        base = normalize_base_url(ctx.remote)
        if not base:
            fatal("--remote requires a non-empty base URL (e.g. http://127.0.0.1:8080)", False)
        ctx.base = base

    run(verb, rest[1:])


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except KeyboardInterrupt:
        sys.exit(130)
