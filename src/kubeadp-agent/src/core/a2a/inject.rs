//! The A2A injection framework (design §7.14): the harness puts a
//! queued A2A message into the run's model context through the engine's
//! native channel; the injection is the acknowledgement. This module holds
//! the framed-block join with the response byte cap and the hook JSON of the
//! `hook` channel, printed by the `kubeadp-agent a2a-hook <event>`
//! subcommand ([`run_a2a_hook`]). The `tool_result` channel lives in
//! [`crate::mcp_a2a`]; the `idle_turn`/`interrupt` channels are driven by
//! the escalation ladder ([`crate::core::a2a::delivery`]).
//!
//! Hook formats: Claude PostToolUse/UserPromptSubmit/Stop return
//! `hookSpecificOutput.additionalContext` (Stop: the session continues with
//! the message as a plain reminder); antigravity
//! `pre-invocation` returns `injectSteps` (or `{}` when empty),
//! `post-invocation` adds `terminationBehavior: force_continue` (the antigravity
//! `idle_turn` channel) and `stop` returns `{"decision":"continue",...}`;
//! opencode `transform` prints the plain joined framed text (the harness
//! plugin splices it into the outgoing model messages, KA-7).
//!
//! User-visible echo (3.7): the Claude Code hooks additionally answer
//! a top-level `systemMessage` -- a short visible line per incoming message
//! ("A2A from \<sender\> (hop n): \<first 200 chars\>") -- so the user sees
//! every message in the transcript while the full framed text stays model-only.
//! `systemMessage` is a universal Claude Code hook-output field Claude Code
//! shows to the user (a sibling of `hookSpecificOutput`, `continue`,
//! `stopReason`, `decision`, `reason`; nested inside `hookSpecificOutput` it
//! would be ignored). antigravity, which already delivers a model-visible
//! `systemMessage` through `injectSteps` and has no transcript the harness
//! reaches, is left unchanged. The whole echo is behind ONE switch
//! ([`A2A_ECHO_ENV`]/`KUBEADP_A2A_ECHO`, default on).

use std::io::Write;

use crate::core::a2a::inbox::QueuedMessage;
use crate::engine::capability::InjectChannel;

/// Cap on the injected text of one boundary. Well above the queue byte bound
/// (`crate::core::a2a::inbox::MAX_QUEUED_BYTES`, 8 KiB), so a bounded queue
/// can never produce an injection that does not fit, and well below the MCP
/// response cap so a tool result plus its injected messages stay bounded.
pub const MAX_INJECT_BYTES: usize = 16 * 1024;

/// The user-visible A2A echo (3.7): in addition to the full framed text
/// in the model channel (`additionalContext`), the Claude Code hooks answer a
/// `systemMessage` line the transcript shows, so the user SEES every incoming
/// message ("A2A from \<sender\> (hop n): \<first 200 characters\>") and every
/// outgoing `send_message`/`reply` ("A2A to \<target\> (hop n): ...").
/// `systemMessage` is a TOP-LEVEL universal hook-output field Claude Code
/// shows to the user (a sibling of `hookSpecificOutput`, `continue`,
/// `stopReason`, `decision`, `reason`); inside `hookSpecificOutput` -- which
/// only carries `hookEventName` and event-specific fields such as
/// `additionalContext` -- it would be ignored. Even at the full byte cap of an
/// inbox message ([`crate::core::a2a::ingress::MAX_INGRESS_TEXT_BYTES`] +
/// framing) the echo stays a single short line.
///
/// Hard cap on the echoed message TEXT (characters), enforced on every echo
/// line including the outgoing tools: the echoed content never exceeds it.
pub const ECHO_CHAR_CAP: usize = 200;

/// The environment variable that turns the A2A echo ON or OFF inside a run
/// (`a2a-hook`, `mcp-a2a`). The launcher sets it from the resolved host config
/// (`[worker] a2a_echo` / `AGENT_RUN_A2A_ECHO`). The `KUBEADP_*` prefix keeps
/// it inside the default sandbox `env_allow` pattern, so the sandbox passes it
/// through.
pub const A2A_ECHO_ENV: &str = "KUBEADP_A2A_ECHO";

/// Joins the framed texts of `messages` (oldest first, the queue order) into
/// one block, separated by a blank line. Pure (no I/O).
pub fn join_framed(messages: &[QueuedMessage]) -> String {
    messages
        .iter()
        .map(|m| m.framed.as_str())
        .collect::<Vec<_>>()
        .join("\n\n")
}

/// Whether the user-visible A2A echo is ON in this run. Reads
/// [`A2A_ECHO_ENV`] (`KUBEADP_A2A_ECHO`). Default ON. Recognized true values
/// are `1`/`true`/`yes`/`on`, false values `0`/`false`/`no`/`off`; an
/// unrecognized value (a garbled override) falls back to the default ON
/// rather than silently flipping delivery-visible behaviour either way.
pub fn a2a_echo_enabled() -> bool {
    match std::env::var(A2A_ECHO_ENV) {
        Ok(v) => match v.trim().to_ascii_lowercase().as_str() {
            "1" | "true" | "yes" | "on" => true,
            "0" | "false" | "no" | "off" => false,
            _ => true,
        },
        Err(_) => true,
    }
}

/// The environment variable that marks a serve-backed opencode session, where
/// A2A messages are delivered as synthetic messages over the `serve` API by the
/// escalation ladder instead of through the harness `a2a-hook transform`
/// channel. The `opencode serve` launch plan sets it; the hook is a child of
/// that process and inherits it, so the `transform` event must not drain the
/// session's inbox (it would race the synthetic delivery and turn the message
/// into a user prompt). `opencode run` jobs (single process, no serve endpoint)
/// leave it unset and keep the hook channel for mid-run delivery. The
/// `KUBEADP_*` prefix keeps it inside the default sandbox `env_allow` pattern.
pub const A2A_SYNTHETIC_ENV: &str = "KUBEADP_A2A_SYNTHETIC";

/// Whether this run is a serve-backed opencode session (A2A delivered as
/// synthetic messages over the serve API), read from [`A2A_SYNTHETIC_ENV`].
/// Recognized true values are `1`/`true`/`yes`/`on`; anything else (including
/// unset) is false, so the hook channel stays active by default.
pub fn a2a_synthetic_enabled() -> bool {
    matches!(
        std::env::var(A2A_SYNTHETIC_ENV)
            .ok()
            .map(|v| v.trim().to_ascii_lowercase())
            .as_deref(),
        Some("1" | "true" | "yes" | "on")
    )
}

/// The echo line for ONE message: `A2A <direction> <peer> (hop <hop>): <text>`
/// (`direction` is "from" for incoming, "to" for outgoing; `text` is the
/// single-line, [`ECHO_CHAR_CAP`]-capped message text). Pure (no I/O).
pub fn a2a_echo_line(direction: &str, peer: &str, hop: u32, text: &str) -> String {
    format!("A2A {direction} {peer} (hop {hop}): {}", echo_text(text))
}

/// The user-visible echo block for the queued inbound `messages` (oldest
/// first, one line per message), so the transcript shows EVERY incoming
/// message. Empty when there is nothing to show. Pure (no I/O).
pub fn a2a_echo_block(messages: &[QueuedMessage]) -> String {
    messages
        .iter()
        .map(|m| a2a_echo_line("from", &m.sender, m.hop, &message_text(m.framed.as_str())))
        .collect::<Vec<_>>()
        .join("\n")
}

/// The message text a framing carries without the frame: the content between
/// the `--- BEGIN CONTENT (nonce) ---` and `--- END CONTENT (nonce) ---`
/// delimiters of `core::a2a::ingress::frame_message`; for a frame without the
/// delimiters (the older `--- A2A INCOMING MESSAGE ---` test form) everything
/// after the header line. Falls back to the whole `framed` text when not even
/// a header is present. The caller sanitizes/caps it for the user-visible
/// echo. Pure (no I/O).
fn message_text(framed: &str) -> String {
    if let Some(begin) = framed.find("--- BEGIN CONTENT (") {
        let start = framed[begin..]
            .find('\n')
            .map(|i| begin + i + 1)
            .unwrap_or(begin);
        if let Some(end_rel) = framed[start..].rfind("\n--- END CONTENT (") {
            return framed[start..start + end_rel].to_string();
        }
    }
    if let Some(rest) = framed.strip_prefix("--- A2A INCOMING MESSAGE") {
        if let Some(cs) = rest.strip_prefix(" (claimed sender: ") {
            if let Some(start) = cs.find(") ---\n") {
                return cs[start + ") ---\n".len()..].to_string();
            }
        }
        if let Some(text) = rest.strip_prefix(" ---\n") {
            return text.to_string();
        }
        return rest.to_string();
    }
    framed.to_string()
}

/// The capped single-line echo text: control characters are replaced by a
/// space (newline/tab) or dropped (the rest), so an echo can never smuggle
/// escape sequences or span transcript lines; then whitespace-collapsed and
/// trimmed, and cut at [`ECHO_CHAR_CAP`] characters with an explicit ellipsis
/// -- the echoed content NEVER exceeds the cap. Pure (no I/O).
fn echo_text(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    for c in raw.chars() {
        if c.is_control() {
            if matches!(c, '\n' | '\t' | '\r') {
                out.push(' ');
            }
        } else {
            out.push(c);
        }
    }
    let collapsed: String = out.split_whitespace().collect::<Vec<_>>().join(" ");
    let collapsed = collapsed.trim();
    if collapsed.chars().count() > ECHO_CHAR_CAP {
        let head: String = collapsed.chars().take(ECHO_CHAR_CAP - 1).collect();
        format!("{head}\u{2026}")
    } else {
        collapsed.to_string()
    }
}

/// The Claude Code / antigravity hook JSON for one event and the joined framed
/// messages.
///
/// - Claude Code `PostToolUse` / `UserPromptSubmit`: the message lands in the
///   model's context via `hookSpecificOutput.additionalContext`.
/// - Claude Code `Stop`: `hookSpecificOutput.additionalContext` with the
///   messages, so a session about to end its turn continues with the message
///   as a plain reminder instead of a blocking error.
/// - antigravity `pre-invocation`: the native antigravity plugin `PreInvocation` hook (runs
///   before every model call, so right after each tool result); its stdout
///   `injectSteps` system message is put into the model's context.
/// - antigravity `post-invocation`: re-enters the loop with `injectSteps` plus
///   `terminationBehavior: force_continue` (the antigravity `idle_turn` channel).
/// - antigravity `stop`: `decision: continue` with the messages as the `reason`
///   (the antigravity idle-turn channel at the Stop boundary).
///
/// An unknown event is an error (the contract events are the design's three
/// Claude Code events plus antigravity's verified `pre-invocation`/`post-invocation`/
/// `stop`).
pub fn hook_json(event: &str, framed: &str) -> Result<serde_json::Value, String> {
    match event {
        "PostToolUse" | "UserPromptSubmit" => Ok(serde_json::json!({
            "hookSpecificOutput": {
                "hookEventName": event,
                "additionalContext": framed,
            }
        })),
        "Stop" => Ok(serde_json::json!({
            "hookSpecificOutput": {
                "hookEventName": "Stop",
                "additionalContext": framed,
            }
        })),
        "pre-invocation" => Ok(serde_json::json!({
            "injectSteps": [
                { "systemMessage": { "systemMessage": framed } }
            ]
        })),
        "post-invocation" => Ok(serde_json::json!({
            "injectSteps": [
                { "systemMessage": { "systemMessage": framed } }
            ],
            "terminationBehavior": "force_continue",
        })),
        "stop" => Ok(serde_json::json!({
            "decision": "continue",
            "reason": framed,
        })),
        other => Err(format!(
            "unknown a2a-hook event '{other}' (expected PostToolUse, UserPromptSubmit, Stop, pre-invocation, post-invocation or stop)"
        )),
    }
}

/// The hook JSON with the user-visible echo included: [`hook_json`] with a
/// TOP-LEVEL editable `systemMessage` added (`systemMessage` is a universal
/// Claude Code hook-output field shown to the user, a sibling of
/// `hookSpecificOutput` / `continue` / `stopReason` / `decision` / `reason`;
/// nested inside `hookSpecificOutput` it would be ignored). The full framed
/// text stays ONLY in the model channel (`additionalContext` / `reason` /
/// `injectSteps`); `systemMessage` is the transcript-visible echo the Claude
/// Code hooks answer so the user SEES each incoming message ("A2A from
/// \<sender\> (hop n): ...").
///
/// - Claude Code `PostToolUse` / `UserPromptSubmit`: the echo line (or the
///   joined lines) as a top-level `systemMessage` next to the
///   `hookSpecificOutput.additionalContext` model channel.
/// - Claude Code `Stop`: `hookSpecificOutput.additionalContext` with the
///   framed text plus the echo line as a top-level `systemMessage` next to it
///   (the transcript shows the echo while the model sees the full framed text
///   as a plain reminder).
/// - antigravity events are left unchanged: antigravity already delivers a *model-visible*
///   `systemMessage` through `injectSteps` and has no transcript the harness
///   reaches, so an echo there would only dilute the injected model context.
///
/// Returns None for the antigravity events.
pub fn hook_json_with_echo(
    event: &str,
    framed: &str,
    echo: &str,
) -> Result<Option<serde_json::Value>, String> {
    if is_antigravity_event(event) {
        return Ok(None);
    }
    let mut value = hook_json(event, framed)?;
    let echo_object = value
        .as_object_mut()
        .ok_or_else(|| "non-object hook JSON".to_string())?;
    echo_object.insert("systemMessage".to_string(), serde_json::json!(echo));
    Ok(Some(value))
}

/// The injection channel a hook event delivers through (the inbox marker's
/// `channel` field). The mid-turn hooks (PostToolUse, UserPromptSubmit,
/// antigravity's PreInvocation, opencode's `transform`) are the `hook` channel; the
/// turn-boundary hooks that re-enter the loop (Claude Code's Stop, antigravity's
/// PostInvocation/Stop) are the `idle_turn` channel.
fn event_channel(event: &str) -> &'static str {
    match event {
        "Stop" | "post-invocation" | "stop" => InjectChannel::IdleTurn.as_str(),
        _ => InjectChannel::Hook.as_str(),
    }
}

/// Whether an event is an antigravity native plugin hook: antigravity expects a JSON object
/// on stdout for every invocation, so an empty inbox prints `{}` (which
/// injects nothing) instead of no output. The opencode `transform` event
/// behaves the same way: the plugin reads stdout and expects a parseable
/// token (`{}` for empty) so it never mistakes "no output" for a failure.
fn is_antigravity_event(event: &str) -> bool {
    matches!(
        event,
        "pre-invocation" | "post-invocation" | "stop" | "transform"
    )
}

/// Whether an event prints the plain joined framed text (opencode's
/// `transform`) instead of a hook JSON object. The opencode plugin splices
/// the text directly into the model messages.
fn is_opencode_transform(event: &str) -> bool {
    matches!(event, "transform")
}

/// The `kubeadp-agent a2a-hook <PostToolUse|UserPromptSubmit|Stop|
/// pre-invocation|post-invocation|stop|transform>` subcommand (the `hook`
/// channel, design §7.14): reads the run's inbox directory (named by
/// `KUBEADP_A2A_INBOX_DIR`), marks the queued messages injected through the
/// event's channel and prints the hook JSON to stdout.
///
/// Claude Code events print nothing and exit 0 on an empty inbox (a hook
/// that prints nothing injects nothing). The antigravity native plugin events print
/// `{}` on an empty inbox (antigravity parses the stdout of every invocation; `{}`
/// injects nothing). The opencode `transform` event prints the JOINED FRAMED
/// TEXT on stdout (opencode's `experimental.chat.messages.transform` plugin
/// reads it and appends it to the model messages; `{}` when empty), never a
/// hook JSON.
///
/// Every failure (usage error, an unreachable/stuck inbox, a failed write)
/// is NON-blocking: the clear reason goes to stderr and the hook exits `1`,
/// for every event, so a hub/inbox outage never blocks a prompt or loops a
/// turn on Claude Code hooks (exit `2` would be a blocking hook error there;
/// the deliberate `decision: block` / `decision: continue` re-entry is
/// answered on stdout JSON, never on the exit code) and stays non-blocking
/// on the antigravity hooks. A hook never exits `2`.
pub fn run_a2a_hook(args: &[String]) -> i32 {
    let Some(event) = args.first() else {
        eprintln!(
            "usage: kubeadp-agent a2a-hook <PostToolUse|UserPromptSubmit|Stop|pre-invocation|post-invocation|stop|transform>"
        );
        return 1;
    };
    if args.len() > 1 {
        eprintln!(
            "usage: kubeadp-agent a2a-hook <PostToolUse|UserPromptSubmit|Stop|pre-invocation|post-invocation|stop|transform>"
        );
        return 1;
    }
    // The event is validated before the inbox is touched: a wrong event is a
    // usage error even when nothing is queued.
    if !matches!(
        event.as_str(),
        "PostToolUse"
            | "UserPromptSubmit"
            | "Stop"
            | "pre-invocation"
            | "post-invocation"
            | "stop"
            | "transform"
    ) {
        eprintln!(
            "kubeadp-agent (a2a-hook): unknown event '{event}' (expected PostToolUse, UserPromptSubmit, Stop, pre-invocation, post-invocation, stop or transform)"
        );
        return 1;
    }
    // N4 (fail closed): inside a relay-sandboxed run the pod-local TCP inbox
    // API is unreachable (loopback-only netns, the relay refuses loopback).
    // Fail loudly (exit 1, non-blocking) instead of silently seeing an empty
    // inbox, whatever the receive side is.
    if let Some(reason) = crate::core::a2a::receive::inbox_unreachable_reason() {
        eprintln!("kubeadp-agent (a2a-hook): {reason}");
        return 1;
    }
    if event == "UserPromptSubmit" {
        if let Ok(val) = std::env::var("AGENT_RUN_HINDSIGHT_TURN_SYNC") {
            if matches!(
                val.trim().to_ascii_lowercase().as_str(),
                "1" | "true" | "yes"
            ) {
                if let (Ok(bank), Ok(state_root)) = (
                    std::env::var("AGENT_RUN_HINDSIGHT_BANK"),
                    std::env::var("AGENT_RUN_STATE_ROOT"),
                ) {
                    let session_id = std::env::var("AGENT_RUN_JOB_ID")
                        .or_else(|_| std::env::var("KUBEADP_SESSION_NAME"))
                        .unwrap_or_else(|_| "session".to_string());
                    let hindsight_path = std::env::var("AGENT_RUN_HINDSIGHT_PATH")
                        .unwrap_or_else(|_| "hindsight".to_string());
                    let url = std::env::var("AGENT_RUN_HINDSIGHT_URL").ok();
                    let api_key = std::env::var("AGENT_RUN_HINDSIGHT_API_KEY").ok();
                    let profile = std::env::var("AGENT_RUN_HINDSIGHT_PROFILE").ok();
                    let prompt = args.get(1).map(|s| s.as_str()).unwrap_or("");
                    if let Ok(Some(recalled)) = crate::orchestrate::hindsight::on_session_turn(
                        std::path::Path::new(&state_root),
                        &session_id,
                        &bank,
                        true,
                        Some(true),
                        Some(true),
                        prompt,
                        "",
                        "",
                        None,
                        std::path::Path::new(&hindsight_path),
                        url.as_deref(),
                        api_key.as_deref(),
                        profile.as_deref(),
                    ) {
                        let payload = serde_json::json!({
                            "hookSpecificOutput": {
                                "hookEventName": "UserPromptSubmit",
                                "additionalContext": recalled,
                            }
                        });
                        println!("{payload}");
                        return 0;
                    }
                }
            }
        }
    }
    if event == "Stop" || event == "stop" {
        if let Ok(val) = std::env::var("AGENT_RUN_HINDSIGHT_TURN_SYNC") {
            if matches!(
                val.trim().to_ascii_lowercase().as_str(),
                "1" | "true" | "yes"
            ) {
                if let (Ok(bank), Ok(state_root)) = (
                    std::env::var("AGENT_RUN_HINDSIGHT_BANK"),
                    std::env::var("AGENT_RUN_STATE_ROOT"),
                ) {
                    let session_id = std::env::var("AGENT_RUN_JOB_ID")
                        .or_else(|_| std::env::var("KUBEADP_SESSION_NAME"))
                        .unwrap_or_else(|_| "session".to_string());
                    let url = std::env::var("AGENT_RUN_HINDSIGHT_URL").ok();
                    let api_key = std::env::var("AGENT_RUN_HINDSIGHT_API_KEY").ok();
                    // The Stop hook receives the turn's final assistant text as
                    // its second argument; pair it with the user text already
                    // recorded at turn start and save the segment.
                    let assistant = args.get(1).map(|s| s.as_str()).unwrap_or("");
                    let _ = crate::orchestrate::hindsight::on_session_turn_end(
                        std::path::Path::new(&state_root),
                        &session_id,
                        &bank,
                        true,
                        Some(true),
                        Some(true),
                        assistant,
                        url.as_deref(),
                        api_key.as_deref(),
                    );
                }
            }
        }
    }
    // A serve-backed opencode session delivers A2A messages as synthetic
    // messages over the `serve` API (the escalation ladder), not through the
    // plugin's `transform` channel: the hook must not drain the session's inbox
    // (it would race the synthetic delivery and turn the message into a user
    // prompt). Print the empty token (the plugin reads it as "nothing") and
    // do not touch the inbox. `opencode run` jobs leave the marker unset and
    // keep the hook channel for mid-run delivery.
    if is_opencode_transform(event) && a2a_synthetic_enabled() {
        return print_antigravity_empty();
    }
    let Some(receive) = crate::core::a2a::receive::ReceiveInbox::from_env() else {
        // No inbox for this run (KUBEADP_A2A_INBOX_DIR unset): nothing to
        // inject. The antigravity/opencode events still print `{}` (antigravity parses the
        // stdout of every hook invocation; the opencode plugin reads a token).
        return if is_antigravity_event(event) {
            print_antigravity_empty()
        } else {
            0
        };
    };
    let channel = event_channel(event);
    // N10 (at-least-once receive): the hook CLAIMS (leases) the messages,
    // prints the hook JSON and only then acknowledges each one. A crash in
    // between re-delivers the message after its lease lapses; a duplicate
    // print is harmless. A write error hands the claim back.
    // FAIL CLOSED, NON-BLOCKING: an unreachable or stuck pod-local inbox is
    // never silently read as empty -- the reason goes to stderr and the hook
    // exits 1 (any exit code other than 0 and 2 is a non-blocking error on
    // Claude Code hooks; a hub/inbox outage must never block a prompt or
    // loop a turn). The engine still notices the delivery is broken instead
    // of proceeding as if the inbox were empty, without blocking.
    let messages = match receive.claim_capped(MAX_INJECT_BYTES) {
        Ok(messages) => messages,
        Err(e) => {
            eprintln!("kubeadp-agent (a2a-hook): {e}");
            return 1;
        }
    };
    if messages.is_empty() {
        return if is_antigravity_event(event) {
            print_antigravity_empty()
        } else {
            0
        };
    }
    let framed = join_framed(&messages);
    let output = hook_stdout_payload(event, &framed, &messages);
    match output {
        Ok(json) => {
            let mut out = std::io::stdout();
            match (writeln!(out, "{json}"), out.flush()) {
                (Ok(()), Ok(())) => {
                    // The text reached stdout: acknowledge each claimed
                    // message afterwards. An ack that fails closed (the host
                    // went away between claim and ack) is NOT silent: the
                    // reason goes to stderr; the claim lease then lapses and
                    // the message is re-delivered later (at-least-once), so
                    // the hook still exits 0 -- the text DID reach the
                    // channel the moment stdout was written.
                    let mut ack_failed = false;
                    for m in &messages {
                        if let Err(e) = receive.ack(channel, &m.message_id) {
                            ack_failed = true;
                            eprintln!(
                                "kubeadp-agent (a2a-hook): ack for {} failed: {e}",
                                m.message_id
                            );
                        }
                    }
                    if ack_failed {
                        eprintln!(
                            "kubeadp-agent (a2a-hook): at least one ack failed; the message(s) will be re-delivered after the claim lease"
                        );
                    }
                    0
                }
                (e, f) => {
                    for m in &messages {
                        receive.release(&m.message_id);
                    }
                    if e.is_err() {
                        eprintln!(
                            "kubeadp-agent (a2a-hook): failed to write the hook output: {e:?}"
                        );
                    }
                    if f.is_err() {
                        eprintln!("kubeadp-agent (a2a-hook): failed to flush stdout: {f:?}");
                    }
                    // Non-blocking: a hook that cannot deliver its own output
                    // must never block a prompt or loop a turn (exit 1).
                    1
                }
            }
        }
        Err(e) => {
            for m in &messages {
                receive.release(&m.message_id);
            }
            eprintln!("kubeadp-agent (a2a-hook): {e}");
            1
        }
    }
}

pub use crate::core::a2a_live::WAIT_WINDOW_SECS;

/// Claims the single waiter slot of `run` by binding an abstract Unix socket
/// name. The kernel frees the name when the process ends. `None`: another
/// waiter of the run is active.
fn single_waiter_slot(run: &str) -> Option<std::os::unix::net::UnixListener> {
    use std::hash::{Hash, Hasher};
    use std::os::linux::net::SocketAddrExt;
    // Hashed because a socket name is limited to 107 bytes.
    let mut hasher = std::hash::DefaultHasher::new();
    run.hash(&mut hasher);
    let name = format!("kubeadp-a2a-wait-{:016x}", hasher.finish());
    let addr = std::os::unix::net::SocketAddr::from_abstract_name(name).ok()?;
    std::os::unix::net::UnixListener::bind_addr(&addr).ok()
}

/// The `kubeadp-agent a2a-wait` subcommand: the async-wake waiter of a
/// Claude Code session in a terminal (an `asyncRewake` command hook). It polls
/// the run's inbox (the same `claim_capped` lease the `a2a-hook` channel uses);
/// when a message arrives it prints the JOINED FRAMED TEXT to STDERR and exits
/// `2`, which wakes the idle session and shows the text as a system
/// notification.
///
/// This is the ONLY hook in the harness allowed to exit `2`: Claude Code
/// treats an exit `2` of an `asyncRewake` hook as a wake event, while every
/// other hook keeps the never-use-2 rule of [`run_a2a_hook`].
///
/// Claude Code starts one process per hook event and does not limit them, so
/// the waiter limits itself to one per run ([`single_waiter_slot`]); a surplus
/// one exits `0` at once. It also ends when its parent is gone.
///
/// The claim is acknowledged AFTER the text is written to stderr: a waiter
/// that dies in between leaves the claim to its lease (at-least-once, the
/// lease lapses and the message is re-delivered).
pub fn run_a2a_wait() -> i32 {
    const POLL_INTERVAL: std::time::Duration = std::time::Duration::from_secs(1);
    // The window is overridable (seconds) for hermetic tests.
    let wait_timeout = std::time::Duration::from_secs(
        std::env::var("KUBEADP_A2A_WAIT_TIMEOUT")
            .ok()
            .and_then(|v| v.trim().parse::<u64>().ok())
            .unwrap_or(WAIT_WINDOW_SECS),
    );
    // SAFETY: getppid has no preconditions and cannot fail.
    let parent = unsafe { libc::getppid() };
    let Some(receive) = crate::core::a2a::receive::ReceiveInbox::from_env() else {
        // No inbox for this run (KUBEADP_A2A_INBOX_DIR unset): nothing to
        // wake for. Exit 0 so the hook is not a blocking error.
        return 0;
    };
    if let Some(reason) = crate::core::a2a::receive::inbox_unreachable_reason() {
        // N4 (fail closed): a stuck/unreachable pod-local inbox is never
        // silently read as empty. The exit code is 0, NOT 2: this is a
        // failure of the waiter, not a wake, and must never block the turn.
        eprintln!("kubeadp-agent (a2a-wait): {reason}");
        return 0;
    }
    let run = std::env::var(crate::core::a2a::inbox::INBOX_ENV).unwrap_or_default();
    let Some(_slot) = single_waiter_slot(&run) else {
        return 0;
    };
    let deadline = std::time::Instant::now() + wait_timeout;
    let mut reported = false;
    loop {
        // SAFETY: as above.
        if unsafe { libc::getppid() } != parent {
            return 0;
        }
        match receive.claim_capped(MAX_INJECT_BYTES) {
            Ok(messages) if !messages.is_empty() => {
                let framed = join_framed(&messages);
                // The text goes to STDERR: an `asyncRewake` hook's stderr is
                // what Claude Code shows to the user as a system notification
                // when it wakes the session.
                let mut err = std::io::stderr();
                match (writeln!(err, "{framed}"), err.flush()) {
                    (Ok(()), Ok(())) => {
                        // Acknowledge each claimed message afterwards (the
                        // `idle_turn` channel, like the Stop hook that
                        // delivers at the turn boundary).
                        let mut ack_failed = false;
                        for m in &messages {
                            if let Err(e) = receive.ack(
                                crate::engine::capability::InjectChannel::IdleTurn.as_str(),
                                &m.message_id,
                            ) {
                                ack_failed = true;
                                eprintln!(
                                    "kubeadp-agent (a2a-wait): ack for {} failed: {e}",
                                    m.message_id
                                );
                            }
                        }
                        if ack_failed {
                            eprintln!(
                                "kubeadp-agent (a2a-wait): at least one ack failed; the message(s) will be re-delivered after the claim lease"
                            );
                        }
                        // Exit 2: the wake event. Only this hook may use it.
                        return 2;
                    }
                    (e, f) => {
                        for m in &messages {
                            receive.release(&m.message_id);
                        }
                        if e.is_err() {
                            eprintln!(
                                "kubeadp-agent (a2a-wait): failed to write the wake text: {e:?}"
                            );
                        }
                        if f.is_err() {
                            eprintln!("kubeadp-agent (a2a-wait): failed to flush stderr: {f:?}");
                        }
                        // Non-blocking: the message goes back to the queue,
                        // the next hook (or the next waiter) picks it up.
                        return 0;
                    }
                }
            }
            Ok(_) => {
                // Nothing queued yet: sleep and retry until the deadline.
                if std::time::Instant::now() >= deadline {
                    return 0;
                }
                std::thread::sleep(POLL_INTERVAL);
            }
            Err(e) => {
                // The daemon may restart while the session lives on: keep
                // waiting, report the first failure only.
                if !reported {
                    eprintln!("kubeadp-agent (a2a-wait): {e}");
                    reported = true;
                }
                if std::time::Instant::now() >= deadline {
                    return 0;
                }
                std::thread::sleep(POLL_INTERVAL);
            }
        }
    }
}

/// The stdio payload for one hook event and the joined framed messages.
///
/// - opencode `transform` prints the plain joined framed text (the plugin
///   splices it into the model messages); `{}` when nothing is queued (the
///   plugin reads a token). No echo: opencode has no transcript the harness
///   reaches.
/// - every other event delegates to [`hook_output`] (the Claude/antigravity JSON).
fn hook_stdout_payload(
    event: &str,
    framed: &str,
    messages: &[QueuedMessage],
) -> Result<String, String> {
    if is_opencode_transform(event) {
        return Ok(framed.to_string());
    }
    hook_output(event, framed, messages).map(|v| v.to_string())
}

/// The hook JSON for `event`/`framed` with the user-visible echo included:
/// [`hook_json`] with the top-level `systemMessage`
/// (one short line per incoming message) added for the Claude Code events,
/// driven by the one [`a2a_echo_enabled`] switch. antigravity events are left
/// unchanged. The full framed text always stays ONLY in the model channel.
/// Pure (no I/O), so tests can check the exact output without stdout capture.
fn hook_output(
    event: &str,
    framed: &str,
    messages: &[QueuedMessage],
) -> Result<serde_json::Value, String> {
    if !is_antigravity_event(event) && a2a_echo_enabled() {
        let echo = a2a_echo_block(messages);
        if !echo.is_empty() {
            return hook_json_with_echo(event, framed, &echo)
                .map(|v| v.expect("non-antigravity echo is Some"));
        }
    }
    hook_json(event, framed)
}

/// Prints the empty antigravity hook object (`{}`): antigravity parses the stdout of every
/// plugin hook invocation, and `{}` injects nothing.
fn print_antigravity_empty() -> i32 {
    let mut out = std::io::stdout();
    match (writeln!(out, "{{}}"), out.flush()) {
        (Ok(()), Ok(())) => 0,
        (e, f) => {
            if e.is_err() {
                eprintln!("kubeadp-agent (a2a-hook): failed to write the hook output: {e:?}");
            }
            if f.is_err() {
                eprintln!("kubeadp-agent (a2a-hook): failed to flush stdout: {f:?}");
            }
            // Non-blocking (exit 1), like every other hook failure.
            1
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::a2a::inbox::Inbox;
    use tempfile::tempdir;

    fn msg(id: &str, text: &str) -> QueuedMessage {
        QueuedMessage {
            message_id: id.to_string(),
            sender: "peer".to_string(),
            hop: 1,
            context_id: None,
            task_id: None,
            framed: format!("--- A2A INCOMING MESSAGE ---\n{text}"),
            queued_at: crate::core::a2a::inbox::now_unix(),
        }
    }

    #[test]
    fn join_framed_keeps_queue_order() {
        let joined = join_framed(&[msg("m1", "first"), msg("m2", "second")]);
        let first = joined.find("first").unwrap();
        let second = joined.find("second").unwrap();
        assert!(first < second, "oldest first, got: {joined}");
        assert!(joined.contains("\n\n"));
    }

    #[test]
    fn hook_json_matches_the_design_formats() {
        // PostToolUse / UserPromptSubmit: additionalContext in the event's
        // hookSpecificOutput.
        for event in ["PostToolUse", "UserPromptSubmit"] {
            let v = hook_json(event, "MSG").unwrap();
            assert_eq!(
                v,
                serde_json::json!({
                    "hookSpecificOutput": {
                        "hookEventName": event,
                        "additionalContext": "MSG",
                    }
                })
            );
        }
        // Stop: the messages as additionalContext (the session continues with
        // the message as a plain reminder).
        let v = hook_json("Stop", "MSG").unwrap();
        assert_eq!(
            v,
            serde_json::json!({
                "hookSpecificOutput": {
                    "hookEventName": "Stop",
                    "additionalContext": "MSG",
                }
            })
        );
        // antigravity's verified native pre-invocation: the injectSteps system
        // message.
        let v = hook_json("pre-invocation", "MSG").unwrap();
        assert_eq!(
            v,
            serde_json::json!({
                "injectSteps": [
                    { "systemMessage": { "systemMessage": "MSG" } }
                ]
            })
        );
        // antigravity post-invocation: injectSteps plus the force_continue
        // termination behavior (the antigravity idle-turn channel).
        let v = hook_json("post-invocation", "MSG").unwrap();
        assert_eq!(
            v,
            serde_json::json!({
                "injectSteps": [
                    { "systemMessage": { "systemMessage": "MSG" } }
                ],
                "terminationBehavior": "force_continue",
            })
        );
        // antigravity stop: decision continue with the messages as the reason.
        let v = hook_json("stop", "MSG").unwrap();
        assert_eq!(
            v,
            serde_json::json!({ "decision": "continue", "reason": "MSG" })
        );
        // An unknown event is an error, never a guessed shape.
        assert!(hook_json("PreToolUse", "MSG").is_err());
        assert!(hook_json("SessionStart", "MSG").is_err());
    }

    #[test]
    fn a2a_echo_line_keeps_the_model_channel_and_caps_the_text() {
        // The full framed text stays in the model channel; the echo is the
        // short visible line (3.7).
        let v = hook_json_with_echo("PostToolUse", "FULL", "A2A from peer (hop 1): hello")
            .unwrap()
            .unwrap();
        assert_eq!(
            v["hookSpecificOutput"]["additionalContext"], "FULL",
            "the full framed text stays in the model channel"
        );
        assert_eq!(v["systemMessage"], "A2A from peer (hop 1): hello");
        assert!(
            v["hookSpecificOutput"].get("systemMessage").is_none(),
            "systemMessage is a top-level field, never nested in hookSpecificOutput"
        );
        // Stop: additionalContext + top-level echo next to it.
        let v = hook_json_with_echo("Stop", "FULL", "A2A from peer (hop 2): hi")
            .unwrap()
            .unwrap();
        assert_eq!(v["hookSpecificOutput"]["hookEventName"], "Stop");
        assert_eq!(v["hookSpecificOutput"]["additionalContext"], "FULL");
        assert_eq!(v["systemMessage"], "A2A from peer (hop 2): hi");
        assert!(
            v["hookSpecificOutput"].get("systemMessage").is_none(),
            "Stop: no systemMessage inside hookSpecificOutput"
        );
        // antigravity events are left unchanged (no echo): None.
        for event in ["pre-invocation", "post-invocation", "stop"] {
            assert!(
                hook_json_with_echo(event, "FULL", "e").unwrap().is_none(),
                "{event}"
            );
        }
        // The echo line itself: direction, peer, hop and capped text.
        assert_eq!(
            a2a_echo_line("from", "peer", 1, "hello"),
            "A2A from peer (hop 1): hello"
        );
        assert_eq!(
            a2a_echo_line("to", "ops/peer", 3, "thanks"),
            "A2A to ops/peer (hop 3): thanks"
        );
        // The cap: at/under 200 the text survives; above it the line cuts at
        // exactly 200 chars with the ellipsis (never more than the cap).
        let at_cap = "x".repeat(ECHO_CHAR_CAP);
        assert_eq!(echo_text(&at_cap).chars().count(), ECHO_CHAR_CAP);
        let over = "y".repeat(ECHO_CHAR_CAP + 50);
        let cut = echo_text(&over);
        assert!(cut.ends_with('\u{2026}'));
        assert!(
            cut.chars().count() < ECHO_CHAR_CAP + 2,
            "cut stays within the cap"
        );
        // Control characters never reach the echo (escape sequences, CR, NUL
        // are dropped/collapsed; newline/tab become a space).
        assert!(!echo_text("a\u{1b}b\u{0}c").contains('\u{1b}'));
        assert!(!echo_text("a\r\nb\tc").contains('\n'));
        assert!(!echo_text("a\nb").contains('\n'));
        // The switch defaults ON and only the recognized values turn it off.
        let _g = crate::test_env_lock();
        std::env::remove_var(A2A_ECHO_ENV);
        assert!(a2a_echo_enabled(), "default ON");
        for off in ["0", "false", "no", "off"] {
            std::env::set_var(A2A_ECHO_ENV, off);
            assert!(!a2a_echo_enabled(), "{off} turns it off");
        }
        for (on, _) in [("1"), ("true"), ("yes"), ("on")]
            .into_iter()
            .map(|v| (v, ()))
        {
            std::env::set_var(A2A_ECHO_ENV, on);
            assert!(a2a_echo_enabled(), "{on} turns it on");
        }
        std::env::set_var(A2A_ECHO_ENV, "garbage");
        assert!(
            a2a_echo_enabled(),
            "a garbled override falls back to the default ON"
        );
        std::env::remove_var(A2A_ECHO_ENV);
        drop(_g);
    }

    #[test]
    fn a2a_echo_block_takes_the_message_text_not_the_frame() {
        // The classic production frame: the echo shows only the content, not
        // the nonce-delimited frame headers.
        let framed =
            "--- A2A INCOMING MESSAGE (claimed sender: peer, hop: 1) ---\nabc\n--- BEGIN CONTENT (deadbeef) ---\nthe actual message\n--- END CONTENT (deadbeef) ---";
        let m = QueuedMessage {
            message_id: "m1".to_string(),
            sender: "peer".to_string(),
            hop: 1,
            context_id: None,
            task_id: None,
            framed: framed.to_string(),
            queued_at: crate::core::a2a::inbox::now_unix(),
        };
        let block = a2a_echo_block(std::slice::from_ref(&m));
        assert_eq!(block, "A2A from peer (hop 1): the actual message");
        assert!(!block.contains("BEGIN CONTENT"));
        assert!(!block.contains("END CONTENT"));
        // The simpler framed test form without nonces.
        let m = QueuedMessage {
            message_id: "m2".to_string(),
            sender: "peer".to_string(),
            hop: 2,
            context_id: None,
            task_id: None,
            framed: "--- A2A INCOMING MESSAGE ---\nhello".to_string(),
            queued_at: crate::core::a2a::inbox::now_unix(),
        };
        assert_eq!(
            a2a_echo_block(std::slice::from_ref(&m)),
            "A2A from peer (hop 2): hello"
        );
    }

    #[test]
    fn run_a2a_hook_prints_the_hook_json_and_marks_injected() {
        let tmp = tempdir().unwrap();
        let dir = crate::core::a2a::inbox::inbox_dir_for(tmp.path(), "hook-json");
        let inbox = Inbox::new(&dir);
        inbox.enqueue(msg("m1", "hello")).unwrap();

        let code = crate::core::a2a::testenv::with_env(
            &[(
                crate::core::a2a::inbox::INBOX_ENV,
                Some(dir.to_str().unwrap()),
            )],
            || run_a2a_hook(&["PostToolUse".to_string()]),
        );
        assert_eq!(code, 0);
        // The message was injected through the hook channel.
        assert!(inbox.injected("m1"));
        assert!(inbox.pending().is_empty());
    }

    #[test]
    fn run_a2a_hook_is_silent_on_an_empty_or_absent_inbox() {
        // No inbox configured at all: the Claude events print nothing.
        crate::core::a2a::testenv::with_env(&[], || {
            assert_eq!(run_a2a_hook(&["Stop".to_string()]), 0);
        });
        // An existing, empty inbox.
        let tmp = tempdir().unwrap();
        crate::core::a2a::testenv::with_env(
            &[(
                crate::core::a2a::inbox::INBOX_ENV,
                Some(tmp.path().to_str().unwrap()),
            )],
            || {
                assert_eq!(run_a2a_hook(&["UserPromptSubmit".to_string()]), 0);
                // A wrong event or extra arguments are usage errors. These
                // are NON-blocking (exit 1, never exit 2): a misconfigured
                // or mis-invoked hook must not block a prompt or loop a
                // turn on Claude Code hooks.
                assert_eq!(run_a2a_hook(&["Nope".to_string()]), 1);
                assert_eq!(run_a2a_hook(&["Stop".to_string(), "x".to_string()]), 1);
                assert_eq!(run_a2a_hook(&[]), 1);
            },
        );
    }

    #[test]
    fn run_a2a_hook_marks_injected_through_the_events_channel() {
        // The mid-turn hooks (PostToolUse, UserPromptSubmit, antigravity's
        // pre-invocation, opencode's transform) inject through the `hook`
        // channel; the turn-boundary hooks that re-enter the loop (Claude's
        // Stop, antigravity's post-invocation/stop) inject through the `idle_turn`
        // channel.
        assert_eq!(event_channel("PostToolUse"), "hook");
        assert_eq!(event_channel("UserPromptSubmit"), "hook");
        assert_eq!(event_channel("pre-invocation"), "hook");
        assert_eq!(event_channel("transform"), "hook");
        assert_eq!(event_channel("Stop"), "idle_turn");
        assert_eq!(event_channel("post-invocation"), "idle_turn");
        assert_eq!(event_channel("stop"), "idle_turn");
        assert!(!is_antigravity_event("Stop"));
        assert!(!is_antigravity_event("PostToolUse"));
        for event in ["pre-invocation", "post-invocation", "stop", "transform"] {
            assert!(is_antigravity_event(event), "{event}");
        }
        assert!(is_opencode_transform("transform"));
        assert!(!is_opencode_transform("pre-invocation"));
    }

    #[test]
    fn run_a2a_hook_transform_prints_plain_framed_text() {
        let tmp = tempdir().unwrap();
        let dir = crate::core::a2a::inbox::inbox_dir_for(tmp.path(), "hook-transform");
        let inbox = Inbox::new(&dir);
        inbox.enqueue(msg("t1", "hello transform")).unwrap();

        // The transform event prints the joined framed text (not a JSON hook
        // object) and marks the messages injected through the `hook` channel.
        let code = crate::core::a2a::testenv::with_env(
            &[(
                crate::core::a2a::inbox::INBOX_ENV,
                Some(dir.to_str().unwrap()),
            )],
            || run_a2a_hook(&["transform".to_string()]),
        );
        assert_eq!(code, 0);
        assert!(inbox.injected("t1"));
        assert!(inbox.pending().is_empty());

        // On an empty inbox the transform event prints `{}` (the plugin
        // expects a parseable token), like the antigravity events.
        let code = crate::core::a2a::testenv::with_env(
            &[(
                crate::core::a2a::inbox::INBOX_ENV,
                Some(dir.to_str().unwrap()),
            )],
            || run_a2a_hook(&["transform".to_string()]),
        );
        assert_eq!(code, 0);
    }

    #[test]
    fn transform_stdout_payload_is_plain_text() {
        // Unlike the Claude/antigravity events (hook JSON), the opencode transform
        // event delegates to the plain framed text with no echo wrapper.
        let m = msg("m1", "the message");
        let payload = hook_stdout_payload("transform", "FRAMED", std::slice::from_ref(&m))
            .expect("transform payload");
        assert_eq!(payload, "FRAMED");
        // Non-transform events still produce the JSON hook output.
        let payload = hook_stdout_payload("PostToolUse", "FRAMED", std::slice::from_ref(&m))
            .expect("PostToolUse payload");
        assert!(
            payload.contains("\"hookSpecificOutput\""),
            "PostToolUse keeps the JSON hook format: {payload}"
        );
    }

    /// An UNREACHABLE pod-local inbox must make EVERY hook event fail closed
    /// and NON-blocking: exit `1` (never `2`, which on Claude Code hooks is
    /// a blocking error that would block a prompt or loop a turn), for the
    /// Claude Code AND the antigravity events alike. (The stuck-not-unreachable case
    /// is covered at the receive layer; the hook code path is the same
    /// `claim_capped` error.)
    #[test]
    fn run_a2a_hook_fails_closed_nonblocking_on_an_unreachable_remote_inbox() {
        use crate::core::a2a::receive::{INBOX_TOKEN_ENV, INBOX_URL_ENV};
        use crate::core::a2a::testenv;

        // An address that is NOT listening (the listener is dropped): the
        // pod-local inbox API is unreachable, so the connect is refused fast.
        let addr = {
            let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
            let addr = listener.local_addr().unwrap();
            drop(listener);
            addr
        };

        let url = format!("http://{addr}");
        let pairs: &[(&str, Option<&str>)] = &[
            (
                crate::core::a2a::inbox::INBOX_ENV,
                Some("/x/a2a-inbox/run-unreachable"),
            ),
            (INBOX_TOKEN_ENV, Some("t0k3n")),
            (INBOX_URL_ENV, Some(&url)),
        ];
        for event in [
            "PostToolUse",
            "UserPromptSubmit",
            "Stop",
            "pre-invocation",
            "post-invocation",
            "stop",
            "transform",
        ] {
            // Each event fails closed, non-blocking (exit 1).
            let code = testenv::with_env(pairs, || run_a2a_hook(&[event.to_string()]));
            assert_eq!(
                code, 1,
                "{event}: an unreachable inbox fails the hook closed, non-blocking"
            );
        }
    }

    /// The `a2a-wait` asyncRewake hook: an empty inbox runs the poll window out
    /// and exits 0 without touching anything.
    #[test]
    fn run_a2a_wait_exits_zero_on_an_empty_inbox() {
        let tmp = tempdir().unwrap();
        let inbox = Inbox::new(tmp.path());
        assert!(inbox.pending().is_empty());

        let code = crate::core::a2a::testenv::with_env(
            &[
                (
                    crate::core::a2a::inbox::INBOX_ENV,
                    Some(tmp.path().to_str().unwrap()),
                ),
                ("KUBEADP_A2A_WAIT_TIMEOUT", Some("1")),
            ],
            run_a2a_wait,
        );
        assert_eq!(code, 0, "an empty inbox is not a wake");
        assert!(inbox.pending().is_empty());
    }

    /// Only one waiter runs per session: a second one ends at once and leaves
    /// the message to the first.
    #[test]
    fn run_a2a_wait_runs_once_per_inbox() {
        let tmp = tempdir().unwrap();
        let dir_path = crate::core::a2a::inbox::inbox_dir_for(tmp.path(), "wait-once");
        let inbox = Inbox::new(&dir_path);
        inbox.enqueue(msg("s1", "for the first waiter")).unwrap();
        let dir = dir_path.to_str().unwrap();
        let first = single_waiter_slot(dir).expect("the slot is free");
        let env = [(crate::core::a2a::inbox::INBOX_ENV, Some(dir))];
        assert_eq!(crate::core::a2a::testenv::with_env(&env, run_a2a_wait), 0);
        assert_eq!(inbox.pending().len(), 1);
        drop(first);
        assert_eq!(crate::core::a2a::testenv::with_env(&env, run_a2a_wait), 2);
    }

    /// The `a2a-wait` asyncRewake hook: a queued message is claimed, the framed
    /// text goes to stderr (the user-visible wake), each message is acked through
    /// the `idle_turn` channel, and the hook exits 2 (the wake event).
    #[test]
    fn run_a2a_wait_wakes_and_acks_on_a_queued_message() {
        let tmp = tempdir().unwrap();
        let dir_path = crate::core::a2a::inbox::inbox_dir_for(tmp.path(), "wait-wake");
        let inbox = Inbox::new(&dir_path);
        inbox.enqueue(msg("w1", "wake me up")).unwrap();
        assert_eq!(inbox.pending().len(), 1);

        let code = crate::core::a2a::testenv::with_env(
            &[(
                crate::core::a2a::inbox::INBOX_ENV,
                Some(dir_path.to_str().unwrap()),
            )],
            run_a2a_wait,
        );
        assert_eq!(code, 2, "a queued message is the wake event");
        // The wake acknowledged the message through the idle_turn channel.
        assert!(inbox.injected("w1"));
        assert!(inbox.pending().is_empty());
    }
}

#[cfg(test)]
mod hindsight_hook_tests {
    use crate::core::hindsight_mock::{HindsightMock, MockResponse};
    use std::path::Path;
    use tempfile::TempDir;

    #[test]
    fn test_user_prompt_submit_hook_wires_hindsight_turn_sync() {
        let dir = TempDir::new().unwrap();
        let state_root = dir.path().join("state");

        let (_mock, url) = HindsightMock::start();
        // Retain rule first; recall rule (a longer prefix) later wins for the
        // recall path because the mock matches rules from the newest backward.
        _mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );
        _mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories/recall",
            MockResponse::with(
                200,
                r#"{"results":[{"id":"m-hook","text":"Hooked memory"}]}"#,
            ),
        );

        let recalled = crate::orchestrate::hindsight::on_session_turn(
            &state_root,
            "hook-sess",
            "bank-a",
            true,
            Some(true),
            Some(true),
            "session turn",
            "user prompt turn",
            "UserPromptSubmit",
            None,
            Path::new("hindsight"),
            Some(&url),
            Some("test-key"),
            None,
        )
        .unwrap();
        assert!(recalled.unwrap().contains("Hooked memory"));
        assert!(
            crate::orchestrate::hindsight::check_engine_turn_sync_support("claude-code").is_ok()
        );
        assert!(crate::orchestrate::hindsight::check_engine_turn_sync_support("opencode").is_err());
        assert!(
            crate::orchestrate::hindsight::check_engine_turn_sync_support("antigravity").is_err()
        );
    }
}
