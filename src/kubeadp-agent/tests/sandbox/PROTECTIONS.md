# Sandbox protection inventory (migration reference)

This table lists every isolation protection and behaviour of the sandbox
launcher (`kubeadp-agent sandbox-exec`) as of the consolidation, where it is
enforced, and the test that proves it. It is the migration reference: after a
change to the sandbox, every row below must still hold and be covered by a
passing test. `spec` refers to `src/kubeadp-agent/SPEC.md` chapter 6.

The black-box attack suite is `cases/R01..R11` (`run.sh`); unit tests live in
the sandbox modules (`src/kubeadp-agent/src/sandbox/`). R12 (network `relay`)
is described in the README but not wired into the runner.

## Protection / behaviour table

| # | Protection / behaviour | Enforced in (module/function) | Proved by |
|---|---|---|---|
| P01 | User + PID + mount + IPC + UTS namespaces on gVisor/runc-ns | gvisor backend (`execute_gvisor`) | R01–R04 (fresh pidns), detect probe tests |
| P02 | Private network namespace on `net: relay` / `net: none` (loopback-only) | gvisor/kata net-unshare + relay | R10 (shared default), relay tests, R12 |
| P03 | Read-only whole-tree remount (default-deny) with nested rw re-open | gvisor `TreeReadOnly` + `RemountRw` | gvisor `plan_mounts` unit tests |
| P04 | Hide directories overmounted by empty tmpfs, with preserved children | gvisor `Hide` mount op | gvisor `plan_mounts` unit tests |
| P05 | Hide regular files/symlinks by binding `/dev/null` (reads → EOF) | gvisor `Hide` mount op | gvisor `plan_mounts` unit tests |
| P06 | Private `/tmp` (tmpfs) and private `/dev/shm` tmpfs | gvisor `Tmpfs` ops, kata `kata_prepare_private_shm` | plan_mounts tests, kata shm test |
| P07 | Landlock allow-list domain, default-deny (ro/rw, device nodes, hide) | kata `apply_landlock_domain` | kata `test_apply_landlock_domain_in_child_*`, deny tests |
| P08 | Landlock scopes: signal + abstract-unix-socket (ABI ≥ 6 gate) | kata `kata_abi_ok` / scope bits | kata `test_kata_abi_gate`, flag calc tests |
| P09 | ServiceAccount token dir always denied (r + w) | kata `is_k8s_serviceaccount_token_path` / `is_denied_path` | kata deny tests |
| P10 | Git-repo hide entries denied; grants carved around hidden entries | kata `is_denied_path`, `expand_grant_around_hidden` | kata `test_grant_is_expanded_around_*`, `missing_hide_entry_under_a_git_root…` |
| P11 | Session grants (`grants.ro_paths/rw_paths/env`), worker never grants | policy `validate`, kata `grant_apply_blocker` | policy/kata grant tests |
| P12 | Hidden-path fail-closed check before exec | `exec::verify_hidden_paths` | exec.rs tests, R01/R04-ish |
| P13 | Secret channel via fd 3 → 0400 private-tmp file, launcher zeroizes | gvisor `write_secret`, kata `setup_kata_private_tmp` | R06, kata private-tmp tests |
| P14 | Environment allow-list + hard denies (tokens, token-file paths) | policy `filter_env` / `is_env_denied` | policy tests |
| P15 | `TMPDIR` forced to the private tmp | gvisor `build_agent_env`, kata | R04/R05 |
| P16 | Seccomp filter: mounts, namespace syscalls, ptrace, bpf, io_uring, … refused | `seccomp::restrict_process` | seccomp.rs tests |
| P17 | Capabilities dropped (ambient + bounding); NoNewPrivs | `seccomp::drop_capabilities`, backends | R11, seccomp tests |
| P18 | Limits: 4096 procs/threads, 65536 open files | `seccomp::restrict_process` (RLIMIT) | seccomp.rs tests |
| P19 | Subreaper + whole-tree teardown on exit/signal | `init_shim::kill_tree_and_reap`, `drain_adopted_orphans` | R07, init_shim tests |
| P20 | Init shim forwards SIGTERM/SIGINT to the program exactly once | `init_shim::run_init_shim` / `wait_with_signal_forwarding` | R08, init_shim `the_program_gets_a_sigterm_exactly_once` |
| P21 | Exit-code contract 0/7/…, signal = 128+N, 125/126/127 | `exec::exec_errno_code`, backends | R08, exec.rs tests |
| P22 | Fail closed (125, command never runs) on bad policy/setup/probe/refusal | cli `run_sandbox_exec`, `validate_backend_probe` | R09, cli probe/refusal tests |
| P23 | Runtime auto-detected, never overridable; no `--runtime`/`--mode` | `detect::detect_runtime`, cli `refusal_for_runtime` | detect.rs tests, R09 |
| P24 | Default shared network (host/shared); sandbox limits opt-in only | NetMode parse, backends | R10 |
| P25 | Relay proxy: CONNECT + plain HTTP, addr filter (loopback/link-local → 403) | `relay.rs` (`handle_*`, `ip_refused`, `standard_addr_filter`) | relay.rs tests |
| P26 | SSH via relay-connect (`GIT_SSH_COMMAND` ProxyCommand) | `relay::relay_connect_main`, `apply_relay_env` | relay.rs tests |
| P27 | User-owned read-only ssh client config copy (remapped user) | `ssh_config::copy_client_config` / `exposed_pairs` | ssh_config.rs tests |
| P28 | Helper mode: helper private tmp/relay dir, drop run dirs, reap dead helpers | cli `helper_policy`, `remove_dirs_of_dead_helpers` | cli.rs helper tests |
| P29 | `ensure_writable_dirs` fail closed; missing rw/hide/secret fail, missing ro skip+warn | policy | policy tests, R09 |
| P30 | ro/rw/shared_rw defaults and validation; ro_binds (RUN_CREDENTIALS_DIR) | policy | policy tests |

Note on default-deny vs default-allow: the gVisor/runc-ns backend is a fresh
root with a read-only remounted tree and per-policy rw re-open (default-deny of
writes, full read of the visible pod fs minus hide mounts); the kata/runc-Landlock
backend is a Landlock allow-list (default-deny of access). Rows P03/P04/P07
capture the two enforcement shapes.
