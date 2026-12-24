// Copyright Contributors to the kubeadp project

//! Secret redaction for terminal output, session logs and memory.
//!
//! One set of rules for every place that shows or stores output. The redactor
//! reads a stream byte by byte: a marker such as `ghp_` or `TOKEN=` is passed on
//! at once and only the value behind it is masked, so a terminal shows normal
//! output without delay and the split of the stream into chunks has no effect.

/// Token prefixes and the shortest value behind them that counts as a secret.
/// They match only at the start of a word.
const TOKENS: &[(&[u8], usize)] = &[
    (b"github_pat_", 16),
    (b"ghp_", 16),
    (b"gho_", 16),
    (b"ghu_", 16),
    (b"ghs_", 16),
    (b"ghr_", 16),
    (b"glpat-", 16),
    (b"AGE-SECRET-KEY-", 1),
    (b"sk-", 20),
    (b"AKIA", 16),
    // A Kubernetes ServiceAccount token is a JWT (`eyJ...` header): one
    // prefix covers every cluster, the char class below spans the dots.
    (b"eyJ", 32),
];
const BEARER: (&[u8], usize) = (b"Bearer ", 8);
/// Assignments whose value is a secret; longer names match by their end
/// (`MY_API_KEY=`).
const ASSIGNMENTS: &[&[u8]] = &[
    b"API_KEY=",
    b"SECRET_KEY=",
    b"TOKEN=",
    b"PASSWORD=",
    b"SECRET=",
];
const PEM_BEGIN: &[u8] = b"-----BEGIN ";
const PEM_HEADER_END: &[u8] = b"PRIVATE KEY-----";
const PEM_END: &[u8] = b"-----END ";
const REDACTED_PRIVATE_KEY: &[u8] = b"[REDACTED_PRIVATE_KEY]";
/// Longest private key body that is dropped; output after it is shown again
/// when the end line never comes.
const MAX_PEM_BODY: usize = 16 * 1024;
/// Bytes kept to recognise a marker: the longest private key header and the
/// byte before a marker fit.
const CONTEXT: usize = 64;

fn is_word_char(b: u8) -> bool {
    b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-')
}

fn is_token_char(b: u8) -> bool {
    is_word_char(b) || matches!(b, b'+' | b'/' | b'=' | b'.')
}

/// Control bytes end a value: terminal programs move the cursor with escape
/// sequences instead of writing spaces.
fn is_value_char(b: u8) -> bool {
    !b.is_ascii_whitespace() && !b.is_ascii_control() && !matches!(b, b'"' | b'\'')
}

fn is_bearer_char(b: u8) -> bool {
    is_value_char(b) && !matches!(b, b',' | b';')
}

/// Returns a copy of `buf` with the values of secrets masked and all other bytes
/// unchanged.
pub fn redact_secrets(buf: &[u8]) -> Vec<u8> {
    let mut redactor = Redactor::default();
    let mut out = redactor.feed(buf);
    out.extend(redactor.finish());
    out
}

#[derive(Default)]
enum State {
    #[default]
    Text,
    /// Behind a token prefix; `held` is the value while it is too short.
    Token {
        accepts: fn(u8) -> bool,
        min: usize,
        held: Vec<u8>,
    },
    /// Behind an assignment; `quote` is the opening quote of the value.
    Value { quote: Option<u8>, started: bool },
    /// Inside a private key: the bytes dropped so far and the last ones of them.
    Pem { dropped: usize, tail: Vec<u8> },
}

/// Redacts a stream. Only the first bytes of a value that is still too short to
/// be a secret are held back; [`Redactor::finish`] returns them at the end.
#[derive(Default)]
pub struct Redactor {
    state: State,
    /// The last bytes of the text read in [`State::Text`].
    context: Vec<u8>,
}

impl Redactor {
    pub fn feed(&mut self, chunk: &[u8]) -> Vec<u8> {
        let mut out = Vec::with_capacity(chunk.len());
        for &b in chunk {
            self.step(b, &mut out);
        }
        out
    }

    pub fn finish(&mut self) -> Vec<u8> {
        let mut out = Vec::new();
        while let State::Token { held, .. } = std::mem::take(&mut self.state) {
            for b in held {
                self.step(b, &mut out);
            }
        }
        self.context.clear();
        out
    }

    fn step(&mut self, b: u8, out: &mut Vec<u8>) {
        match &mut self.state {
            State::Text => self.text(b, out),
            State::Token { accepts, min, held } => {
                if accepts(b) {
                    if held.len() + 1 < *min {
                        held.push(b);
                    } else {
                        // Long enough: mask what was held and the rest as it comes.
                        out.resize(out.len() + held.len() + 1, b'*');
                        held.clear();
                        *min = 0;
                    }
                    return;
                }
                // Too short to be a token: the value is text and may hold a marker.
                let held = std::mem::take(held);
                self.state = State::Text;
                for h in held {
                    self.step(h, out);
                }
                self.step(b, out);
            }
            State::Value { quote, started } => {
                let first = !std::mem::replace(started, true);
                if first && matches!(b, b'"' | b'\'') {
                    *quote = Some(b);
                    out.push(b);
                    return;
                }
                let inside = match *quote {
                    Some(q) => b != q && !b.is_ascii_control(),
                    None => is_value_char(b),
                };
                if inside {
                    out.push(b'*');
                } else {
                    self.state = State::Text;
                    self.text(b, out);
                }
            }
            State::Pem { dropped, tail } => {
                *dropped += 1;
                tail.push(b);
                if tail.ends_with(PEM_END) {
                    self.state = State::Text;
                    out.extend_from_slice(PEM_END);
                } else if *dropped >= MAX_PEM_BODY {
                    self.state = State::Text;
                } else if tail.len() > PEM_END.len() {
                    tail.remove(0);
                }
            }
        }
    }

    /// Passes a byte of normal text on and enters the state its marker asks for.
    fn text(&mut self, b: u8, out: &mut Vec<u8>) {
        out.push(b);
        if self.context.len() == CONTEXT {
            self.context.remove(0);
        }
        self.context.push(b);
        // Every marker ends with one of these.
        if !matches!(b, b'_' | b'-' | b'A' | b'J' | b' ' | b'=') {
            return;
        }
        let text = self.context.as_slice();
        let word = |marker: &[u8]| {
            text.strip_suffix(marker)
                .is_some_and(|before| !before.last().is_some_and(|&b| is_word_char(b)))
        };
        let token = TOKENS.iter().find(|(prefix, _)| word(prefix));
        let next = if let Some(&(_, min)) = token {
            State::Token {
                accepts: is_token_char,
                min,
                held: Vec::new(),
            }
        } else if word(BEARER.0) {
            State::Token {
                accepts: is_bearer_char,
                min: BEARER.1,
                held: Vec::new(),
            }
        } else if ASSIGNMENTS.iter().any(|key| text.ends_with(key)) {
            State::Value {
                quote: None,
                started: false,
            }
        } else if text.ends_with(PEM_HEADER_END)
            && text.windows(PEM_BEGIN.len()).any(|w| w == PEM_BEGIN)
        {
            out.extend_from_slice(REDACTED_PRIVATE_KEY);
            State::Pem {
                dropped: 0,
                tail: Vec::new(),
            }
        } else {
            return;
        };
        self.context.clear();
        self.state = next;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn redact(text: &str) -> String {
        String::from_utf8(redact_secrets(text.as_bytes())).expect("valid utf-8")
    }

    #[test]
    fn masks_the_value_and_keeps_the_rest() {
        for (input, want) in [
            ("t ghp_1234567890abcdef end", "t ghp_**************** end"),
            ("ghp_1234567890abcdef", "ghp_****************"),
            (
                "github_pat_11ABCxyz_1234567890 x",
                "github_pat_******************* x",
            ),
            ("glpat-abcdef1234567890", "glpat-****************"),
            ("sk-abcdefghijklmnopqrst", "sk-********************"),
            ("AKIAABCDEFGHIJKLMNOP", "AKIA****************"),
            ("AGE-SECRET-KEY-1ABC", "AGE-SECRET-KEY-****"),
            ("Bearer abc.def:ghi~1, x", "Bearer *************, x"),
            ("export MY_API_KEY=top done", "export MY_API_KEY=*** done"),
            ("ACCESS_TOKEN=abc", "ACCESS_TOKEN=***"),
            ("PASSWORD=\"a b\" done", "PASSWORD=\"***\" done"),
            ("SECRET=\nnext", "SECRET=\nnext"),
            ("foo=ghp_1234567890abcdef", "foo=ghp_****************"),
            // A marker inside a value that is too short for a token.
            ("sk-PASSWORD=abc x", "sk-PASSWORD=*** x"),
            // No secrets.
            ("xghp_1234567890abcdef", "xghp_1234567890abcdef"),
            ("ghp_abc x", "ghp_abc x"),
            ("Bearer abc", "Bearer abc"),
            ("🤖 ls -la", "🤖 ls -la"),
        ] {
            assert_eq!(redact(input), want, "{input}");
        }
    }

    #[test]
    fn text_after_a_private_key_stays() {
        let key = "a\n-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY-----\nb";
        assert_eq!(
            redact(key),
            "a\n-----BEGIN RSA PRIVATE KEY-----[REDACTED_PRIVATE_KEY]-----END RSA PRIVATE KEY-----\nb"
        );
        let open = format!(
            "-----BEGIN PRIVATE KEY-----{}after",
            "x".repeat(MAX_PEM_BODY)
        );
        assert!(redact(&open).ends_with("[REDACTED_PRIVATE_KEY]after"));
        let public = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----";
        assert_eq!(redact(public), public);
    }

    #[test]
    fn terminal_control_codes_are_not_masked() {
        assert_eq!(
            redact("TOKEN=abc\x1b[0m\x1b[5;1Hnext"),
            "TOKEN=***\x1b[0m\x1b[5;1Hnext"
        );
    }

    #[test]
    fn masks_service_account_jwt_tokens() {
        let jwt =
            "eyJhbGciOiJSUzI1NiIsImtpZCI6IjEuMiJ9.eyJpc3MiOiJodHRwczovL2s4cyJ9.c2lnbmF0dXJlLXBhcnQ";
        let out = redact(&format!("token {jwt} end"));
        assert!(!out.contains("eyJpc3Mi"), "{out}");
        assert!(out.ends_with(" end"), "{out}");
        // Short look-alikes stay visible.
        assert_eq!(redact("see eyJ123 no token"), "see eyJ123 no token");
    }

    #[test]
    fn chunks_do_not_change_the_result() {
        let input = "log ghp_1234567890abcdef12 sk-ab Bearer supersecret API_KEY='x y'\n\
                     -----BEGIN PRIVATE KEY-----\nMIIB\n-----END PRIVATE KEY-----\nend sk-x"
            .as_bytes();
        let whole = redact_secrets(input);
        for size in 1..=input.len() {
            let mut redactor = Redactor::default();
            let mut out: Vec<u8> = input.chunks(size).flat_map(|c| redactor.feed(c)).collect();
            out.extend(redactor.finish());
            assert_eq!(out, whole, "chunks of {size}");
        }
        assert_eq!(
            redact_secrets(&whole),
            whole,
            "a second pass changes nothing"
        );
    }

    #[test]
    fn normal_output_is_never_held_back() {
        let mut redactor = Redactor::default();
        for typed in [
            "l", "s", " ", "-", "A", "g", "TOKEN=", "secret", "\n", "Bearer ",
        ] {
            assert_eq!(
                redactor.feed(typed.as_bytes()).len(),
                typed.len(),
                "{typed}"
            );
        }
        assert!(redactor.feed(b"short").is_empty());
        assert_eq!(redactor.finish(), b"short");
    }
}
