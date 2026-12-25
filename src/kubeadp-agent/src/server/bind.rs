// Copyright Contributors to the kubeadp project

//! Loopback-guarded HTTP listener binding.
//!
//! The agent pod's jobs share the pod network namespace, so a process of a job
//! could bind the agent's loopback address on the same port and intercept
//! every local call, including the API token sent in request headers. To close
//! that gap the agent's HTTP listener holds the IPv4 and IPv6 loopback
//! addresses of its port in addition to the configured primary address, so a
//! second process can no longer take the loopback address for itself.

use anyhow::{anyhow, Context, Result};
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr, ToSocketAddrs};
use tokio::net::{TcpListener, TcpSocket};

/// Binds the agent's HTTP listener so that no other process on the shared pod
/// network can take over the loopback address and intercept local traffic
/// (which includes the API token in request headers).
///
/// The listener holds the IPv4 loopback and, when present, the IPv6 loopback
/// of the configured port in addition to the configured primary address. All
/// sockets are bound with `SO_REUSEADDR` and never with `SO_REUSEPORT`, so a
/// second process fails to bind the loopback address even when it sets
/// `SO_REUSEADDR` itself (holding the exact loopback address requires
/// `SO_REUSEPORT`, which is deliberately never enabled). Loopback addresses
/// are bound before the primary address because reusing the same port for the
/// wildcard next to an already-bound loopback needs `SO_REUSEADDR` on both.
/// If the wildcard and the loopback addresses cannot be held together on this
/// kernel, the pod's own addresses are bound instead of the wildcard.
pub fn bind_listen(listen: &str) -> Result<Vec<TcpListener>> {
    let primary = resolve_listen(listen)?;
    let port = primary
        .first()
        .map(|a| a.port())
        .ok_or_else(|| anyhow!("listen address {listen} has no port"))?;

    let mut full = loopback_addresses(port);
    append_unique(&mut full, &primary);
    if let Ok(listeners) = bind_all(&full) {
        return Ok(listeners);
    }

    // Fallback: the wildcard could not be held next to the loopback guards, so
    // bind the pod's own addresses instead, which keeps the agent reachable
    // from the network while the loopback stays guarded.
    let pod = pod_addresses(port);
    if pod.is_empty() {
        // No pod addresses could be resolved: report the primary failure
        // rather than silently dropping outbound reachability.
        return bind_all(&full);
    }
    let mut fallback = loopback_addresses(port);
    append_unique(&mut fallback, &pod);
    bind_all(&fallback)
        .with_context(|| format!("failed to bind loopback-guarded listener on {listen}"))
}

/// Binds one address with `SO_REUSEADDR` (`SO_REUSEPORT` stays off, so a peer
/// process cannot share the port) and returns the listening socket.
fn bind_one(addr: SocketAddr) -> Result<TcpListener> {
    let socket = if addr.is_ipv6() {
        TcpSocket::new_v6().context("create IPv6 socket")?
    } else {
        TcpSocket::new_v4().context("create IPv4 socket")?
    };
    socket.set_reuseaddr(true).context("set SO_REUSEADDR")?;
    socket
        .bind(addr)
        .with_context(|| format!("bind on {addr}"))?;
    socket
        .listen(1024)
        .with_context(|| format!("listen on {addr}"))
}

fn bind_all(addrs: &[SocketAddr]) -> Result<Vec<TcpListener>> {
    let mut listeners = Vec::with_capacity(addrs.len());
    for &addr in addrs {
        listeners.push(bind_one(addr)?);
    }
    Ok(listeners)
}

/// The loopback addresses of `port`, with the IPv6 one present only when the
/// kernel actually supports it.
fn loopback_addresses(port: u16) -> Vec<SocketAddr> {
    let mut addrs = vec![SocketAddr::from((Ipv4Addr::LOCALHOST, port))];
    if ipv6_available() {
        addrs.push(SocketAddr::from((Ipv6Addr::LOCALHOST, port)));
    }
    addrs
}

/// Whether the kernel has an IPv6 loopback to guard, probed by binding a UDP
/// socket on `::1` (a std-only availability check).
fn ipv6_available() -> bool {
    "[::1]:0"
        .parse::<SocketAddr>()
        .map(|addr| std::net::UdpSocket::bind(addr).is_ok())
        .unwrap_or(false)
}

fn append_unique(dst: &mut Vec<SocketAddr>, src: &[SocketAddr]) {
    for &addr in src {
        if !dst.contains(&addr) {
            dst.push(addr);
        }
    }
}

/// The pod's own addresses, resolved from the container hostname. These
/// replace the wildcard in the fallback path so the agent stays reachable from
/// the cluster network while the loopback addresses are guarded.
fn pod_addresses(port: u16) -> Vec<SocketAddr> {
    let mut out = Vec::new();
    if let Ok(host) = std::env::var("HOSTNAME") {
        if let Ok(iter) = (host.as_str(), port).to_socket_addrs() {
            out.extend(iter);
        }
    }
    out
}

/// Splits a `host:port` listen string into its host and port. Both the plain
/// `host:port` and the bracketed `[v6]:port` forms are accepted.
fn split_listen(listen: &str) -> Result<(String, u16)> {
    let (host, port) = listen
        .rsplit_once(':')
        .ok_or_else(|| anyhow!("listen address {listen} has no port"))?;
    let port: u16 = port
        .parse()
        .with_context(|| format!("listen address {listen} has an invalid port"))?;
    Ok((host.trim_matches(['[', ']']).to_string(), port))
}

/// Resolves the primary listen address (an IP literal or a hostname) to
/// concrete socket addresses.
fn resolve_listen(listen: &str) -> Result<Vec<SocketAddr>> {
    let (host, port) = split_listen(listen)?;
    if let Ok(ip) = host.parse::<IpAddr>() {
        return Ok(vec![SocketAddr::new(ip, port)]);
    }
    let addrs: Vec<SocketAddr> = (host.as_str(), port)
        .to_socket_addrs()
        .with_context(|| format!("cannot resolve listen host {host}"))?
        .collect();
    if addrs.is_empty() {
        return Err(anyhow!("listen host {host} resolved to no addresses"));
    }
    Ok(addrs)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn free_port() -> u16 {
        std::net::TcpListener::bind("127.0.0.1:0")
            .unwrap()
            .local_addr()
            .unwrap()
            .port()
    }

    fn bind_v4_with_reuse(addr: SocketAddr) -> std::io::Result<TcpListener> {
        let socket = TcpSocket::new_v4().unwrap();
        socket.set_reuseaddr(true)?;
        socket.bind(addr)?;
        socket.listen(8)
    }

    #[tokio::test]
    async fn second_bind_on_loopback_fails_while_guard_held() {
        let port = free_port();
        let listen = format!("0.0.0.0:{port}");
        let listeners = bind_listen(&listen).expect("bind the loopback-guarded listener");

        // A second process -- with SO_REUSEADDR set but never SO_REUSEPORT --
        // must not be able to take the loopback address while the guard is held.
        let held = SocketAddr::from((Ipv4Addr::LOCALHOST, port));
        let res = bind_v4_with_reuse(held);
        assert!(
            res.is_err(),
            "second bind on the guarded loopback address must fail"
        );

        drop(listeners);

        // Once the guard is released, the same address binds fine.
        bind_v4_with_reuse(held).expect("loopback address is free after the guard drops");
    }

    #[tokio::test]
    async fn guard_also_holds_ipv6_loopback_when_available() {
        if !ipv6_available() {
            return;
        }
        let port = free_port();
        let listen = format!("[::]:{port}");
        let listeners = bind_listen(&listen).expect("bind the loopback-guarded listener");

        let held = SocketAddr::from((Ipv6Addr::LOCALHOST, port));
        let socket = TcpSocket::new_v6().unwrap();
        socket.set_reuseaddr(true).unwrap();
        assert!(
            socket.bind(held).is_err(),
            "second bind on the guarded IPv6 loopback must fail"
        );
        drop(listeners);
    }

    #[test]
    fn split_listen_handles_plain_and_bracketed_forms() {
        assert_eq!(
            split_listen("0.0.0.0:8002").unwrap(),
            ("0.0.0.0".into(), 8002)
        );
        assert_eq!(split_listen("[::1]:8002").unwrap(), ("::1".into(), 8002));
        assert!(split_listen("noport").is_err());
    }
}
