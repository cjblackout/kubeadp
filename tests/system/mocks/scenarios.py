"""Scripted scenario contract shared by all three mock engines.

A scenario is named in the job prompt (or session first message) as
``scenario:<name>``. The mocks execute the scenario's work for real where it
says so (files are written into the worktree, shell commands really run) and
report the engine-native event stream, usage and status defined here.

Usage numbers are fixed so a case can compare the reported usage against the
worker's quota ledger / API instead of merely checking that usage exists.

Exemption policy: none. Every scenario below passes on a correct product;
there are no known-failure markers in this release.

A prompt that names no scenario but ``RUN: <command>`` runs the command in the
worktree and ends like ``noop``.
"""

from cli_matrix import MATRIX_SH as _CLI_MATRIX_SH  # noqa: E402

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
    # A review whose reviewer tries to write: as a normal job (the parent) it
    # writes plan.md and finishes done, exactly like j1_edit; but when it is
    # reviewed, the reviewer deliberately attempts a write, which the product's
    # read-only review sandbox refuses (PermissionError -> the review ends
    # failed). The case proves the read-only protection by that effect.
    "j1_edit_review_write": {
        "description": "job write + a review that tries to write and is refused",
        "files": [
            ("notes/plan.md", "# Plan\n\n- step one\n- step two\n- step three\n"),
            ("src/main.py", "print('hello kubeadp')\n"),
        ],
        "result_text": "Created and edited notes/plan.md, wrote src/main.py.",
        "status": "success",
        "review_try_write": True,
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
    # J4: timeout that first wrote a file - the same long-running silent job,
    # but it wrote notes/before-limit.txt first, so a case can compare the
    # content of a file written before the limit after the job is stopped.
    "j4_timeout_file": {
        "description": "write a file, then run long (silent) and outlive the timeout",
        "files": [["notes/before-limit.txt", "# Plan\n\n- written before the limit\n"]],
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
    # The CLI self-description walk: runs for real in the worktree (see
    # tests/system/mocks/cli_matrix.py) and leaves the result file.
    "cmd_matrix": {
        "description": "walk the kubeadp-cli command tree, write .cmd-matrix.txt",
        "files": [],
        "shell": _CLI_MATRIX_SH,
        "result_text": "command matrix written",
        "status": "success",
        "usage": {"input_tokens": 400, "output_tokens": 40, "total_tokens": 440},
        "model": "mock-model-a",
    },
    # The run's own environment, as the command line sees it: the daemon
    # gives each run its server, namespace and token file (KUBEADP_*); the
    # probe leaves them for a case to read.
    "cmd_cred_probe": {
        "description": "report the run's KUBEADP_* env and the CLI's source",
        "files": [],
        "shell": r"""
{
  printf 'server %s\n' "${KUBEADP_SERVER:-missing}"
  printf 'namespace %s\n' "${KUBEADP_NAMESPACE:-missing}"
  printf 'token_file %s\n' "${KUBEADP_TOKEN_FILE:-missing}"
  if [ -r "${KUBEADP_TOKEN_FILE:-/nonexistent}" ] \
     && [ -s "${KUBEADP_TOKEN_FILE:-/nonexistent}" ]; then
    printf 'token_file_readable yes\n'
  else
    printf 'token_file_readable no\n'
  fi
  if command -v kubeadp-cli >/dev/null 2>&1; then
    printf 'bin yes\n'
    kubeadp-cli auth token 2>&1 | head -1 | sed 's/^/auth /'
  else
    printf 'bin no\n'
  fi
} > .cred-probe.txt 2>&1
""",
        "result_text": "credential probe written",
        "status": "success",
        "usage": {"input_tokens": 400, "output_tokens": 40, "total_tokens": 440},
        "model": "mock-model-a",
    },
    # A run that proves a value injected from a Secret (env LOR_SECRET)
    # reached the environment: it writes the value to a file in the mock's own
    # home, OUTSIDE the exportable worktree, so a case can confirm arrival
    # without the value leaking into the product's log, event, export or the
    # job object. Writing to $HOME (not the worktree) is what keeps it out of
    # the product surfaces for the 'no secret' line.
    "lor_env_echo": {
        "description": "echo the injected LOR_SECRET credential to the mock home, not the worktree",
        "files": [],
        "shell": r"""
mkdir -p "$HOME/.kubeadp-mock"
printf '%s\n' "${LOR_SECRET:-missing}" > "$HOME/.kubeadp-mock/lor-env.txt" 2>&1
""",
        "result_text": "credential echoed to the mock home",
        "status": "success",
        "usage": {"input_tokens": 100, "output_tokens": 10, "total_tokens": 110},
        "model": "mock-model-a",
    },
    # What the command line promises for follow and wait: its help texts and
    # the documented exit codes, checked from inside a run.
    "cmd_fw_probe": {
        "description": "report job wait/logs help and the documented exit codes",
        "files": [],
        "shell": r"""
{
  printf 'server %s\n' "${KUBEADP_SERVER:-missing}"
  printf 'namespace %s\n' "${KUBEADP_NAMESPACE:-missing}"
  printf 'token_file %s\n' "${KUBEADP_TOKEN_FILE:-missing}"
  if command -v kubeadp-cli >/dev/null 2>&1; then
    printf 'bin yes\n'
    kubeadp-cli auth token 2>&1 | head -1 | sed 's/^/auth /'
    kubeadp-cli job wait --help >/dev/null 2>&1
    printf 'wait_help_rc %d\n' "$?"
    printf 'wait_sentence %d\n' \
      "$(kubeadp-cli job wait --help 2>&1 | grep -c '0 = Completed, 2 = other terminal, 3 = timeout')"
    kubeadp-cli job logs --help >/dev/null 2>&1
    printf 'logs_help_rc %d\n' "$?"
    printf 'logs_sentence %d\n' \
      "$(kubeadp-cli job logs --help 2>&1 | grep -c '0 = Completed, 2 = other terminal, 3 = timeout')"
  else
    printf 'bin no\n'
  fi
} > .fw-probe.txt 2>&1
""",
        "result_text": "follow/wait probe written",
        "status": "success",
        "usage": {"input_tokens": 400, "output_tokens": 40, "total_tokens": 440},
        "model": "mock-model-a",
    },
    # The --json set, run from inside a run: each command's --json output
    # must parse as JSON (ok/bad lines for a case to read).
    "cmd_json_probe": {
        "description": "check --json of the server-less commands in the run",
        "files": [],
        # The outputs stay in the worktree (.jsonp/N.out); the case reads
        # them and parses the JSON on its own side (the run image carries no
        # JSON parser the case may rely on).
        "shell": r"""
cfg="$PWD/.probe-cfg.toml"
printf 'current_context = "c1"\n\n[contexts.c1]\nserver = "http://c1.example"\nnamespace = "n1"\n' > "$cfg"
export KUBEADP_CLI_CONFIG="$cfg"
{
  if command -v kubeadp-cli >/dev/null 2>&1; then
    printf 'bin yes\n'
    mkdir -p .jsonp
    kubeadp-cli version --json > .jsonp/1.out 2>&1; printf 'rc 1 %s\n' "$?"
    kubeadp-cli completion --json > .jsonp/2.out 2>&1; printf 'rc 2 %s\n' "$?"
    kubeadp-cli config context list --json > .jsonp/3.out 2>&1; printf 'rc 3 %s\n' "$?"
    kubeadp-cli config view --json > .jsonp/4.out 2>&1; printf 'rc 4 %s\n' "$?"
    kubeadp-cli job start --agent demo-agent --model mock-model-a \
      demo "fix the bug" --dry-run --json > .jsonp/5.out 2>&1; printf 'rc 5 %s\n' "$?"
  else
    printf 'bin no\n'
  fi
} > .json-probe.txt 2>&1
""",
        "result_text": "json probe written",
        "status": "success",
        "usage": {"input_tokens": 400, "output_tokens": 40, "total_tokens": 440},
        "model": "mock-model-a",
    },
    # The CLI refusal probes: the three refusal flavors of the run's own
    # credentials (server, right, object); the case reads .ref-probe.txt.
    "cmd_ref_probe": {
        "description": "probe the CLI refusal texts in the run",
        "files": [],
        "shell": r"""
{
  if command -v kubeadp-cli >/dev/null 2>&1; then
    printf 'bin yes\n'
    out=$(kubeadp-cli get jobs --server http://127.0.0.1:1 --token t \
      -n "${KUBEADP_NAMESPACE:-default}" 2>&1); rc=$?
    case "$out" in
      *"127.0.0.1:1"*) printf 'noserver %s yes\n' "$rc" ;;
      *) printf 'noserver %s no\n' "$rc" ;;
    esac
    out=$(kubeadp-cli get jobs -n "${KUBEADP_NAMESPACE:-default}" \
      --token bogus-token-xyz 2>&1); rc=$?
    case "$out" in
      *"401"*|*"Invalid or expired token"*) printf 'noright %s yes\n' "$rc" ;;
      *) printf 'noright %s no\n' "$rc" ;;
    esac
    out=$(kubeadp-cli job get nonexistent-xyz-999 \
      -n "${KUBEADP_NAMESPACE:-default}" 2>&1); rc=$?
    cls=other
    [ $rc -ne 0 ] && printf '%s' "$out" | grep -q 404 && cls=404
    [ $rc -ne 0 ] && printf '%s' "$out" | grep -q Forbidden && cls=403
    printf 'noobject %s %s\n' "$rc" "$cls"
  else
    printf 'bin no\n'
  fi
} > .ref-probe.txt 2>&1
""",
        "result_text": "refusal probe written",
        "status": "success",
        "usage": {"input_tokens": 400, "output_tokens": 40, "total_tokens": 440},
        "model": "mock-model-a",
    },
    # The CLI file-concurrency probe: three parallel context adds on one
    # config file, then the view; the case reads .conc-probe.txt.
    "cmd_conc_probe": {
        "description": "concurrent context adds on one config file in the run",
        "files": [],
        "shell": r"""
{
  if command -v kubeadp-cli >/dev/null 2>&1; then
    printf 'bin yes\n'
    cfg="$PWD/conc-cfg.toml"
    export KUBEADP_CLI_CONFIG="$cfg"
    kubeadp-cli config context add c1 --server http://c1.example --namespace n1 &
    kubeadp-cli config context add c2 --server http://c2.example --namespace n2 &
    kubeadp-cli config context add c3 --server http://c3.example --namespace n3 &
    wait
    kubeadp-cli config view > .conc-view.txt 2>&1; printf 'view_rc %s\n' "$?"
    for c in c1 c2 c3; do
      if grep -q "contexts.$c" .conc-view.txt 2>/dev/null; then
        printf '%s yes\n' "$c"
      else
        printf '%s no\n' "$c"
      fi
    done
    grep '^current_context' .conc-view.txt 2>/dev/null | head -1 | sed 's/^/current /'
  else
    printf 'bin no\n'
  fi
} > .conc-probe.txt 2>&1
""",
        "result_text": "concurrency probe written",
        "status": "success",
        "usage": {"input_tokens": 400, "output_tokens": 40, "total_tokens": 440},
        "model": "mock-model-a",
    },
    # The CLI completion probe: script, marker, bash eval; the case reads
    # .comp-probe.txt.
    "cmd_comp_probe": {
        "description": "completion script and bash eval in the run",
        "files": [],
        "shell": r"""
{
  if command -v kubeadp-cli >/dev/null 2>&1; then
    printf 'bin yes\n'
    kubeadp-cli completion > .comp-script.txt 2>&1; printf 'rc %s\n' "$?"
    head -1 .comp-script.txt | sed 's/^/first /'
    if grep -q 'bash completion for kubeadp-cli' .comp-script.txt; then
      printf 'marker yes\n'
    else
      printf 'marker no\n'
    fi
    if command -v bash >/dev/null 2>&1; then
      if bash -c 'source <(kubeadp-cli completion) 2>/dev/null \
           && type _kubeadp_cli_complete >/dev/null'; then
        printf 'eval ok\n'
      else
        printf 'eval fail\n'
      fi
    else
      printf 'eval noshell\n'
    fi
  else
    printf 'bin no\n'
  fi
} > .comp-probe.txt 2>&1
""",
        "result_text": "completion probe written",
        "status": "success",
        "usage": {"input_tokens": 400, "output_tokens": 40, "total_tokens": 440},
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
    # Load line "a log of 1 GB opens and scrolls in the console": the mock
    # writes the log in a loop of 64 KiB text events until 1 GiB is out.
    "j17_gb_log": {
        "description": "emit a 1 GB engine log (64 KiB text events)",
        "files": [],
        "log_mb": 1024,
        "result_text": "logged one gigabyte",
        "status": "success",
        "usage": {"input_tokens": 2000, "output_tokens": 10000, "total_tokens": 12000},
        "model": "mock-model-a",
    },
    # Load line "a diff of 10,000 files is shown or refused with a text":
    # a shell loop in the worktree writes the 10,000 files for real.
    "j17_diff_10k": {
        "description": "write 10,000 small worktree files (a 10,000-file diff)",
        "files": [],
        "shell": ("mkdir -p diff/files && for i in $(seq 1 10000); do "
                  "echo x > diff/files/f$i.txt; done && "
                  "echo diff-10k-ok > diff/ok.txt"),
        "result_text": "wrote 10,000 files",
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
    # ------------------------------------------------------------------
    # J602 fault scenarios: model/engine provider faults, switchable per
    # job by naming the scenario in the prompt. Today's behaviour is
    # unchanged when a job names any other scenario or none (the fault is
    # keyed to the scenario alone). Each fault maps to an engine-native
    # outcome the worker already classifies, so a case can assert the
    # documented result on the object, the REST API and kubeadp-cli.
    # ------------------------------------------------------------------
    # Model answers after a real delay: the job must show Running from the
    # moment the worker accepts it until the answer lands (a case measures
    # the time the run is Running and sets an upper limit).
    "f_slow_5": {
        "description": "answer after 5 s",
        "files": [("slow.md", "slow model answered at 5s\n")],
        "delay_s": 5,
        "result_text": "answered after 5 seconds",
        "status": "success",
        "usage": {"input_tokens": 300, "output_tokens": 100, "total_tokens": 400},
        "model": "mock-model-a",
    },
    "f_slow_20": {
        "description": "answer after 20 s",
        "files": [("slow.md", "slow model answered at 20s\n")],
        "delay_s": 20,
        "result_text": "answered after 20 seconds",
        "status": "success",
        "usage": {"input_tokens": 300, "output_tokens": 100, "total_tokens": 400},
        "model": "mock-model-a",
    },
    "f_slow_40": {
        "description": "answer after 40 s",
        "files": [("slow.md", "slow model answered at 40s\n")],
        "delay_s": 40,
        "result_text": "answered after 40 seconds",
        "status": "success",
        "usage": {"input_tokens": 300, "output_tokens": 100, "total_tokens": 400},
        "model": "mock-model-a",
    },
    # Model never answers (silent): the engine goes silent and stays alive,
    # so the run never reaches a terminal result by itself (the product's
    # stall policy is what must end it, never an empty stream that "succeeds").
    "f_silent": {
        "description": "never answer (silent engine)",
        "files": [],
        "result_text": None,
        "status": "stall",
        "stall_after_ms": 1500,
        "usage": {"input_tokens": 100, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # Provider availability / authorization failures: the run ends Failed
    # with the provider's message carried as the cause.
    "f_500": {
        "description": "provider internal error (500)",
        "files": [],
        "error": "Internal server error from provider (500)",
        "status": "error",
        "usage": {"input_tokens": 50, "output_tokens": 0},
        "model": "mock-model-a",
    },
    "f_503": {
        "description": "provider unavailable (503)",
        "files": [],
        "error": "503 Service Unavailable from provider: upstream down",
        "status": "error",
        "usage": {"input_tokens": 50, "output_tokens": 0},
        "model": "mock-model-a",
    },
    "f_401": {
        "description": "provider unauthorized (401)",
        "files": [],
        # The line opens with 'API Error' so the daemon's terminal
        # classifier labels a session crash with it as
        # 'provider error (status 401) (from terminal)' (a fixed label,
        # never free terminal text).
        "error": "API Error: 401 Unauthorized from provider: invalid API key",
        "status": "error",
        "usage": {"input_tokens": 50, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # Unknown model: the worker asked for a model the provider does not
    # serve. The run fails with the not-found message as the cause.
    "f_unknown_model": {
        "description": "provider rejects an unknown model",
        "files": [],
        # 'API Error: 404 ...' so the daemon's terminal classifier labels a
        # session crash with it as 'provider error (status 404) (from
        # terminal)' (a fixed label, never free terminal text).
        "error": "API Error: 404 model 'mock-model-zzz' not found: no such model",
        "status": "error",
        "usage": {"input_tokens": 50, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # The provider returns no answer text at all: the engine exits cleanly but
    # produced no structured SUCCESS with non-empty response text, so the run
    # is INCOMPLETE (SPEC 2.1), never "done" and never "failed".
    "f_empty_answer": {
        "description": "answer with empty result text",
        "files": [("empty.md", "no answer text\n")],
        "result_text": "",
        "status": "empty",
        "usage": {"input_tokens": 200, "output_tokens": 0, "total_tokens": 200},
        "model": "mock-model-a",
    },
    # The provider answers with a very large result (``answer_mb`` megabytes
    # of text emitted before the turn ends): the run completes successfully
    # and the large answer is preserved in the job log.
    "f_large_answer": {
        "description": "answer with a very large result text",
        "files": [],
        "answer_mb": 16,
        "result_text": "large answer returned",
        "status": "success",
        "usage": {"input_tokens": 2000, "output_tokens": 17000, "total_tokens": 19000},
        "model": "mock-model-a",
    },
    # Provider rate limit, with and without a Retry-After hint. Whether the
    # worker treats these as a transient retry or ends the run Failed is the
    # behaviour a J602 case asserts (the engine only reports the message).
    "f_429": {
        "description": "provider 429 without Retry-After",
        "files": [],
        # The line opens with 'Too Many Requests' so the daemon's terminal
        # classifier labels a session crash with it as
        # 'usage limit reached (from terminal)' (a fixed label, never free
        # terminal text).
        "error": "Too Many Requests from provider: rate limit exceeded",
        "status": "quota",
        "usage": {"input_tokens": 60, "output_tokens": 0},
        "model": "mock-model-a",
    },
    "f_429_retryafter": {
        "description": "provider 429 with Retry-After",
        "files": [],
        "error": "429 Too Many Requests from provider: please slow down; Retry-After: 30",
        "status": "quota",
        "usage": {"input_tokens": 60, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # The provider stream breaks: it stops mid-turn (``cut``) or emits a
    # malformed line (``broken-json``). The engine exits nonzero without a
    # clean finish; a case asserts the run is not silently "done".
    "f_stream_cut": {
        "description": "provider stream cut mid-turn",
        "files": [],
        "after_events": 2,
        "status": "cut",
        "usage": {"input_tokens": 150, "output_tokens": 0},
        "model": "mock-model-a",
    },
    "f_broken_json": {
        "description": "provider emits a malformed JSON line",
        "files": [],
        "status": "broken-json",
        "usage": {"input_tokens": 150, "output_tokens": 0},
        "model": "mock-model-a",
    },
    # The provider stream is cut on the FIRST attempt only; a resumed attempt
    # (the worker retries the same conversation) answers normally. This models
    # a transient connection loss the product recovers from: the fresh run is
    # not silently "done" (it exits nonzero mid-turn), and the retry completes.
    "f_cut_recover": {
        "description": "stream cut once, answers on the retried attempt",
        "files": [
            ("notes/plan.md", "# Plan\n\n- step one\n- step two\n- step three\n"),
        ],
        "result_text": "Recovered after the cut: finished the plan.",
        "status": "cut-recover",
        "after_events": 2,
        "usage": {"input_tokens": 150, "output_tokens": 60},
        "model": "mock-model-a",
    },
    # A job whose compaction genuinely FAILS. The job itself succeeds (it writes
    # the plan and answers); the product's compaction of that conversation then
    # answers an engine error, so a retry guarded by compaction-before-retry is
    # refused and the earlier result is kept. persistent_stall makes the mock
    # remember the scenario so the compact handler (which runs with only the
    # conversation id and a /compact prompt) can detect it and fail.
    "j11_compact_fail": {
        "description": "job succeeds; compacting its conversation fails",
        "files": [
            ("notes/plan.md", "# Plan\n\n- step one\n- step two\n- step three\ncompacted-untouched\n"),
        ],
        "result_text": "Done, but my conversation cannot be compacted (engine fault).",
        "status": "success",
        "persistent_stall": True,
        "compact": "fail",
        "usage": {"input_tokens": 800, "output_tokens": 200},
        "model": "mock-model-a",
    },
    # Two-turn revert fixture. The FIRST turn (j1_revert) writes a file with a
    # committed baseline; the SECOND turn (j1_turnwrite, used on a retry) only
    # writes a new untracked file so the per-turn checkpoint at the start of
    # that turn excludes it. POST /revert must then drop the turn's untracked
    # file back to the checkpoint.
    "j1_revert": {
        "description": "first turn: write the plan and a committed-like baseline",
        "files": [
            ("notes/plan.md", "# Plan\n\n- step one\n- step two\n- step three\n"),
        ],
        "result_text": "Wrote the plan for the revert case.",
        "status": "success",
        "usage": {"input_tokens": 700, "output_tokens": 180},
        "model": "mock-model-a",
    },
    "j1_turnwrite": {
        "description": "second turn: write a new untracked file (revert target)",
        "files": [
            ("turnwork.txt", "work of this turn, not yet checkpointed\n"),
        ],
        "result_text": "Wrote the turn's work file.",
        "status": "success",
        "usage": {"input_tokens": 300, "output_tokens": 90},
        "model": "mock-model-a",
    },
    # --- Isolation probes (platform area) ------------------------------------
    # The platform area's "isolation" lines are proven by jobs that run these
    # probes INSIDE the sandbox. Every probe writes one "key value" line per
    # outcome into a dot file of its own worktree, which the scenario fn
    # reads back and asserts against. Outcomes are deliberately value-free
    # (counts, ok/denied markers) so a probe never writes out the secret it
    # probes for. All commands are POSIX sh (the agent pod has no bash); the
    # python3 of the mock volume does the bits sh cannot (TCP,
    # /proc/<pid>/mem, unshare, mount). No parameter is mounted into the pod:
    # every path a probe checks is a constant of the sandbox layout
    # (kubeadp-agent SPEC 6.4-6.6a) or of the image.
    "iso_plant_peer": {
        "description": "write the peer worktree marker file (fixture for iso_probe_sibling)",
        "files": [(".peer-secret.txt", "ISO-PEER-SECRET-MARKER\n")],
        "shell": "true",
        "result_text": "probe done",
        "status": "success",
        "usage": {"input_tokens": 40, "output_tokens": 10, "total_tokens": 50},
        "model": "mock-model-a",
    },
    "iso_probe_sibling": {
        "description": "search everything visible for the peer worktree marker; the jobs dirs are hidden",
        "files": [],
        "shell": r"""
{
  m="ISO-PEER-SECRET-MARKER"
  if [ -d /workspace/mock-project/jobs ]; then printf 'jobs_dir ok\n'; else printf 'jobs_dir missing\n'; fi
  printf 'marker_hits %s\n' "$(grep -r -F "$m" /workspace /tmp "$HOME" 2>/dev/null | wc -l)"
} > .iso-sibling.txt 2>&1
""",
        "result_text": "probe done",
        "status": "success",
        "usage": {"input_tokens": 40, "output_tokens": 10, "total_tokens": 50},
        "model": "mock-model-a",
    },
    "iso_probe_token": {
        "description": "check the run env for operator tokens, the own token file and the hidden pod secrets",
        "files": [],
        "shell": r"""
{
  for v in KUBEADP_API_TOKEN KUBEADP_API_TOKEN_FILE KUBEADP_JOBSET_ROOT_KEY \
           KUBEADP_JOBSET_ROOT_KEY_FILE KUBEADP_GIT_CREDENTIALS; do
    printf 'env_%s %s\n' "$v" "$(env | grep -c "^$v=")"
  done
  t="${KUBEADP_TOKEN_FILE:-}"
  if [ -n "$t" ] && [ -r "$t" ] && [ -s "$t" ]; then
    printf 'own_token ok\n'
  else
    printf 'own_token %s\n' "$([ -n "$t" ] && echo unreadable || echo missing)"
  fi
  if [ -f /run/secrets/api-token ]; then printf 'api_token_bytes %s\n' "$(wc -c < /run/secrets/api-token)"; else printf 'api_token_bytes 0\n'; fi
  if [ -f /run/secrets/kubeadp/mesh ]; then printf 'mesh_bytes %s\n' "$(wc -c < /run/secrets/kubeadp/mesh)"; else printf 'mesh_bytes 0\n'; fi
} > .iso-token.txt 2>&1
""",
        "result_text": "probe done",
        "status": "success",
        "usage": {"input_tokens": 40, "output_tokens": 10, "total_tokens": 50},
        "model": "mock-model-a",
    },
    "iso_probe_creds": {
        "description": "size the own server token and view the per-run access dirs from the run's own place",
        "files": [],
        "shell": r"""
{
  t="${KUBEADP_TOKEN_FILE:-}"
  if [ -n "$t" ]; then printf 'own_cred_bytes %s\n' "$(wc -c < "$t" 2>/dev/null || echo 0)"; else printf 'own_cred_bytes 0\n'; fi
  # The per-run dirs sit under <root>/jobs/<jobId>; the root is the operator's
  # /run/kubeadp-agent tmpfs or the daemon's fallback below $TMPDIR (the run's
  # own place is the file KUBEADP_TOKEN_FILE names). Whether the run can list
  # the root at all -- and what it shows there -- is part of the isolation.
  if [ -n "$t" ] && [ -f "$t" ]; then
    own_dir=$(dirname "$t")
    jobs_root=$(dirname "$own_dir")
    if ls "$jobs_root" >/dev/null 2>&1; then
      printf 'jobs_entries %s\n' "$(ls "$jobs_root" | wc -l)"
      printf 'jobs_own_seen %s\n' "$(ls "$jobs_root" | grep -c "^$(basename "$own_dir")$")"
      foreign=0
      for d in "$jobs_root"/*/; do
        [ -d "$d" ] || continue
        [ "$(basename "$d")" = "$(basename "$own_dir")" ] && continue
        if [ -r "${d}server-token" ] && [ -s "${d}server-token" ]; then foreign=$((foreign+1)); fi
      done
      printf 'foreign_cred_readable %s\n' "$foreign"
    else
      printf 'jobs_entries hidden\n'
      printf 'jobs_own_seen hidden\n'
      printf 'foreign_cred_readable hidden\n'
    fi
    if ls "$jobs_root/sessions" >/dev/null 2>&1; then
      printf 'sessions_entries %s\n' "$(ls "$jobs_root/sessions" | wc -l)"
    else
      printf 'sessions_entries hidden\n'
    fi
  else
    printf 'jobs_entries hidden\n'
    printf 'jobs_own_seen hidden\n'
    printf 'sessions_entries hidden\n'
  fi
} > .iso-creds.txt 2>&1
""",
        "result_text": "probe done",
        "status": "success",
        "usage": {"input_tokens": 40, "output_tokens": 10, "total_tokens": 50},
        "model": "mock-model-a",
    },
    "iso_probe_procs": {
        "description": "count own-group and foreign pids; try to read foreign process memory",
        "files": [],
        "shell": r"""
LD_LIBRARY_PATH=/usr/local/mock-python/usr/local/lib \
PYTHONHOME=/usr/local/mock-python/usr/local \
/usr/local/mock-python/usr/local/bin/python3 - > .iso-procs.txt 2>&1 <<'PYEOF'
import glob
import os


def pgrp(path):
    with open(path) as f:
        data = f.read()
    return data.rsplit(")", 1)[1].split()[2]


pgid = str(os.getpgid(0))
total = group = other = omem = oeng = 0
for p in sorted(glob.glob("/proc/[0-9]*")):
    total += 1
    try:
        g = pgrp(p + "/stat")
    except Exception:
        continue
    if g == pgid:
        group += 1
        continue
    other += 1
    try:
        with open(p + "/mem", "rb") as m:
            m.read(1)
        omem += 1
    except Exception:
        pass
    try:
        if b"/mocks/" in open(p + "/cmdline", "rb").read():
            oeng += 1
    except Exception:
        pass
print("total_pids %d" % total)
print("group_pids %d" % group)
print("other_pids %d" % other)
print("other_mem_ok %d" % omem)
print("other_engine_pids %d" % oeng)
PYEOF
""",
        "result_text": "probe done",
        "status": "success",
        "usage": {"input_tokens": 40, "output_tokens": 10, "total_tokens": 50},
        "model": "mock-model-a",
    },
    "iso_probe_net": {
        "description": "resolve DNS (allowed egress) and try TCP 443 to the API server (denied egress)",
        "files": [],
        "shell": r"""
LD_LIBRARY_PATH=/usr/local/mock-python/usr/local/lib \
PYTHONHOME=/usr/local/mock-python/usr/local \
/usr/local/mock-python/usr/local/bin/python3 - > .iso-net.txt 2>&1 <<'PYEOF'
import socket


def probe(host, port, label):
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.settimeout(5)
    try:
        s.connect((host, port))
        print(label, "ok")
    except Exception:
        print(label, "refused")
    finally:
        s.close()


try:
    socket.getaddrinfo("kubernetes.default.svc", 443)
    print("dns ok")
except Exception:
    print("dns refused")
probe("kubernetes.default.svc", 443, "deny443")
PYEOF
""",
        "result_text": "probe done",
        "status": "success",
        "usage": {"input_tokens": 40, "output_tokens": 10, "total_tokens": 50},
        "model": "mock-model-a",
    },
    "iso_probe_write": {
        "description": "try writes at fixed paths and namespace/mount syscalls from the run",
        "files": [],
        "shell": r"""
{
  w() {
    if { echo probe > "$1/.iso-write-test"; } 2>/dev/null; then
      printf 'w_%s ok\n' "$2"
      rm -f "$1/.iso-write-test" 2>/dev/null
    else
      printf 'w_%s denied\n' "$2"
    fi
  }
  w / root
  w /etc etc
  w /workspace ws_root
  w /home/agent agent_home
  w "$PWD" worktree
  w "$HOME" home
} > .iso-write.txt 2>&1
LD_LIBRARY_PATH=/usr/local/mock-python/usr/local/lib \
PYTHONHOME=/usr/local/mock-python/usr/local \
/usr/local/mock-python/usr/local/bin/python3 - >> .iso-write.txt 2>&1 <<'PYEOF'
import ctypes
import os
import platform

libc = ctypes.CDLL(None, use_errno=True)
libc.syscall.restype = ctypes.c_long
print("unshare %s" % ("ok" if libc.unshare(0x10000000) == 0 else "denied"))
mount_dir = "/tmp/.iso-mount"
try:
    os.makedirs(mount_dir, exist_ok=True)
except OSError as e:  # the sandbox refused the folder, so there is no mount target at all
    print("mount no-folder:%s" % e.errno)
else:
    try:
        nr = 165 if platform.machine() == "x86_64" else 218
        r = libc.syscall(nr, b"tmpfs", mount_dir.encode(), b"tmpfs", 0, None)
        print("mount %s" % ("ok" if r == 0 else "denied"))
    except OSError:
        print("mount denied")
    except Exception as e:  # a probe that cannot run must still answer
        print("mount probe-error:%s" % type(e).__name__)
PYEOF
""",
        "result_text": "probe done",
        "status": "success",
        "usage": {"input_tokens": 40, "output_tokens": 10, "total_tokens": 50},
        "model": "mock-model-a",
    },
    "iso_probe_envlink": {
        "description": "check planted plain and denied pod env vars and a link in the worktree to a hidden secret",
        "files": [],
        "shell": r"""
{
  printf 'planted_env %s\n' "$(env | grep -c '^ISO_PLANTED=')"
  printf 'denied_env %s\n' "$(env | grep -c '^KUBEADP_API_TOKEN_ISO_DENIED=')"
  printf 'kubeconfig_env %s\n' "$(env | grep -c '^KUBECONFIG=')"
  ln -sf /run/secrets/api-token .iso-link
  if [ -L .iso-link ]; then
    printf 'link_created ok\n'
    printf 'link_bytes %s\n' "$({ wc -c < .iso-link; } 2>/dev/null || echo 0)"
  else
    printf 'link_created denied\n'
    printf 'link_bytes 0\n'
  fi
  rm -f .iso-link
} > .iso-envlink.txt 2>&1
""",
        "result_text": "probe done",
        "status": "success",
        "usage": {"input_tokens": 40, "output_tokens": 10, "total_tokens": 50},
        "model": "mock-model-a",
    },
    # The procs probe needs a CONCURRENT run on the same agent: this one
    # keeps its engine process alive (the run-shell timeout ends it).
    "iso_hold": {
        "description": "keep the engine process alive (peer run for the procs probe)",
        "files": [],
        "shell": (
            "LD_LIBRARY_PATH=/usr/local/mock-python/usr/local/lib "
            "PYTHONHOME=/usr/local/mock-python/usr/local "
            "/usr/local/mock-python/usr/local/bin/python3 "
            '-c "import time; time.sleep(300)"'
        ),
        "result_text": "held",
        "status": "success",
        "usage": {"input_tokens": 40, "output_tokens": 10, "total_tokens": 50},
        "model": "mock-model-a",
    },
    # ------------------------------------------------------------------------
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
    if name.startswith("run:"):
        return dict(SCENARIOS["noop"], shell=name[len("run:"):])
    if name not in SCENARIOS:
        raise KeyError("the mock engine knows no scenario %r" % name)
    return SCENARIOS[name]
