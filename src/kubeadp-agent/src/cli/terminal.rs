//! Terminal client of `agent attach` and `session attach`.
//!
//! One thread serves both directions: it waits on standard input and on the
//! connection, so nothing is left behind when either side ends.

use anyhow::{anyhow, bail, Context, Result};
use serde_json::{json, Value};
use std::io::{ErrorKind, IsTerminal, Write};
use std::net::{TcpStream, ToSocketAddrs};
use std::os::fd::{AsRawFd, RawFd};
use std::time::Duration;
use tungstenite::client::IntoClientRequest;
use tungstenite::http::{header::AUTHORIZATION, HeaderValue, Uri};
use tungstenite::protocol::frame::coding::CloseCode;
use tungstenite::stream::MaybeTlsStream;
use tungstenite::{Connector, Error as WsError, HandshakeError, Message, WebSocket};

use super::cluster::ClusterClient;

/// Limit for the connection and for the handshake.
const CONNECT_TIMEOUT: Duration = Duration::from_secs(10);
/// How often the window size is compared with the one the server knows.
const TICK_MS: i32 = 250;
/// Ctrl-] leaves the terminal, Ctrl-C too when nothing can be typed.
const DETACH: u8 = 0x1d;
const CTRL_C: u8 = 0x03;

type Socket = WebSocket<MaybeTlsStream<TcpStream>>;

/// Connect to a terminal route of the server and use this terminal for it.
pub fn attach_terminal(client: &ClusterClient, path: &str, read_only: bool) -> Result<()> {
    let mut ws = connect(client, path)?;
    let stdin = std::io::stdin();
    let _raw = RawMode::enable(stdin.as_raw_fd());
    if stdin.is_terminal() {
        let mode = if read_only { "Read-only. " } else { "" };
        eprint!("{mode}Press Ctrl-] to detach.\r\n");
    }
    let mut out = std::io::stdout();
    // A read-only terminal has the size of its writer; the server refuses ours.
    let size_fd = (!read_only && out.is_terminal()).then(|| out.as_raw_fd());
    bridge(&mut ws, stdin.as_raw_fd(), size_fd, &mut out, read_only)
}

fn connect(client: &ClusterClient, path: &str) -> Result<Socket> {
    let url = format!("{}{}", client.base_url(), path);
    let url = match url.split_once("://") {
        Some(("http", rest)) => format!("ws://{rest}"),
        Some(("https", rest)) => format!("wss://{rest}"),
        _ => bail!("the server URL must start with http:// or https:// (got '{url}')"),
    };
    let uri: Uri = url
        .parse()
        .with_context(|| format!("invalid server URL '{url}'"))?;
    let tls = uri.scheme_str() == Some("wss");
    let host = uri.host().unwrap_or_default();
    let port = uri.port_u16().unwrap_or(if tls { 443 } else { 80 });

    let mut request = uri.clone().into_client_request()?;
    if let Some(token) = client.token() {
        let mut value = HeaderValue::from_str(&format!("Bearer {token}"))
            .context("the token contains characters that are not allowed in a header")?;
        value.set_sensitive(true);
        request.headers_mut().insert(AUTHORIZATION, value);
    }

    let stream = dial(host.trim_matches(['[', ']']), port)?;
    stream.set_nodelay(true)?;
    stream.set_read_timeout(Some(CONNECT_TIMEOUT))?;
    stream.set_write_timeout(Some(CONNECT_TIMEOUT))?;
    let connector = if tls {
        Connector::Rustls(client.tls_config()?)
    } else {
        Connector::Plain
    };
    match tungstenite::client_tls_with_config(request, stream, None, Some(connector)) {
        Ok((ws, _)) => Ok(ws),
        Err(HandshakeError::Interrupted(_)) => bail!("{host}:{port} did not answer in time"),
        Err(HandshakeError::Failure(WsError::Http(resp))) => {
            Err(refusal(resp.status().as_u16(), resp.body().as_deref()))
        }
        Err(HandshakeError::Failure(e)) => {
            Err(anyhow!("failed to open the terminal at {host}:{port}: {e}"))
        }
    }
}

fn dial(host: &str, port: u16) -> Result<TcpStream> {
    let mut last = None;
    for addr in (host, port)
        .to_socket_addrs()
        .with_context(|| format!("failed to resolve {host}"))?
    {
        match TcpStream::connect_timeout(&addr, CONNECT_TIMEOUT) {
            Ok(s) => return Ok(s),
            Err(e) => last = Some(e),
        }
    }
    let cause = last.map_or_else(|| "no address".to_string(), |e| e.to_string());
    Err(anyhow!("failed to connect to {host}:{port}: {cause}"))
}

/// The error of a request the server refused before the terminal opened.
fn refusal(status: u16, body: Option<&[u8]>) -> anyhow::Error {
    let parsed: Option<Value> = body.and_then(|b| serde_json::from_slice(b).ok());
    let text = |key: &str| {
        parsed
            .as_ref()
            .and_then(|v| v.get(key))
            .and_then(Value::as_str)
            .filter(|s| !s.is_empty())
    };
    match (text("error"), text("message")) {
        (Some(e), Some(m)) => anyhow!("HTTP {status}: {e}: {m}"),
        (Some(t), None) | (None, Some(t)) => anyhow!("HTTP {status}: {t}"),
        (None, None) => {
            let plain = body
                .and_then(|b| std::str::from_utf8(b).ok())
                .unwrap_or("")
                .trim();
            if plain.is_empty() || plain.starts_with('<') {
                anyhow!("the server refused the terminal: HTTP {status}")
            } else {
                anyhow!("the server refused the terminal: HTTP {status}: {plain}")
            }
        }
    }
}

fn would_block(e: &WsError) -> bool {
    matches!(e, WsError::Io(io) if matches!(io.kind(), ErrorKind::WouldBlock | ErrorKind::Interrupted))
}

/// True once everything is sent, false while the connection takes no more.
fn sent(result: tungstenite::Result<()>) -> Result<bool> {
    match result {
        Ok(()) => Ok(true),
        Err(e) if would_block(&e) => Ok(false),
        Err(WsError::ConnectionClosed | WsError::AlreadyClosed) => Ok(true),
        Err(e) => Err(anyhow!("the terminal connection failed: {e}")),
    }
}

fn bridge(
    ws: &mut Socket,
    input: RawFd,
    size_fd: Option<RawFd>,
    out: &mut impl Write,
    read_only: bool,
) -> Result<()> {
    let sock = match ws.get_ref() {
        MaybeTlsStream::Plain(s) => s,
        MaybeTlsStream::Rustls(s) => &s.sock,
        _ => bail!("unsupported connection type"),
    };
    sock.set_nonblocking(true)?;
    let sock = sock.as_raw_fd();

    let mut known_size = None;
    let mut input_open = true;
    loop {
        let size = size_fd.and_then(window_size);
        if size.is_some() && size != known_size {
            known_size = size;
            let (cols, rows) = size.unwrap_or_default();
            let frame = json!({ "type": "resize", "cols": cols, "rows": rows }).to_string();
            sent(ws.write(Message::text(frame)))?;
        }

        // Reads until nothing is left: a TLS record holds more than one message.
        loop {
            match ws.read() {
                Ok(Message::Binary(data)) => out.write_all(&data)?,
                Ok(Message::Text(text)) => control_frame(&text)?,
                Ok(Message::Close(frame)) => {
                    out.flush()?;
                    let _ = ws.flush();
                    return match frame {
                        Some(f) if f.code != CloseCode::Normal && !f.reason.is_empty() => {
                            Err(anyhow!("the terminal ended: {}", f.reason))
                        }
                        _ => Ok(()),
                    };
                }
                Ok(_) => {}
                Err(e) if would_block(&e) => break,
                Err(WsError::ConnectionClosed | WsError::AlreadyClosed) => return Ok(()),
                Err(e) => {
                    out.flush()?;
                    return Err(anyhow!("the terminal connection was lost: {e}"));
                }
            }
        }
        out.flush()?;

        let all_sent = sent(ws.flush())?;
        let mut fds = [
            libc::pollfd {
                fd: sock,
                events: if all_sent {
                    libc::POLLIN
                } else {
                    libc::POLLIN | libc::POLLOUT
                },
                revents: 0,
            },
            // A negative descriptor is ignored. Input waits while the
            // connection is full, so the memory in use stays bounded.
            libc::pollfd {
                fd: if input_open && all_sent { input } else { -1 },
                events: libc::POLLIN,
                revents: 0,
            },
        ];
        // SAFETY: `fds` is a valid array of its own length for the call.
        if unsafe { libc::poll(fds.as_mut_ptr(), fds.len() as libc::nfds_t, TICK_MS) } < 0 {
            let e = std::io::Error::last_os_error();
            if e.kind() == ErrorKind::Interrupted {
                continue;
            }
            return Err(e.into());
        }
        if fds[1].revents == 0 {
            continue;
        }

        let mut buf = [0u8; 4096];
        // SAFETY: `buf` is valid for writes of its length.
        let n = unsafe { libc::read(input, buf.as_mut_ptr().cast(), buf.len()) };
        let typed = &buf[..usize::try_from(n).unwrap_or(0)];
        let leave = typed
            .iter()
            .position(|b| *b == DETACH || (read_only && *b == CTRL_C));
        let keys = &typed[..leave.unwrap_or(typed.len())];
        if !read_only && !keys.is_empty() {
            sent(ws.write(Message::binary(keys.to_vec())))?;
        }
        if leave.is_some() {
            sent(ws.close(None))?;
            return Ok(());
        }
        if typed.is_empty() {
            // The end of a pipe: the server closes after the last output.
            input_open = false;
            sent(ws.close(None))?;
        }
    }
}

/// The server reports the state of the session and errors as text frames.
fn control_frame(text: &str) -> Result<()> {
    let Ok(frame) = serde_json::from_str::<Value>(text) else {
        return Ok(());
    };
    if frame.get("type").and_then(Value::as_str) == Some("error") {
        let message = frame
            .get("message")
            .and_then(Value::as_str)
            .unwrap_or("unknown error");
        eprint!("\r\n{message}\r\n");
    }
    Ok(())
}

fn window_size(fd: RawFd) -> Option<(u16, u16)> {
    // SAFETY: `winsize` is plain data and the kernel fills it for the call.
    let mut ws: libc::winsize = unsafe { std::mem::zeroed() };
    let rc = unsafe { libc::ioctl(fd, libc::TIOCGWINSZ, &mut ws) };
    (rc == 0 && ws.ws_col > 0 && ws.ws_row > 0).then_some((ws.ws_col, ws.ws_row))
}

/// Raw mode of the local terminal; the old mode returns on drop.
struct RawMode {
    fd: RawFd,
    old: libc::termios,
}

impl RawMode {
    /// None when `fd` is not a terminal.
    fn enable(fd: RawFd) -> Option<Self> {
        // SAFETY: `termios` is plain data that `tcgetattr` fills before use.
        unsafe {
            let mut old: libc::termios = std::mem::zeroed();
            if libc::tcgetattr(fd, &mut old) != 0 {
                return None;
            }
            let mut raw = old;
            libc::cfmakeraw(&mut raw);
            (libc::tcsetattr(fd, libc::TCSANOW, &raw) == 0).then_some(Self { fd, old })
        }
    }
}

impl Drop for RawMode {
    fn drop(&mut self) {
        // SAFETY: `old` was filled by `tcgetattr` for the same descriptor.
        unsafe {
            libc::tcsetattr(self.fd, libc::TCSANOW, &self.old);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Read;
    use std::net::TcpListener;
    use std::os::unix::net::UnixStream;
    use std::thread::JoinHandle;

    /// A server for one terminal; returns what it received.
    fn serve(first: Vec<Message>, stop_after: usize) -> (ClusterClient, JoinHandle<Vec<Message>>) {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("http://{}", listener.local_addr().unwrap());
        let handle = std::thread::spawn(move || {
            let (stream, _) = listener.accept().unwrap();
            let mut ws = tungstenite::accept(stream).unwrap();
            for m in first {
                ws.send(m).unwrap();
            }
            let mut got = Vec::new();
            while let Ok(m) = ws.read() {
                let close = m.is_close();
                got.push(m);
                if close {
                    let _ = ws.flush();
                    break;
                }
                if got.len() == stop_after {
                    let _ = ws.close(None);
                }
            }
            got
        });
        let client = ClusterClient::new(url, Some("tok".into()), None).unwrap();
        (client, handle)
    }

    #[test]
    fn typed_keys_are_sent_and_only_terminal_output_is_shown() {
        let (client, server) = serve(
            vec![
                Message::text(r#"{"type":"state","status":"running"}"#),
                Message::binary(b"hello\r\n".to_vec()),
            ],
            1,
        );
        let mut ws = connect(&client, "/t").unwrap();
        let (mut keyboard, input) = UnixStream::pair().unwrap();
        keyboard.write_all(b"ls\r").unwrap();
        let mut out = Vec::new();
        bridge(&mut ws, input.as_raw_fd(), None, &mut out, false).unwrap();
        assert_eq!(out, b"hello\r\n");
        assert_eq!(server.join().unwrap()[0], Message::binary(b"ls\r".to_vec()));
    }

    #[test]
    fn ctrl_bracket_detaches_after_the_keys_before_it() {
        let (client, server) = serve(Vec::new(), usize::MAX);
        let mut ws = connect(&client, "/t").unwrap();
        let (mut keyboard, input) = UnixStream::pair().unwrap();
        keyboard.write_all(b"a\x03b\x1dc").unwrap();
        bridge(&mut ws, input.as_raw_fd(), None, &mut Vec::new(), false).unwrap();
        drop(ws);
        let got = server.join().unwrap();
        assert_eq!(got[0], Message::binary(b"a\x03b".to_vec()));
        assert!(got[1].is_close());
    }

    #[test]
    fn nothing_is_sent_when_read_only_and_ctrl_c_detaches() {
        let (client, server) = serve(Vec::new(), usize::MAX);
        let mut ws = connect(&client, "/t").unwrap();
        let (mut keyboard, input) = UnixStream::pair().unwrap();
        keyboard.write_all(b"abc\x03").unwrap();
        bridge(&mut ws, input.as_raw_fd(), None, &mut Vec::new(), true).unwrap();
        drop(ws);
        let got = server.join().unwrap();
        assert!(got.len() == 1 && got[0].is_close(), "{got:?}");
    }

    #[test]
    fn a_refused_terminal_names_the_reason_and_the_token_is_sent() {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("http://{}/prefix/", listener.local_addr().unwrap());
        let server = std::thread::spawn(move || {
            let (mut stream, _) = listener.accept().unwrap();
            let mut head = Vec::new();
            let mut byte = [0u8; 1];
            while !head.ends_with(b"\r\n\r\n") && stream.read(&mut byte).unwrap() == 1 {
                head.push(byte[0]);
            }
            let body = r#"{"error":"Forbidden","message":"missing permission"}"#;
            write!(
                stream,
                "HTTP/1.1 403 Forbidden\r\nContent-Length: {}\r\n\r\n{body}",
                body.len()
            )
            .unwrap();
            String::from_utf8(head).unwrap().to_lowercase()
        });
        let client = ClusterClient::new(url, Some("tok".into()), None).unwrap();
        let err = connect(&client, "/t?mode=rw").unwrap_err().to_string();
        assert!(err.contains("403"), "{err}");
        let head = server.join().unwrap();
        assert!(head.starts_with("get /prefix/t?mode=rw "), "{head}");
        assert!(head.contains("authorization: bearer tok"), "{head}");
    }

    #[test]
    fn refusal_reads_both_parts_of_the_answer() {
        let e = refusal(403, Some(br#"{"error":"Forbidden","message":"no update"}"#));
        assert_eq!(e.to_string(), "HTTP 403: Forbidden: no update");
        let e = refusal(401, Some(b"Invalid or expired token\n"));
        assert_eq!(
            e.to_string(),
            "the server refused the terminal: HTTP 401: Invalid or expired token"
        );
        let e = refusal(502, Some(b"<html>"));
        assert_eq!(e.to_string(), "the server refused the terminal: HTTP 502");
    }

    #[test]
    fn https_is_accepted_and_other_schemes_are_not() {
        let client = ClusterClient::new("ftp://x", None, None).unwrap();
        let err = connect(&client, "/t").unwrap_err().to_string();
        assert!(err.contains("http:// or https://"), "{err}");

        // Nothing listens there: the address was accepted and dialled.
        let free = TcpListener::bind("127.0.0.1:0")
            .unwrap()
            .local_addr()
            .unwrap();
        let client = ClusterClient::new(format!("https://{free}"), None, None).unwrap();
        let err = connect(&client, "/t").unwrap_err().to_string();
        assert!(err.contains("failed to connect"), "{err}");
    }
}
