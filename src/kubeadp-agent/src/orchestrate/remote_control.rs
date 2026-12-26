//! Reading a session's remote control from the engine's terminal output.
//!
//! The session's PTY forwarder feeds every raw output chunk into
//! [`RemoteControlDetector::feed`]. The detector keeps the terminal's state
//! in a screen model (`vt100`): cursor movement, overwrites and line wraps
//! are handled by the model, not by hand. After every line feed the
//! detector reads the whole screen (a wrapped line continues on the next
//! physical row), so a banner is matched while it is on the screen even
//! when the screen scrolls, and of the banners on the screen the lowest
//! matching one decides the state. The complete banner lines are matched
//! with regular expressions.
//! Conversation text printed by the model never changes the state: only the
//! banner lines the engine itself prints are believed, and of the links it
//! prints only the ones pointing to the engine's own host are read
//! (Antigravity: the host of its own banner). Detected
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
/// (the default when unset) and the engine must report its remote control
/// in the terminal (Antigravity only). OpenCode and Claude Code never do
/// (Claude Code reports through its state file instead).
pub fn detector_active(engine: &str, remote_control: Option<bool>) -> bool {
    remote_control.unwrap_or(true) && engine == "antigravity"
}

/// The banner-line patterns of the engines. Matching is case-insensitive,
/// and the whitespace between the words is arbitrary: a text interface
/// positions its words with cursor movement, not printed spaces. The
/// captured values (the name, the URL, the reason) are taken from the line
/// as the engine printed them.
struct Patterns {
    /// The Antigravity hostname banner line; captures the name.
    agy_host: Regex,
    /// The Antigravity take-over line; captures the link.
    agy_takeover: Regex,
    /// The off banner line (the engine's own line, not the word inside
    /// conversation text).
    off: Regex,
    /// The unavailable banner line; captures the printed reason.
    unavailable: Regex,
}

fn patterns() -> &'static Patterns {
    static PATTERNS: OnceLock<Patterns> = OnceLock::new();
    PATTERNS.get_or_init(|| Patterns {
        agy_host: Regex::new(r"(?i)^\s*host\s*name\s*:\s*([A-Za-z0-9._-]+)").unwrap(),
        agy_takeover: Regex::new(
            r"(?i)open\s+(https://\S+?)\s+on\s+another\s+device\s+to\s+(?:take\s+over|continue)\b",
        )
        .unwrap(),
        off: Regex::new(
            r"(?i)^\s*(?:⎿\s*)?remote\s+control\s+(?:is\s+)?off(?:\.?|\.\s+this\s+machine\b.*)\s*$",
        )
        .unwrap(),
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
fn host_allowed(host: &str) -> bool {
    host == "antigravity.google"
        || host == "antigravity.google.com"
        || host.ends_with(".antigravity.google")
        || host.ends_with(".antigravity.google.com")
}

/// The link as printed, without the sentence punctuation right after it.
fn clean_url(raw: &str) -> String {
    raw.trim_end_matches(['.', ',', ';', ':', '!', '?'])
        .to_string()
}

/// A streaming detector fed from the session's PTY output. See the module
/// docs.
pub struct RemoteControlDetector {
    fallback_name: Option<String>,
    screen: Parser,
    /// The rows of the screen after the last scan: a scan is skipped while
    /// the screen text is unchanged.
    last_screen: Vec<String>,
    /// The name of the last hostname line; reported with the link line.
    host: Option<String>,
    state: String,
    name: Option<String>,
    url: Option<String>,
    message: Option<String>,
}

impl RemoteControlDetector {
    pub fn new(fallback_name: Option<String>) -> Self {
        Self {
            fallback_name,
            screen: Parser::new(
                NonZeroU16::new(SCREEN_ROWS).unwrap(),
                NonZeroU16::new(SCREEN_COLS).unwrap(),
                0,
            ),
            last_screen: Vec::new(),
            host: None,
            state: STATE_PENDING.to_string(),
            name: None,
            url: None,
            message: None,
        }
    }

    /// Re-aligns the screen model to the terminal's current size (the viewer
    /// may have resized the pty). A resize re-wraps the rows on screen, so
    /// the next scan re-reads them from scratch.
    pub fn resize(&mut self, rows: u16, cols: u16) {
        let (Some(r), Some(c)) = (NonZeroU16::new(rows), NonZeroU16::new(cols)) else {
            return;
        };
        self.screen.set_size(r, c);
        self.last_screen.clear();
    }

    /// Feed one raw PTY output chunk. Returns the new status only when the
    /// detected state, name, URL, or message changed.
    ///
    /// The chunk is fed to the screen model in pieces split after each line
    /// feed, and after every piece the whole screen is read: a banner stays
    /// visible while it is on the screen, a chunk longer than the screen
    /// would otherwise lose its upper lines before they are read, and once
    /// the screen is full and scrolls, only a whole-screen read still sees
    /// the new lines.
    pub fn feed(&mut self, chunk: &[u8]) -> Option<SessionRemoteControlStatus> {
        // `\n` can never occur inside a multi-byte UTF-8 sequence, so the
        // chunk can be split at the line feeds byte-wise.
        let before = self.current();
        let mut rest = chunk;
        loop {
            match rest.iter().position(|b| *b == b'\n') {
                Some(i) => {
                    // A piece ends with its line feed: the feed finalizes
                    // the line in the screen model.
                    self.screen.process(&rest[..=i]);
                    rest = &rest[i + 1..];
                }
                None => {
                    // The final remainder (its line not fed yet) too.
                    self.screen.process(rest);
                    rest = &[];
                }
            }
            self.scan_screen();
            if rest.is_empty() {
                break;
            }
        }
        // An older banner that is still visible is read again on every scan,
        // so only the state after the lowest one counts as a change.
        let after = self.current();
        (after != before).then_some(after)
    }

    /// Reads the whole screen, top to bottom, and matches its lines. The
    /// scan is skipped while the screen text is unchanged; the scan walks
    /// on to the lower lines, so the lowest matching banner decides.
    fn scan_screen(&mut self) {
        let (_, cols) = self.screen.screen().size();
        let rows: Vec<String> = self.screen.screen().rows(0, cols.get()).collect();
        if rows == self.last_screen {
            return;
        }
        // Cloned, not moved: the scan below walks `rows` line by line.
        self.last_screen = rows.clone();
        let mut lines: Vec<String> = Vec::new();
        let mut row = 0usize;
        while row < rows.len() {
            let mut logical = rows[row].clone();
            // A wrapped row continues on the next physical row(s).
            let mut consumed = 0usize;
            while self.screen.screen().row_wrapped((row + consumed) as u16)
                && row + 1 + consumed < rows.len()
            {
                logical.push_str(&rows[row + 1 + consumed]);
                consumed += 1;
            }
            if !logical.trim().is_empty() {
                lines.push(logical.trim().to_string());
            }
            row += 1 + consumed;
        }
        for (i, line) in lines.iter().enumerate() {
            // A link too long for the row stands on lines of its own, between
            // "Open" and "on another device to ...".
            if line.eq_ignore_ascii_case("open") {
                let rest = &lines[i + 1..lines.len().min(i + 10)];
                let end = rest
                    .iter()
                    .position(|l| l.to_ascii_lowercase().starts_with("on another device"));
                if let Some(end) = end {
                    let link = rest[..end].concat();
                    self.on_line(&format!("Open {link} {}", rest[end]));
                }
            } else {
                self.on_line(line);
            }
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
    fn on_line(&mut self, line: &str) {
        let line = line.trim();
        let p = patterns();
        // The unavailable and off banners are whole lines of the engine's
        // own output.
        if let Some(caps) = p.unavailable.captures(line) {
            let reason = caps[1].trim().chars().take(200).collect::<String>();
            self.set(
                STATE_UNAVAILABLE.to_string(),
                None,
                None,
                (!reason.is_empty()).then_some(reason),
            );
        } else if p.off.is_match(line) {
            self.set(STATE_OFF.to_string(), self.name.clone(), None, None);
        } else if let Some(caps) = p.agy_host.captures(line) {
            // Remember the name for the link line.
            self.host = Some(caps[1].to_string());
        } else if let Some(caps) = p.agy_takeover.captures(line) {
            let url = clean_url(&caps[1]);
            if host_of(&url).is_some_and(|h| host_allowed(&h)) {
                let name = self.host.clone().or_else(|| self.fallback_name.clone());
                self.set(STATE_ON.to_string(), name, Some(url), None);
            }
        }
    }

    /// Record the status a banner reports.
    fn set(
        &mut self,
        state: String,
        name: Option<String>,
        url: Option<String>,
        message: Option<String>,
    ) {
        self.state = state;
        self.name = name;
        self.url = url;
        self.message = message;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn agy() -> RemoteControlDetector {
        RemoteControlDetector::new(Some("rc-name".to_string()))
    }

    #[test]
    fn detector_active_matrix() {
        assert!(detector_active("antigravity", None));
        assert!(detector_active("antigravity", Some(true)));
        assert!(!detector_active("antigravity", Some(false)));
        // Claude Code reports its remote control through its state file, not
        // the terminal: the terminal detector never runs for it.
        assert!(!detector_active("claude-code", None));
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

    /// A resumed conversation prints another sentence and a link that takes
    /// two lines.
    #[test]
    fn antigravity_banner_of_a_resumed_conversation() {
        let mut d = agy();
        let s = d
            .feed(
                "> /remote-control\r\n  ⎿  Remote control on for this session.\r\n     \
                 Hostname: pod-7-hollow-vortex\r\n     Open\r\n     \
                 https://antigravity.google.com/r/0ab2504e-2b8f-4df3-bc09-272f6469da6f?\r\n     \
                 p=c%2F9642cf8f-91fa\r\n     on another device to continue this conversation.\r\n"
                    .as_bytes(),
            )
            .expect("on");
        assert_eq!(s.state, "On");
        assert_eq!(s.name.as_deref(), Some("pod-7-hollow-vortex"));
        assert_eq!(
            s.url.as_deref(),
            Some("https://antigravity.google.com/r/0ab2504e-2b8f-4df3-bc09-272f6469da6f?p=c%2F9642cf8f-91fa")
        );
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
    fn antigravity_banner_with_the_link_on_its_own_line() {
        // As Antigravity CLI 1.6.4 prints it into 80 columns.
        let mut d = agy();
        d.feed(b"\x1b[34;1m> /remote-control\x1b[m\r\n\x1b[34;1m  \xe2\x8e\xbf  \x1b[37;22mRemote control on for this session.\x1b[m\n\x1b[35D");
        d.feed(b"\x1b[37mHostname: agent-server-5578c7b98f-cznn2-orbital-spark\x1b[m\n\x1b[53D\x1b[37mOpen\x1b[m\n\x1b[4D");
        let url = "https://antigravity.google.com/r/00000000-0000-4000-8000-000000000001-v2";
        d.feed(
            format!("\x1b[34;4m\x1b]8;id=a;{url}\x07{url}\x1b[m\x1b]8;;\x07\n\x1b[72D").as_bytes(),
        );
        let s = d
            .feed(b"\x1b[37mon another device to take over.\x1b[m\r\n\n")
            .expect("on");
        assert_eq!(s.state, "On");
        assert_eq!(s.url.as_deref(), Some(url));
        assert_eq!(
            s.name.as_deref(),
            Some("agent-server-5578c7b98f-cznn2-orbital-spark")
        );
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
        // Both banners stay on the screen: further output is no change.
        assert!(d.feed(b"some output\r\n").is_none());
        assert_eq!(d.current().state, "Off");
        assert_eq!(s.name.as_deref(), Some("my-host"));
    }

    #[test]
    fn antigravity_off_with_its_explanation() {
        // As Antigravity CLI 1.6.4 answers `/remote-control off`.
        let mut d = agy();
        d.feed(
            "  ⎿  Remote control off. This machine is no longer reachable from other\r\n     devices.\r\n"
                .as_bytes(),
        );
        assert_eq!(d.current().state, "Off");
    }

    #[test]
    fn conversation_text_does_not_change_the_state() {
        // The words and links of the conversation are not the engine's
        // banner lines: the off and unavailable banners must be the engine's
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

    /// A banner printed after the screen is already full (and therefore
    /// scrolls as it is printed) is still read: with the cursor-row tracking
    /// nothing was ever read again once the cursor parked on the last row.
    #[test]
    fn a_banner_printed_after_the_screen_is_full_is_still_read() {
        let mut d = agy();
        let filler: String = (0..200).map(|i| format!("line {i}\r\n")).collect();
        assert!(d.feed(filler.as_bytes()).is_none());
        assert_eq!(d.current().state, "Pending");
        let s = d
            .feed(
                b"Remote control on for this session.\r\n\
                   Hostname: my-host\r\n\
                   Open https://antigravity.google.com/r/AbC-123 on another device to take over\r\n",
            )
            .expect("the banner must be read even though the screen scrolls");
        assert_eq!(s.state, "On");
        assert_eq!(s.name.as_deref(), Some("my-host"));
        assert_eq!(
            s.url.as_deref(),
            Some("https://antigravity.google.com/r/AbC-123")
        );
    }

    /// A chunk longer than the screen keeps only its last rows, but the
    /// banner in the middle of the chunk is read when its line is processed
    /// (before the following lines scroll it off).
    #[test]
    fn a_banner_in_the_middle_of_a_chunk_longer_than_the_screen_is_read() {
        let mut d = agy();
        let mut chunk = String::new();
        for i in 0..40 {
            chunk.push_str(&format!("line {i}\r\n"));
        }
        chunk.push_str("Remote control on for this session.\r\n");
        chunk.push_str("Hostname: my-host\r\n");
        chunk.push_str(
            "Open https://antigravity.google.com/r/AbC-123 on another device to take over\r\n",
        );
        for i in 40..95 {
            chunk.push_str(&format!("tail {i}\r\n"));
        }
        let s = d
            .feed(chunk.as_bytes())
            .expect("the banner must be read while it is on the screen");
        assert_eq!(s.state, "On");
        assert_eq!(s.name.as_deref(), Some("my-host"));
        assert_eq!(
            s.url.as_deref(),
            Some("https://antigravity.google.com/r/AbC-123")
        );
    }

    /// Of the banners on the screen, the lowest one decides: the off line
    /// printed after the on banner (both still visible) reports Off.
    #[test]
    fn the_lowest_visible_banner_decides() {
        let mut d = agy();
        d.feed(b"Remote control on for this session.\r\n");
        d.feed(b"Hostname: my-host\r\n");
        d.feed(b"Open https://antigravity.google.com/r/AbC-123 on another device to take over\r\n");
        assert_eq!(d.current().state, "On");
        let s = d
            .feed(b"Remote control off\r\n")
            .expect("the off line below the on banner decides");
        assert_eq!(s.state, "Off");
        assert_eq!(s.name.as_deref(), Some("my-host"));
        assert_eq!(s.url.as_deref(), None);
    }

    /// The screen model follows the terminal size: after a resize to 200
    /// columns, a line longer than the default width fits without wrapping
    /// (at 80 columns the same line wraps).
    #[test]
    fn the_screen_model_follows_a_resize() {
        let mut d = agy();
        let (rows, cols) = (
            d.screen.screen().size().0.get(),
            d.screen.screen().size().1.get(),
        );
        assert_eq!((rows, cols), (SCREEN_ROWS, SCREEN_COLS));
        d.resize(40, 200);
        let (rows, cols) = (
            d.screen.screen().size().0.get(),
            d.screen.screen().size().1.get(),
        );
        assert_eq!((rows, cols), (40, 200));
        // Longer than the default width, shorter than the resized width.
        let mut line = String::from("Open https://antigravity.google.com/r/");
        for _ in 0..120 {
            line.push('a');
        }
        line.push_str(" on another device to take over\r\n");
        assert!(line.len() > 80 && line.len() < 200);
        let s = d.feed(line.as_bytes()).expect("the takeover banner");
        assert!(
            !d.screen.screen().row_wrapped(0),
            "no wrapping at 200 columns"
        );
        assert_eq!(s.state, STATE_ON);
        assert_eq!(s.name.as_deref(), Some("rc-name"));
    }
}
