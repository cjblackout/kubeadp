//! Reading a session's remote control from the engine's terminal output.
//!
//! The session's PTY forwarder feeds every raw output chunk into
//! [`RemoteControlDetector::feed`]. The detector keeps the terminal's state
//! in a screen model (`vt100`): cursor movement, overwrites and line wraps
//! are handled by the model, not by hand, so the detector reads each line
//! the way the engine's text interface left it. A line is complete once the
//! cursor leaves it (a wrapped line continues on the next physical row).
//! The complete banner lines are matched with regular expressions.
//! Conversation text printed by the model never changes the state: only the
//! banner lines the engine itself prints are believed, and of the links it
//! prints only the ones pointing to the engine's own host are read (Claude
//! Code: `claude.ai`, Antigravity: the host of its own banner). Detected
//! values are carried in the session status only: the detector never logs
//! what it reads, and the URL it learns is redacted from log tails by
//! [`RemoteControlDetector::redact`].

use std::num::NonZeroU16;
use std::sync::OnceLock;

use regex::Regex;
use serde::{Deserialize, Serialize};
use vt100::Parser;

/// States the detector reports. The capitalized strings match the
/// operator's session status states.
pub const STATE_PENDING: &str = "Pending";
pub const STATE_ON: &str = "On";
pub const STATE_OFF: &str = "Off";
pub const STATE_UNAVAILABLE: &str = "Unavailable";

/// The screen model the detector keeps (the terminal size the engine's
/// text interface prints into).
const SCREEN_ROWS: u16 = 24;
const SCREEN_COLS: u16 = 80;

/// The session's remote control as reported by the engine's output.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct SessionRemoteControlStatus {
    /// The state: `Pending` until the engine reports, `On` with name and
    /// URL, `Off` when the engine confirms it is off, `Unavailable` with
    /// the reason the engine printed.
    pub state: String,
    /// The remote-control name (engine-reported, else the configured remote
    /// name).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub name: Option<String>,
    /// The remote-control URL. Never written to logs or events.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub url: Option<String>,
    /// A human-readable detail (for example why it is unavailable).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub message: Option<String>,
}

impl SessionRemoteControlStatus {
    /// The initial state for an enabled session: switched on, but the engine
    /// has not reported anything yet.
    pub fn pending() -> Self {
        Self {
            state: STATE_PENDING.to_string(),
            name: None,
            url: None,
            message: None,
        }
    }
}

/// Whether the detector runs for a session: remote control must be enabled
/// (the default when unset) and the engine must be one that reports its
/// remote control in the terminal (Antigravity and Claude Code). OpenCode
/// never reports it.
pub fn detector_active(engine: &str, remote_control: Option<bool>) -> bool {
    remote_control.unwrap_or(true) && (engine == "antigravity" || engine == "claude-code")
}

/// The banner-line patterns of the engines. Matching is case-insensitive,
/// and the whitespace between the words is arbitrary: a text interface
/// positions its words with cursor movement, not printed spaces. The
/// captured values (the name, the URL, the reason) are taken from the line
/// as the engine printed them.
struct Patterns {
    /// The Antigravity on-phrase banner line.
    agy_on: Regex,
    /// The Antigravity hostname banner line; captures the name.
    agy_host: Regex,
    /// The Antigravity take-over line; captures the link.
    agy_takeover: Regex,
    /// A Claude Code line mentioning remote control; captures the link.
    claude_link: Regex,
    /// The off banner line (the engine's own line, not the word inside
    /// conversation text).
    off: Regex,
    /// The unavailable banner line; captures the printed reason.
    unavailable: Regex,
}

fn patterns() -> &'static Patterns {
    static PATTERNS: OnceLock<Patterns> = OnceLock::new();
    PATTERNS.get_or_init(|| Patterns {
        agy_on: Regex::new(r"(?i)^\s*remote\s+control\s+on\s+for\s+this\s+session\.?\s*$").unwrap(),
        agy_host: Regex::new(r"(?i)^\s*host\s*name\s*:\s*([A-Za-z0-9._-]+)").unwrap(),
        agy_takeover: Regex::new(
            r"(?i)open\s+(https://\S+?)\s+on\s+another\s+device\s+to\s+take\s+over",
        )
        .unwrap(),
        claude_link: Regex::new(r"(?i)remote\s+control.*?(https://\S+)").unwrap(),
        off: Regex::new(r"(?i)^\s*remote\s+control\s+(?:is\s+)?off\.?\s*$").unwrap(),
        unavailable: Regex::new(r"(?i)^\s*remote\s+control\s+(?:is\s+)?unavailable\s*:\s*(.*)$")
            .unwrap(),
    })
}

/// The lowercased host of an https URL.
fn host_of(url: &str) -> Option<String> {
    let host = url
        .strip_prefix("https://")?
        .split('/')
        .next()?
        .split(':')
        .next()?
        .to_ascii_lowercase();
    (!host.is_empty()).then_some(host)
}

/// The hosts an engine's remote-control link may point to. The Antigravity
/// banner uses `antigravity.google.com`; both it and the bare
/// `antigravity.google` host (and their subdomains) are the engine's own.
fn host_allowed(engine: &str, host: &str) -> bool {
    match engine {
        "antigravity" => {
            host == "antigravity.google"
                || host == "antigravity.google.com"
                || host.ends_with(".antigravity.google")
                || host.ends_with(".antigravity.google.com")
        }
        "claude-code" => host == "claude.ai" || host.ends_with(".claude.ai"),
        _ => false,
    }
}

/// The link as printed, without the sentence punctuation right after it.
fn clean_url(raw: &str) -> String {
    raw.trim_end_matches(['.', ',', ';', ':', '!', '?'])
        .to_string()
}

/// A streaming detector fed from the session's PTY output. See the module
/// docs.
pub struct RemoteControlDetector {
    engine: String,
    fallback_name: Option<String>,
    screen: Parser,
    /// The row the cursor last left: everything above it has been read.
    last_cursor_row: u16,
    state: String,
    name: Option<String>,
    url: Option<String>,
    message: Option<String>,
}

impl RemoteControlDetector {
    pub fn new(engine: String, fallback_name: Option<String>) -> Self {
        Self {
            engine,
            fallback_name,
            screen: Parser::new(
                NonZeroU16::new(SCREEN_ROWS).unwrap(),
                NonZeroU16::new(SCREEN_COLS).unwrap(),
                0,
            ),
            last_cursor_row: 0,
            state: STATE_PENDING.to_string(),
            name: None,
            url: None,
            message: None,
        }
    }

    /// Feed one raw PTY output chunk. Returns the new status only when the
    /// detected state, name, URL, or message changed.
    pub fn feed(&mut self, chunk: &[u8]) -> Option<SessionRemoteControlStatus> {
        self.screen.process(chunk);
        let mut changed = false;
        let cursor_row = self.screen.screen().cursor_position().0;
        if cursor_row > self.last_cursor_row {
            // The rows the cursor left behind are complete lines.
            let rows: Vec<String> = self.screen.screen().rows(0, SCREEN_COLS).collect();
            let mut row = self.last_cursor_row;
            while row < cursor_row {
                let mut logical = rows.get(usize::from(row)).cloned().unwrap_or_default();
                // A wrapped row continues on the next physical row(s), once
                // those rows are complete too (strictly below the cursor).
                let mut consumed: u16 = 0;
                while self.screen.screen().row_wrapped(row + consumed)
                    && row + 1 + consumed < cursor_row
                {
                    match rows.get(usize::from(row + 1 + consumed)) {
                        Some(next) => {
                            logical.push_str(next);
                            consumed += 1;
                        }
                        None => break,
                    }
                }
                if !logical.trim().is_empty() {
                    changed = self.on_line(&logical) || changed;
                }
                row += 1 + consumed;
            }
            // A wrapped row whose continuation is still the in-progress
            // cursor row is finalized when the cursor moves below it.
            self.last_cursor_row =
                if cursor_row > 0 && self.screen.screen().row_wrapped(cursor_row - 1) {
                    cursor_row - 1
                } else {
                    cursor_row
                };
        } else if cursor_row < self.last_cursor_row {
            // The cursor moved up (a redraw); nothing new is complete.
            self.last_cursor_row = cursor_row;
        }
        if changed {
            Some(self.current())
        } else {
            None
        }
    }

    /// The currently detected status.
    pub fn current(&self) -> SessionRemoteControlStatus {
        SessionRemoteControlStatus {
            state: self.state.clone(),
            name: self.name.clone(),
            url: self.url.clone(),
            message: self.message.clone(),
        }
    }

    /// The detected URL, if any.
    pub fn url(&self) -> Option<&str> {
        self.url.as_deref()
    }

    /// Replace the known URL in `s` (used to keep it out of log tails).
    pub fn redact(&self, s: &str) -> String {
        match &self.url {
            Some(url) if !url.is_empty() => s.replace(url.as_str(), "[redacted]"),
            _ => s.to_string(),
        }
    }

    /// Match one complete terminal line (escape sequences already removed
    /// by the parser, original case) against the engine's banner lines.
    /// Returns whether the reported status changed.
    fn on_line(&mut self, line: &str) -> bool {
        let line = line.trim();
        let p = patterns();
        // Both engines: the unavailable and off banners are whole lines.
        if let Some(caps) = p.unavailable.captures(line) {
            let reason = caps[1].trim().chars().take(200).collect::<String>();
            return self.emit(
                STATE_UNAVAILABLE.to_string(),
                None,
                None,
                (!reason.is_empty()).then_some(reason),
            );
        }
        if p.off.is_match(line) {
            return self.emit(STATE_OFF.to_string(), self.name.clone(), None, None);
        }
        match self.engine.as_str() {
            "antigravity" => {
                if p.agy_on.is_match(line) {
                    // The name and the link lines follow; still pending.
                    return false;
                }
                if let Some(caps) = p.agy_host.captures(line) {
                    // Remember the name for the link line.
                    self.name = Some(caps[1].to_string());
                    return false;
                }
                if let Some(caps) = p.agy_takeover.captures(line) {
                    let url = clean_url(&caps[1]);
                    if host_of(&url).is_some_and(|h| host_allowed("antigravity", &h)) {
                        return self.emit(
                            STATE_ON.to_string(),
                            self.name.clone().or_else(|| self.fallback_name.clone()),
                            Some(url),
                            None,
                        );
                    }
                }
                false
            }
            "claude-code" => {
                if let Some(caps) = p.claude_link.captures(line) {
                    let url = clean_url(&caps[1]);
                    if host_of(&url).is_some_and(|h| host_allowed("claude-code", &h)) {
                        return self.emit(
                            STATE_ON.to_string(),
                            self.fallback_name.clone(),
                            Some(url),
                            None,
                        );
                    }
                }
                false
            }
            _ => false,
        }
    }

    /// Record a new status. Returns whether it changed.
    fn emit(
        &mut self,
        state: String,
        name: Option<String>,
        url: Option<String>,
        message: Option<String>,
    ) -> bool {
        let changed = (state.as_str(), &name, &url, &message)
            != (self.state.as_str(), &self.name, &self.url, &self.message);
        if changed {
            self.state = state;
            self.name = name;
            self.url = url;
            self.message = message;
        }
        changed
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn agy() -> RemoteControlDetector {
        RemoteControlDetector::new("antigravity".to_string(), Some("rc-name".to_string()))
    }

    fn cc() -> RemoteControlDetector {
        RemoteControlDetector::new("claude-code".to_string(), Some("rc-name".to_string()))
    }

    #[test]
    fn detector_active_matrix() {
        assert!(detector_active("antigravity", None));
        assert!(detector_active("antigravity", Some(true)));
        assert!(!detector_active("antigravity", Some(false)));
        assert!(detector_active("claude-code", None));
        assert!(!detector_active("claude-code", Some(false)));
        assert!(!detector_active("opencode", None));
        assert!(!detector_active("opencode", Some(true)));
        assert!(!detector_active("", None));
    }

    #[test]
    fn pending_initially() {
        let d = agy();
        let s = d.current();
        assert_eq!(s.state, "Pending");
        assert!(s.name.is_none() && s.url.is_none() && s.message.is_none());
    }

    #[test]
    fn antigravity_banner_with_terminal_codes_keeps_the_original_case() {
        let mut d = agy();
        assert!(d.feed(b"Remote control on for this session.\r\n").is_none());
        assert!(d.feed(b"Host\x1b[1mname: My-Host_2\x1b[0m\r\n").is_none());
        let s = d
            .feed(b"Open https://antigravity.google.com/r/AbC-123 on another device to take over;\r\n")
            .expect("on once the link line arrives");
        assert_eq!(s.state, "On");
        assert_eq!(s.name.as_deref(), Some("My-Host_2"));
        assert_eq!(
            s.url.as_deref(),
            Some("https://antigravity.google.com/r/AbC-123")
        );
    }

    #[test]
    fn box_characters_around_the_banner_at_every_split_offset() {
        // Box-drawing characters are three-byte UTF-8; the stream is fed in
        // two chunks at every byte offset, including inside a character.
        let stream = [
            "╔══════════════════════╗\r\n",
            "Remote control on for this session.\r\n",
            "Hostname: my-host\r\n",
            "Open https://antigravity.google.com/r/abc12def456 on another device to take over;\r\n",
            "╚══════════════════════╝\r\n",
        ]
        .concat();
        let bytes = stream.as_bytes();
        for at in 1..bytes.len() {
            let mut d = agy();
            let first = d.feed(&bytes[..at]);
            let second = d.feed(&bytes[at..]);
            let changes = first.is_some() as u32 + second.is_some() as u32;
            assert_eq!(
                changes, 1,
                "exactly one status change at split {at}, got first={first:?} second={second:?}",
            );
            let s = d.current();
            assert_eq!(s.state, "On", "state at split {at}");
            assert_eq!(s.name.as_deref(), Some("my-host"), "name at split {at}");
            assert_eq!(
                s.url.as_deref(),
                Some("https://antigravity.google.com/r/abc12def456"),
                "url at split {at}"
            );
        }
    }

    #[test]
    fn antigravity_unavailable_reason() {
        let mut d = agy();
        let s = d
            .feed(b"Remote control is unavailable: no sign-in on this device\r\n")
            .expect("unavailable");
        assert_eq!(s.state, "Unavailable");
        assert_eq!(s.message.as_deref(), Some("no sign-in on this device"));
        assert!(s.url.is_none());
    }

    #[test]
    fn antigravity_unavailable_reason_without_is() {
        let mut d = agy();
        let s = d
            .feed(b"Remote control unavailable: no sign-in on this device\r\n")
            .expect("unavailable");
        assert_eq!(s.state, "Unavailable");
        assert_eq!(s.message.as_deref(), Some("no sign-in on this device"));
        assert!(s.url.is_none());
    }

    #[test]
    fn antigravity_google_and_google_com_hosts_are_accepted() {
        // The engine's own hosts: antigravity.google.com (the real banner)
        // and antigravity.google, plus their subdomains.
        for host in [
            "antigravity.google.com",
            "antigravity.google",
            "rc.antigravity.google.com",
            "rc.antigravity.google",
        ] {
            let mut d = agy();
            d.feed(b"Remote control on for this session.\r\n");
            d.feed(b"Hostname: my-host\r\n");
            let line =
                format!("Open https://{host}/r/abc12def456 on another device to take over;\r\n");
            let s = d.feed(line.as_bytes()).expect("on");
            assert_eq!(s.state, "On", "host {host} must be accepted");
            assert_eq!(
                s.url.as_deref(),
                Some(format!("https://{host}/r/abc12def456").as_str())
            );
        }
        // Lookalike hosts that merely contain the engine's domain are not
        // the engine's own and must not be believed.
        for host in [
            "antigravity.google.com.evil.com",
            "notantigravity.google",
            "xantigravity.google.com",
        ] {
            let mut d = agy();
            d.feed(b"Remote control on for this session.\r\n");
            d.feed(b"Hostname: my-host\r\n");
            let line =
                format!("Open https://{host}/r/abc12def456 on another device to take over;\r\n");
            assert!(
                d.feed(line.as_bytes()).is_none(),
                "host {host} must be rejected"
            );
            let s = d.current();
            assert_eq!(s.state, "Pending", "host {host} must not switch the state");
        }
    }

    #[test]
    fn antigravity_off_after_on() {
        let mut d = agy();
        d.feed(b"Remote control on for this session.\r\n");
        d.feed(b"Hostname: my-host\r\n");
        d.feed(
            b"Open https://antigravity.google.com/r/abc12def456 on another device to take over;\r\n",
        );
        assert_eq!(d.current().state, "On");
        let s = d.feed(b"Remote control off\r\n").expect("off");
        assert_eq!(s.state, "Off");
        assert!(s.url.is_none());
        assert_eq!(s.name.as_deref(), Some("my-host"));
    }

    #[test]
    fn claude_code_link_keeps_the_original_case() {
        let mut d = cc();
        let s = d
            .feed(b"\x1b[1mRemote control is active: https://claude.ai/code/r/AbC-987\x1b[0m\r\n")
            .expect("on");
        assert_eq!(s.state, "On");
        assert_eq!(s.url.as_deref(), Some("https://claude.ai/code/r/AbC-987"));
        assert_eq!(s.name.as_deref(), Some("rc-name"));
    }

    #[test]
    fn conversation_text_does_not_change_the_state() {
        // Claude Code: the words and links of the conversation are not the
        // engine's banner lines; only a link to claude.ai is believed.
        let mut d = cc();
        d.feed(b"Let me turn off the remote control for you.\r\n");
        d.feed(b"You can read about it at https://docs.example.com/remote-control.\r\n");
        d.feed(b"The remote control page is at https://github.com/anthropics/claude-code.\r\n");
        d.feed(b"please note: remote control on for this session is a feature\r\n");
        let s = d.current();
        assert_eq!(s.state, "Pending");
        assert!(s.name.is_none() && s.url.is_none() && s.message.is_none());

        // Antigravity: the off and unavailable banners must be the engine's
        // own lines, and the link must point to the engine's own host.
        let mut d = agy();
        d.feed(b"I have switched the remote control off in the config.\r\n");
        d.feed(b"Open https://evil.example.com/r/abc on another device to take over\r\n");
        d.feed(b"remote control is unavailable because of a sign-in problem, apparently\r\n");
        d.feed(b"please note that remote control off means nothing here\r\n");
        let s = d.current();
        assert_eq!(s.state, "Pending");
        assert!(s.name.is_none() && s.url.is_none() && s.message.is_none());
    }

    #[test]
    fn on_phrase_alone_stays_pending_until_the_link() {
        let mut d = agy();
        d.feed(b"Remote control on for this session.\r\n");
        d.feed(b"Hostname: my-host\r\n");
        let s = d.current();
        assert_eq!(s.state, "Pending");
        // The remembered name is used once the link line arrives.
        let s = d
            .feed(b"Open https://antigravity.google.com/r/abc12def456 on another device to take over;\r\n")
            .expect("on");
        assert_eq!(s.name.as_deref(), Some("my-host"));
    }

    #[test]
    fn banner_printed_with_cursor_forward_instead_of_spaces() {
        // A text interface positions the second half of a line with a
        // cursor-forward escape instead of printing spaces.
        let mut d = agy();
        d.feed(b"Remote control");
        d.feed(b"\x1b[4C");
        d.feed(b"on for this session.\r\n");
        d.feed(b"Hostname: my-host\r\n");
        let s = d
            .feed(
                b"Open https://antigravity.google.com/r/abc12def456 on another device to take over;\r\n",
            )
            .expect("on");
        assert_eq!(s.state, "On");
        assert_eq!(s.name.as_deref(), Some("my-host"));
        assert_eq!(
            s.url.as_deref(),
            Some("https://antigravity.google.com/r/abc12def456")
        );
    }

    #[test]
    fn link_wrapped_at_80_columns() {
        // A long link wraps over two rows of the 80-column screen; the
        // logical line is the two rows read together.
        let mut d = agy();
        d.feed(b"Remote control on for this session.\r\n");
        d.feed(b"Hostname: my-host\r\n");
        let line = format!(
            "{}Open https://antigravity.google.com/r/abc12def456 on another device to take over;\r\n",
            " ".repeat(85)
        );
        let s = d.feed(line.as_bytes()).expect("on");
        assert_eq!(s.state, "On");
        assert_eq!(s.name.as_deref(), Some("my-host"));
        assert_eq!(
            s.url.as_deref(),
            Some("https://antigravity.google.com/r/abc12def456")
        );
    }

    #[test]
    fn url_is_redacted_from_log_tails() {
        let mut d = agy();
        d.feed(b"Remote control on for this session.\r\n");
        d.feed(b"Hostname: my-host\r\n");
        d.feed(
            b"Open https://antigravity.google.com/r/AbC-123 on another device to take over;\r\n",
        );
        let url = d.current().url.expect("url");
        let redacted = d.redact(&format!("last output: Open {url} now"));
        assert_eq!(redacted, "last output: Open [redacted] now");
        assert!(!redacted.contains("AbC-123"));
    }

    #[test]
    fn state_does_not_regress_on_plain_output() {
        let mut d = agy();
        d.feed(b"Remote control on for this session.\r\n");
        d.feed(b"Hostname: my-host\r\n");
        d.feed(
            b"Open https://antigravity.google.com/r/abc12def456 on another device to take over;\r\n",
        );
        assert_eq!(d.current().state, "On");
        // Long runs of plain output (dropped lines) never change the state.
        for _ in 0..4 {
            let filler = "x".repeat(8 * 1024);
            assert!(d.feed(filler.as_bytes()).is_none());
        }
        let s = d.current();
        assert_eq!(s.state, "On");
        assert_eq!(
            s.url.as_deref(),
            Some("https://antigravity.google.com/r/abc12def456")
        );
    }
}
