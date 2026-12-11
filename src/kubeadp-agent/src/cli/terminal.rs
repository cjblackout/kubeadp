//! WebSocket terminal attach client for `agent attach` and `session attach` (Phase C5).

use anyhow::{anyhow, Context, Result};
use std::io::{BufRead, BufReader, Read, Write};
use std::net::TcpStream;
use std::thread;

/// Connect to an operator `/terminal` WebSocket endpoint and bridge stdin/stdout.
pub fn attach_terminal(base_url: &str, path: &str, token: Option<&str>) -> Result<()> {
    let trimmed = base_url.trim_end_matches('/');
    let host_port = trimmed
        .strip_prefix("http://")
        .or_else(|| trimmed.strip_prefix("ws://"))
        .ok_or_else(|| {
            anyhow!(
                "terminal attach currently supports http:// or ws:// URLs (got '{}')",
                base_url
            )
        })?;
    let host_port = host_port.split('/').next().unwrap_or(host_port);

    let mut stream = TcpStream::connect(host_port)
        .with_context(|| format!("failed to connect to {}", host_port))?;

    let key = "dGhlIHNhbXBsZSBub25jZQ==";
    let mut req = format!(
        "GET {} HTTP/1.1\r\n\
         Host: {}\r\n\
         Upgrade: websocket\r\n\
         Connection: Upgrade\r\n\
         Sec-WebSocket-Key: {}\r\n\
         Sec-WebSocket-Version: 13\r\n",
        path, host_port, key
    );
    if let Some(tok) = token {
        req.push_str(&format!("Authorization: Bearer {}\r\n", tok));
    }
    req.push_str("\r\n");
    stream.write_all(req.as_bytes())?;

    let mut reader = BufReader::new(stream.try_clone()?);
    let mut status_line = String::new();
    reader.read_line(&mut status_line)?;
    if !status_line.contains("101") {
        return Err(anyhow!(
            "WebSocket handshake failed: {}",
            status_line.trim()
        ));
    }
    loop {
        let mut line = String::new();
        let n = reader.read_line(&mut line)?;
        if n == 0 || line == "\r\n" {
            break;
        }
    }

    let mut write_stream = stream.try_clone()?;
    let stdin_handle = thread::spawn(move || {
        let mut stdin = std::io::stdin();
        let mut buf = [0u8; 4096];
        while let Ok(n) = stdin.read(&mut buf) {
            if n == 0 {
                break;
            }
            let frame = encode_client_frame(0x02, &buf[..n]);
            if write_stream.write_all(&frame).is_err() {
                break;
            }
        }
        let close = encode_client_frame(0x08, &[]);
        let _ = write_stream.write_all(&close);
    });

    let mut stdout = std::io::stdout();
    while let Ok(Some((opcode, payload))) = read_server_frame(&mut reader) {
        match opcode {
            0x01 | 0x02 => {
                stdout.write_all(&payload)?;
                stdout.flush()?;
            }
            0x08 => break,
            0x09 => {
                let pong = encode_client_frame(0x0A, &payload);
                let _ = stream.write_all(&pong);
            }
            _ => {}
        }
    }

    let _ = stdin_handle.join();
    Ok(())
}

/// Encode a masked RFC 6455 client frame.
pub fn encode_client_frame(opcode: u8, payload: &[u8]) -> Vec<u8> {
    let mut out = Vec::with_capacity(payload.len() + 14);
    out.push(0x80 | (opcode & 0x0f));
    let len = payload.len();
    if len < 126 {
        out.push(0x80 | (len as u8));
    } else if len <= 65535 {
        out.push(0x80 | 126);
        out.extend_from_slice(&(len as u16).to_be_bytes());
    } else {
        out.push(0x80 | 127);
        out.extend_from_slice(&(len as u64).to_be_bytes());
    }
    let mask = [0x12u8, 0x34, 0x56, 0x78];
    out.extend_from_slice(&mask);
    for (i, b) in payload.iter().enumerate() {
        out.push(b ^ mask[i % 4]);
    }
    out
}

/// Maximum WebSocket frame payload accepted from the server (16 MiB).
const MAX_WS_FRAME_BYTES: usize = 16 * 1024 * 1024;

/// Read an unmasked RFC 6455 server frame.
pub fn read_server_frame<R: Read>(r: &mut R) -> Result<Option<(u8, Vec<u8>)>> {
    let mut hdr = [0u8; 2];
    if let Err(e) = r.read_exact(&mut hdr) {
        if e.kind() == std::io::ErrorKind::UnexpectedEof {
            return Ok(None);
        }
        return Err(e.into());
    }
    let opcode = hdr[0] & 0x0f;
    let masked = (hdr[1] & 0x80) != 0;
    let mut len = (hdr[1] & 0x7f) as usize;
    if len == 126 {
        let mut ext = [0u8; 2];
        r.read_exact(&mut ext)?;
        len = u16::from_be_bytes(ext) as usize;
    } else if len == 127 {
        let mut ext = [0u8; 8];
        r.read_exact(&mut ext)?;
        let raw_len = u64::from_be_bytes(ext);
        if raw_len > MAX_WS_FRAME_BYTES as u64 {
            return Err(anyhow!("WebSocket frame too large: {} bytes", raw_len));
        }
        len = raw_len as usize;
    }
    if len > MAX_WS_FRAME_BYTES {
        return Err(anyhow!("WebSocket frame too large: {} bytes", len));
    }
    let mut mask = [0u8; 4];
    if masked {
        r.read_exact(&mut mask)?;
    }
    let mut payload = vec![0u8; len];
    r.read_exact(&mut payload)?;
    if masked {
        for (i, b) in payload.iter_mut().enumerate() {
            *b ^= mask[i % 4];
        }
    }
    Ok(Some((opcode, payload)))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Cursor;

    #[test]
    fn frame_roundtrip_unmasked_and_masked() {
        let encoded = encode_client_frame(0x02, b"hello");
        let mut cur = Cursor::new(encoded);
        let (op, data) = read_server_frame(&mut cur).unwrap().unwrap();
        assert_eq!(op, 0x02);
        assert_eq!(data, b"hello");
    }
}
