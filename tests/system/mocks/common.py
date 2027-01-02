"""Shared plumbing for the three mock engines.

A mock engine binary is launched by the kubeadp-agent worker exactly the same
way the real engine binary is (same argv shapes, same stdin protocol, same
state paths). The mocks:

  * parse the argv they were given (recording it in the invocation log so a
    case can prove that the *right* binary was invoked),
  * pick the scripted scenario named in the prompt (scenario contract in
    ``scenarios.py``),
  * perform the work for real where the contract says so (write files, run
    shell commands) inside the job worktree,
  * emit the engine's native event stream on stdout in the exact line
    formats the kubeadp-agent worker parses,
  * report the contract's usage numbers in the engine-native shape.

Invocation log: every launch appends a JSON line to
``$MOCK_ENGINE_LOG`` (defaults to ``$HOME/.kubeadp-mock/invocations.jsonl``).
Line: {"ts": iso, "binary": "antigravity|opencode|claude", "argv": [...],
       "env_subset": {...}, "cwd": str, "scenario": str, "mode":
       "job|models|serve|auth|rc", "exit": int}
"""

import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import time
import uuid

# Scenario names are embedded in the prompt as: scenario:<name>
SCENARIO_RE = re.compile(r"scenario:([a-z0-9_\-]+)")
# A prompt without a scenario may name one shell command, as in the model mock
# of tests/stress: RUN: <command, up to the end of the line>
RUN_RE = re.compile(r"RUN: (.+)")

MOCK_VERSIONS = {"antigravity": "0.0.0-mock-1", "opencode": "2.5.1", "claude-code": "1.0.52"}

# A stalled engine does not exit: it stays alive and silent until the product
# stops/kills it. The mock therefore HOLDS the process for the stall's duration
# (not a short sleep that exits clean). MOCK_ENGINE_HOLD_S overrides the hold in
# seconds (the in-memory fake sets it to 0 so its synchronous subprocess does not
# block); with no override the hold is a long bound so a real job stays Running
# until the case acts on it.
DEFAULT_STALL_HOLD_S = 3600.0


def stall_hold(scenario):
    """Block the engine process while the run is stalled. Returns the exit code
    once the hold elapses (a clean exit only happens if nothing killed us)."""
    try:
        hold = float(os.environ.get("MOCK_ENGINE_HOLD_S", DEFAULT_STALL_HOLD_S))
    except (TypeError, ValueError):
        hold = DEFAULT_STALL_HOLD_S
    if hold > 0:
        time.sleep(hold)
    return 0


def log_path():
    explicit = os.environ.get("MOCK_ENGINE_LOG")
    if explicit:
        return explicit
    home = os.path.expanduser("~")
    # run_settings.rs overrides HOME for antigravity jobs to an ephemeral
    # per-run agy-home inside creds/settings/; write invocations to the
    # container's persistent passwd home so tests reading $HOME see them.
    if "/creds/settings/" in home or home.rstrip("/").endswith("/agy-home"):
        try:
            import pwd
            pw_home = pwd.getpwuid(os.getuid()).pw_dir
            if pw_home and "/creds/settings/" not in pw_home:
                home = pw_home
        except (ImportError, KeyError, OSError):
            pass
    return os.path.join(home, ".kubeadp-mock", "invocations.jsonl")


def invocation_log(binary, argv, mode, scenario, exit_code, extra=None):
    entry = {
        "ts": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
        "binary": binary,
        "argv": argv,
        "mode": mode,
        "scenario": scenario,
        "exit": exit_code,
    }
    if extra:
        entry.update(extra)
    try:
        os.makedirs(os.path.dirname(log_path()), exist_ok=True)
        with open(log_path(), "a", encoding="utf-8") as f:
            f.write(json.dumps(entry, sort_keys=True) + "\n")
    except OSError:
        pass


def record_prompt(workdir, prompt):
    """The mock learns the full prompt the product delivered to this run: append
    it, one JSON line per launch, to <workdir>/.engine.messages.jsonl. A test
    reads this file back (pod fs) and compares order, number and content byte
    by byte -- full content, never its length. Messages reach the job engine
    folded into the (resume) prompt on stdin/argv, so that prompt is the
    faithful record of what arrived."""
    if not workdir:
        return
    try:
        os.makedirs(workdir, exist_ok=True)
        with open(os.path.join(workdir, ".engine.messages.jsonl"),
                  "a", encoding="utf-8") as f:
            f.write(json.dumps({"prompt": prompt}, ensure_ascii=False) + "\n")
    except OSError:
        pass


def emit(obj):
    sys.stdout.write(json.dumps(obj, separators=(",", ":")) + "\n")
    sys.stdout.flush()


def emit_raw(line):
    sys.stdout.write(line if line.endswith("\n") else line + "\n")
    sys.stdout.flush()


# Flags that never take a following value (boolean switches).
VALUELESS_FLAGS = frozenset(
    {
        "--dangerously-skip-permissions",
        "--verbose",
        "--auto",
        "--continue",
        "--continue=",
        "-c",
        "--version",
        "--help",
        "-p",  # claude: -p is the print switch; the prompt arrives via stdin
    }
)

# Flags that ALWAYS take the following token as their value, even if that
# token starts with '-' (e.g. `--print ''` in antigravity live mode, or an empty
# prompt).
FORCED_VALUE_FLAGS = frozenset({"--print"})


def parse_args(argv):
    """Split argv into flags {flag: value} (value None for bare boolean flags)
    and a list of positional args."""
    flags = {}
    positional = []
    i = 0
    n = len(argv)
    while i < n:
        a = argv[i]
        if a.startswith("-") and a != "-":
            if "=" in a and not a.startswith("--"):
                # short combined form is not used; treat like --k=v below
                k, v = a.split("=", 1)
                flags[k] = v
                i += 1
                continue
            if "=" in a:
                k, v = a.split("=", 1)
                flags[k] = v
                i += 1
                continue
            if a in FORCED_VALUE_FLAGS:
                flags[a] = argv[i + 1] if i + 1 < n else ""
                i += 2
                continue
            if a in VALUELESS_FLAGS:
                flags[a] = None
                i += 1
                continue
            if i + 1 < n and not argv[i + 1].startswith("-"):
                flags[a] = argv[i + 1]
                i += 2
            else:
                flags[a] = None
                i += 1
        else:
            positional.append(a)
            i += 1
    return flags, positional


def read_first_stdin_line():
    try:
        if sys.stdin is None or sys.stdin.closed:
            return None
        line = sys.stdin.readline()
        return line.strip() if line else None
    except Exception:
        return None


def worktree_from_args(flags, positional, cwd):
    """Resolve the directory the scenario must operate in."""
    if "--dir" in flags and flags["--dir"]:
        return flags["--dir"]
    if "--add-dir" in flags and flags["--add-dir"]:
        return flags["--add-dir"]
    return cwd


def scenario_from(text):
    if not text:
        return None
    m = SCENARIO_RE.search(text)
    if m:
        return m.group(1)
    m = RUN_RE.search(text)
    return "run:" + m.group(1).strip() if m else None


def user_text_from_frame(line):
    """The daemon frames every stdin turn it delivers to an engine as one
    NDJSON envelope (core/a2a_live.rs: antigravity gets frame_user_line's
    {"event":"user","message":{"content": <text>}}, claude-code gets
    render_text_request's {"type":"user","message":{"content":
    [{"type":"text","text": <text>}]}}).  Return the content text, or the raw
    line when the line carries no such envelope (plain text, other formats)."""
    try:
        msg = json.loads(line)
    except (TypeError, ValueError):
        return line
    if not isinstance(msg, dict):
        return line
    inner = msg.get("message")
    content = inner.get("content") if isinstance(inner, dict) else None
    if content is None:
        content = msg.get("content")
    if content is None:
        content = msg.get("text")
    if isinstance(content, list):
        content = " ".join(
            p.get("text", "") for p in content
            if isinstance(p, dict) and isinstance(p.get("text"), str)
        )
    return content if isinstance(content, str) else line


# A review prompt (built by core/commands/review.rs build_review_prompt) embeds
# the producing job's original prompt (so "scenario:<name>" appears in it) plus
# the diff, and orders the model explicitly not to modify files. The mocks must
# NOT run the embedded scenario's writes when this is a review: the sandbox of
# a review is read-only, so a write would fail and the review would end failed.
REVIEW_MARK_SELF = "You are reviewing changes produced by kubeadp-agent"
REVIEW_MARK_READONLY = "Do not modify any files"


def is_review_prompt(text):
    return bool(text) and REVIEW_MARK_SELF in text and REVIEW_MARK_READONLY in text


def review_result_text(sc, workdir):
    """A read-only mock review: quote the files the reviewed scenario wrote as
    they stand on disk (read only, never write), so the review answer contains
    what is in the file and the sandbox being read-only is no reason to fail."""
    if (sc or {}).get("review_try_write"):
        # A scenario marked review_try_write makes the reviewer deliberately
        # attempt a write: the product mounts a review's sandbox read-only, so
        # write_file raises PermissionError and the run ends failed. The case
        # then proves the read-only protection by its effect (the reviewed
        # files stay unchanged and the write never lands).
        write_file(workdir, "notes/review-write.txt", "this write is refused in a review")
    lines = ["Review of job changes (read-only mock review):"]
    for entry in (sc or {}).get("files", []):
        rel = entry[0]
        try:
            with open(os.path.join(workdir, rel), encoding="utf-8") as f:
                content = f.read()
        except OSError:
            content = None
        if content is None:
            lines.append("%s: (could not read, read-only worktree)" % rel)
        else:
            lines.append("%s:\n%s" % (rel, content.strip()))
    return "\n".join(lines)


def usage_obj(kind, u):
    """Normalize the scenario usage dict into the engine-native shape."""
    if kind == "antigravity":
        return {
            "input_tokens": u.get("input_tokens", 0),
            "output_tokens": u.get("output_tokens", 0),
            "thinking_tokens": u.get("thinking_tokens", 0),
            "cache_read_tokens": u.get("cache_read_tokens", 0),
            "total_tokens": u.get(
                "total_tokens",
                u.get("input_tokens", 0)
                + u.get("output_tokens", 0)
                + u.get("thinking_tokens", 0),
            ),
        }
    if kind == "claude-code":
        return {
            "input_tokens": u.get("input_tokens", 0),
            "output_tokens": u.get("output_tokens", 0),
            "cache_creation_input_tokens": u.get("cache_creation_input_tokens", 0),
            "cache_read_input_tokens": u.get(
                "cache_read_input_tokens", u.get("cache_read_tokens", 0)
            ),
        }
    # opencode: per step_finish event tokens
    return {
        "total": u.get("total_tokens", 0),
        "input": u.get("input_tokens", 0),
        "output": u.get("output_tokens", 0),
        "reasoning": u.get("reasoning_tokens", 0),
        "cache": {"write": 0, "read": u.get("cache_read_tokens", 0)},
    }


def run_shell(cmd, cwd):
    """Run a scenario shell command for real; returns (rc, combined_out)."""
    try:
        p = subprocess.run(
            cmd, shell=True, cwd=cwd, capture_output=True, text=True, timeout=60
        )
        return p.returncode, (p.stdout + p.stderr).strip()
    except Exception as e:  # noqa: BLE001
        return 127, str(e)


def write_file(base, rel, content):
    """Write a scenario file into the worktree (final content; scenarios list
    entries in the order the model performs them, last write wins)."""
    path = os.path.join(base, rel)
    d = os.path.dirname(path)
    if d:
        os.makedirs(d, exist_ok=True)
    with open(path, "w", encoding="utf-8") as f:
        f.write(content)


def write_large_file(base, rel, mb, ch="x"):
    """Generate a worktree file of `mb` megabytes filled with `ch` (scenario
    key ``large_files``); the payload is produced at run time, not stored in
    scenarios.py."""
    path = os.path.join(base, rel)
    d = os.path.dirname(path)
    if d:
        os.makedirs(d, exist_ok=True)
    chunk = (ch[0] * (1024 * 1024)).encode("utf-8")
    whole = int(mb)
    with open(path, "wb") as f:
        for _ in range(whole):
            f.write(chunk)
        rest = int(round((mb - whole) * 1024 * 1024))
        if rest:
            f.write(chunk[:rest])


def todo_items(sc):
    """The scenario's to-do list as the engines' native TodoWrite input: a list
    of {content, status} (the native format has no per-item id)."""
    return [{"content": t.get("content", ""), "status": t.get("status", "")}
            for t in (sc or {}).get("todos") or []]


def new_session_id(prefix):
    return prefix + uuid.uuid4().hex[:12]


def new_conversation_id():
    return str(uuid.uuid4())


def session_state_dir():
    return os.environ.get(
        "MOCK_ENGINE_STATE_DIR",
        os.path.join(os.path.expanduser("~"), ".kubeadp-mock", "sessions"),
    )


def _session_state_path(session_id):
    safe = re.sub(r"[^a-zA-Z0-9_.\-]", "_", session_id)
    return os.path.join(session_state_dir(), safe + ".json")


def record_session_scenario(session_id, scen_name, scenario):
    """Persist a persistent_stall scenario for a session/conversation so a
    resumed turn with no scenario in the prompt stalls again."""
    if not session_id or not scen_name or not (scenario or {}).get("persistent_stall"):
        return
    try:
        os.makedirs(session_state_dir(), exist_ok=True)
        with open(_session_state_path(session_id), "w", encoding="utf-8") as f:
            json.dump({"scenario": scen_name}, f)
    except OSError:
        pass


def resolve_scenario(scen_name, session_id, scenarios_mod):
    """Return (scen_name, scenario_dict), falling back to the persisted
    session scenario when resuming without an explicit scenario in the prompt."""
    if not scen_name and session_id:
        try:
            with open(_session_state_path(session_id), "r", encoding="utf-8") as f:
                data = json.load(f)
            scen_name = data.get("scenario") or None
        except (OSError, ValueError):
            pass
    return scen_name, scenarios_mod.get(scen_name)


def die(code, msg=None):
    if msg:
        sys.stderr.write(msg.rstrip("\n") + "\n")
        sys.stderr.flush()
    sys.exit(code)
