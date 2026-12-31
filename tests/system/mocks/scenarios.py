"""Scripted scenario contract shared by all three mock engines.

A scenario is named in the job prompt (or session first message) as
``scenario:<name>``. The mocks execute the scenario's work for real where it
says so (files are written into the worktree, shell commands really run) and
report the engine-native event stream, usage and status defined here.

Usage numbers are fixed so a case can compare the reported usage against the
worker's quota ledger / API instead of merely checking that usage exists.

Exemption policy: none. Every scenario below passes on a correct product;
there are no known-failure markers in this release.
"""

SCENARIOS = {
    # J1: job that changes files. The engine really writes the files below,
    # then reports the result text. Usage is the fixed J1 block.
    "j1_edit": {
        "description": "write+edit named files with known content",
        "files": [
            # The model writes plan.md then edits it (adds step three); the
            # final content is what a case asserts against.
            ("notes/plan.md", "# Plan\n\n- step one\n- step two\n- step three\n"),
            ("src/main.py", "print('hello kubeadp')\n"),
        ],
        "result_text": "Created and edited notes/plan.md, wrote src/main.py.",
        "status": "success",
        "usage": {
            "input_tokens": 1200,
            "output_tokens": 300,
            "thinking_tokens": 150,
            "cache_read_tokens": 500,
            "total_tokens": 1700,
        },
        "model": "mock-model-a",
    },
    # J1 retry/fork variants reuse j1_edit work but different result text.
    "j1_edit_retry": {
        "description": "second attempt of j1_edit (used after retry banner)",
        "files": [
            ("notes/plan.md", "# Plan\n\n- step one\n- step two\n- step three\n- step four (retry)\n"),
        ],
        "result_text": "Retry completed: appended step four (retry).",
        "status": "success",
        "usage": {
            "input_tokens": 400,
            "output_tokens": 100,
            "thinking_tokens": 0,
            "cache_read_tokens": 200,
            "total_tokens": 700,
        },
        "model": "mock-model-a",
    },
    # J1 discard: job writes one scratch file and one kept file; the discard
    # action must remove only the scratch file (verified against pod truth).
    "j1_discard": {
        "description": "write a scratch file and a kept file for the discard case",
        "files": [
            ("scratch.tmp", "scratch content to be discarded\n"),
            ("notes/plan.md", "# Plan\n\n- keep this\n"),
        ],
        "result_text": "Wrote scratch.tmp and notes/plan.md.",
        "status": "success",
        "usage": {
            "input_tokens": 500,
            "output_tokens": 120,
            "thinking_tokens": 0,
            "cache_read_tokens": 0,
            "total_tokens": 620,
        },
        "model": "mock-model-a",
    },
    # J2: to-do list + messages.
    "j2_todos": {
        "description": "write a to-do list and report it",
        "todos": [
            {"id": "t1", "content": "write plan file", "status": "completed"},
            {"id": "t2", "content": "implement feature", "status": "in_progress"},
            {"id": "t3", "content": "run tests", "status": "pending"},
        ],
        "files": [
            ("todos.md", "1. write plan file (done)\n2. implement feature\n3. run tests\n"),
        ],
        "result_text": "Todo list updated: 1 completed, 1 in progress, 1 pending.",
        "status": "success",
        "usage": {
            "input_tokens": 800,
            "output_tokens": 200,
            "thinking_tokens": 0,
            "cache_read_tokens": 100,
            "total_tokens": 1100,
        },
        "model": "mock-model-a",
    },
    # J2: stall - emit some output, then stop producing anything (the
    # product's stall detection must fire).
    "j2_stall": {
        "description": "emit one step then stall silently",
        "files": [],
        "result_text": None,
        "status": "stall",
        "stall_after_ms": 1500,
        "usage": {"input_tokens": 100, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # J5: persistent stall - stalls on the initial turn AND on any resumed
    # turn of the same conversation/session when no new scenario is named.
    "j5_stall": {
        "description": "emit one step then stall silently on every resumed turn",
        "files": [],
        "result_text": None,
        "status": "stall",
        "persistent_stall": True,
        "stall_after_ms": 1500,
        "usage": {"input_tokens": 100, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # J4: a job that holds its capacity slot (the engine goes silent and the
    # run stays Running) so capacity/queueing can be observed deterministically.
    "j4_busy": {
        "description": "stay running (hold the capacity slot)",
        "files": [],
        "result_text": None,
        "status": "stall",
        "stall_after_ms": 100,
        "usage": {"input_tokens": 100, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # J4: timeout - a long-running job (the engine goes silent, the run never
    # reaches a terminal status) that outlives Job.spec.timeout. The controller
    # must stop it (Stopped/Timeout), not let it run forever.
    "j4_timeout": {
        "description": "run long (silent), outlives the job timeout",
        "files": [],
        "result_text": None,
        "status": "stall",
        "stall_after_ms": 1500,
        "usage": {"input_tokens": 100, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # J5: model 500 error.
    "j5_model_error": {
        "description": "fail with a provider 500",
        "files": [],
        "error": "Internal server error from provider (500)",
        "status": "error",
        "usage": {"input_tokens": 50, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # J5/J9: quota exhaustion (429) - must classify QuotaExhausted, not Failed.
    "j5_quota": {
        "description": "fail with a 429 quota error",
        "files": [],
        "error": "429 Too Many Requests: rate limit exceeded, quota exceeded for plan",
        "status": "quota",
        "usage": {"input_tokens": 60, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # J1 shell: run a command for real and report its output.
    "j1_shell": {
        "description": "run a shell command, report its output",
        "shell": "echo kubeadp-shell-ok > shell-out.txt && cat shell-out.txt",
        "files": [],
        "result_text": "kubeadp-shell-ok",
        "status": "success",
        "usage": {"input_tokens": 300, "output_tokens": 50, "total_tokens": 350},
        "model": "mock-model-a",
    },
    # J3: sub-task spawn - report that a sub task was started.
    "j3_subtask": {
        "description": "spawn a sub task and report its id",
        "files": [
            ("subtask.md", "sub task: build index\n"),
        ],
        "result_text": "Sub task started: build index.",
        "status": "success",
        "subtask": "build-index",
        "usage": {"input_tokens": 500, "output_tokens": 120, "total_tokens": 620},
        "model": "mock-model-a",
    },
    # J9: usage reporting with cache, for quota ledger equality checks.
    "j9_usage": {
        "description": "report fixed usage incl. cache read",
        "files": [
            ("usage.md", "usage probe\n"),
        ],
        "result_text": "Usage probe complete.",
        "status": "success",
        "usage": {
            "input_tokens": 2048,
            "output_tokens": 256,
            "thinking_tokens": 128,
            "cache_read_tokens": 4096,
            "total_tokens": 6528,
        },
        "model": "mock-model-b",
    },
    # J6-07 (KA-123): a job whose model writes NO to-do list. The structured
    # /todo endpoint must return an empty list (not a stale/foreign list and not
    # an error). The model does one bit of file work and reports it.
    "j6_todo_empty": {
        "description": "do file work but never write a to-do list",
        "files": [
            ("todo-empty.md", "work without a todo list\n"),
        ],
        "result_text": "Worked without a to-do list.",
        "status": "success",
        "usage": {
            "input_tokens": 200,
            "output_tokens": 40,
            "thinking_tokens": 0,
            "cache_read_tokens": 0,
            "total_tokens": 240,
        },
        "model": "mock-model-a",
    },
    # J10: question - the model asks a question (no terminal result).
    "j10_question": {
        "description": "ask a question, no final answer",
        "files": [],
        "result_text": "Which environment should I target: dev or stage?",
        "status": "success",
        "usage": {"input_tokens": 90, "output_tokens": 40, "total_tokens": 130},
        "model": "mock-model-a",
    },
    # J17: large artifacts (busy working day). The mock generates the
    # payloads at run time (log text events / generated worktree files);
    # nothing large is stored in this file.
    "j17_large_log": {
        "description": "emit a 50 MB engine log (64 KiB text events)",
        "files": [],
        "log_mb": 50,
        "result_text": "logged 50 megabytes",
        "status": "success",
        "usage": {"input_tokens": 2000, "output_tokens": 5000, "total_tokens": 7000},
        "model": "mock-model-a",
    },
    "j17_large_diff": {
        "description": "write one 5 MB file (a ~5 MB worktree diff)",
        "files": [],
        "large_files": [{"path": "big/diff-source.txt", "mb": 5, "ch": "a"}],
        "result_text": "wrote a 5 megabyte file",
        "status": "success",
        "usage": {"input_tokens": 900, "output_tokens": 100, "total_tokens": 1000},
        "model": "mock-model-a",
    },
    "j17_large_file": {
        "description": "write one 20 MB worktree file",
        "files": [],
        "large_files": [{"path": "big/file-20m.bin", "mb": 20, "ch": "b"}],
        "result_text": "wrote a 20 megabyte file",
        "status": "success",
        "usage": {"input_tokens": 900, "output_tokens": 100, "total_tokens": 1000},
        "model": "mock-model-a",
    },
    # J17 F: the model answers slowly (real run: the job takes at least the
    # delay; fake mode completes instantly).
    "j461_slow_fail": {
        "description": "answer slowly and then fail (long enough to pause in)",
        "files": [],
        "delay_s": 20,
        "error": "the engine failed after a long turn",
        "status": "error",
        "usage": {"input_tokens": 300, "output_tokens": 100, "total_tokens": 400},
    },
    "j17_slow": {
        "description": "answer slowly (the mock sleeps before the turn ends)",
        "files": [],
        "delay_s": 12,
        "result_text": "finally answered",
        "status": "success",
        "usage": {"input_tokens": 300, "output_tokens": 100, "total_tokens": 400},
        "model": "mock-model-a",
    },
    # J17 F: the model breaks in the middle of a turn with a provider 429
    # AFTER emitting events (not a quota error: classifies JobFailed, not
    # QuotaExhausted).
    "j17_midturn_429": {
        "description": "emit events, then fail with a provider 429 mid-turn",
        "files": [],
        "after_events": 3,
        "error": "429 Too Many Requests from provider: slow down",
        "status": "error",
        "usage": {"input_tokens": 150, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # Default / unknown: minimal successful no-op.
    "noop": {
        "description": "minimal successful no-op",
        "files": [],
        "result_text": "done",
        "status": "success",
        "usage": {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15},
        "model": "mock-model-a",
    },
}

# Fault-injected stub scenario: everything empty / zero. A correct case must
# FAIL when the only thing it can observe is this.
STUB_SCENARIO = {
    "description": "fault-injected stub: empty lists, zero values, 200 {}",
    "files": [],
    "todos": [],
    "result_text": "",
    "status": "stub-empty",
    "usage": {},
    "model": "",
}


def get(name):
    if name is None:
        return SCENARIOS["noop"]
    return SCENARIOS.get(name, SCENARIOS["noop"])
