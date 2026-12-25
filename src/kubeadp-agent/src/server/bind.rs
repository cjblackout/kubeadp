// Copyright Contributors to the kubeadp project

//! Loopback-guarded HTTP listener binding.
//!
//! The agent pod's jobs share the pod network namespace, so a process of a job
//! could bind the agent's loopback address on the same port and intercept
//! every local call, including the API token sent in request headers. To close
//! that gap the agent's HTTP listener ensures that a second process cannot bind
//! the loopback addresses of its port.

use anyhow::{anyhow, Context, Result};
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr, ToSocketAddrs};
use tokio::net::{TcpListener, TcpSocket};

/// Binds the agent's HTTP listener so that no other process on the shared pod
/// network can take over the loopback address and intercept local traffic
/// (which includes the API token in request headers).
///
/// All sockets are bound with `SO_REUSEADDR` and never with `SO_REUSEPORT`.
/// On ordinary Linux a wildcard listener alone blocks a second bind of
/// `127.0.0.1` on the same port, whereas on gVisor it does not and an explicit
/// `127.0.0.1` listener must be bound before the wildcard.
///
/// When the primary address is `127.0.0.1`, only that address is bound.
/// Otherwise the following strategies are tried in order:
///   (a) IPv4/IPv6 loopback addresses, then the primary address(es);
///   (b) IPv6 loopback (when available) and the primary address(es), else the
///       primary address(es) alone, followed by trial binds of the loopback
///       addresses that must fail;
///   (c) IPv4/IPv6 loopback addresses and the pod's own addresses from
///       `HOSTNAME`.
///
/// If the requested port is `0`, the port assigned by the first socket is
/// reused for every remaining socket in the same attempt.
pub fn bind_listen(listen: &str) -> Result<Vec<TcpListener>> {
    let primary = resolve_listen(listen)?;
    let port = primary
        .first()
        .map(|a| a.port())
        .ok_or_else(|| anyhow!("listen address {listen} has no port"))?;

    if primary.len() == 1 && primary[0].ip() == IpAddr::V4(Ipv4Addr::LOCALHOST) {
        return bind_all_same_port(&primary)
            .with_context(|| format!("failed to bind loopback listener on {listen}"));
    }

    // (a) Loopbacks first, then primary (works on gVisor and stops a second
    // bind of 127.0.0.1).
    let mut attempt_a = loopback_addresses(port);
    append_unique(&mut attempt_a, &primary);
    let err_a = match bind_all_same_port(&attempt_a) {
        Ok(listeners) => return Ok(listeners),
        Err(err) => err,
    };

    // (b) On ordinary Linux a wildcard socket blocks the loopback address of
    // its own family, and next to it that address cannot be bound at all. Hold
    // the IPv6 loopback in addition where that is possible (0.0.0.0), else the
    // primary alone ([::] covers both families), and prove by trial binds that
    // no other process can take a loopback address.
    let mut with_v6 = Vec::new();
    if ipv6_available() {
        with_v6.push(SocketAddr::from((Ipv6Addr::LOCALHOST, port)));
    }
    append_unique(&mut with_v6, &primary);
    let err_b = match bind_guarded(&with_v6) {
        Ok(listeners) => return Ok(listeners),
        Err(first) => match bind_guarded(&primary) {
            Ok(listeners) => return Ok(listeners),
            Err(second) => anyhow!("{first:#}; primary alone: {second:#}"),
        },
    };

    // (c) Fallback to loopbacks plus the pod's own addresses from HOSTNAME.
    let pod = pod_addresses(port);
    let err_c = if pod.is_empty() {
        anyhow!("HOSTNAME is unset or resolved to no pod addresses")
    } else {
        let mut attempt_c = loopback_addresses(port);
        append_unique(&mut attempt_c, &pod);
        match bind_all_same_port(&attempt_c) {
            Ok(listeners) => return Ok(listeners),
            Err(err) => err,
        }
    };

    Err(anyhow!(
        "failed to bind loopback-guarded listener on {listen}: (a) loopbacks+primary failed: {err_a:#}; (b) primary with trial binds of the loopbacks failed: {err_b:#}; (c) loopbacks+pod addresses failed: {err_c:#}"
    ))
}

/// Binds `addrs` and proves by trial binds that every loopback address of the
/// port is then refused to another process.
fn bind_guarded(addrs: &[SocketAddr]) -> Result<Vec<TcpListener>> {
    let listeners = bind_all_same_port(addrs)?;
    let port = listeners
        .first()
        .ok_or_else(|| anyhow!("no address to bind"))?
        .local_addr()
        .context("read bound local address")?
        .port();
    for probe in loopback_addresses(port) {
        if bind_one(probe).is_ok() {
            return Err(anyhow!(
                "trial bind on {probe} succeeded while holding the listener; the kernel does not block a loopback takeover"
            ));
        }
    }
    Ok(listeners)
}

/// Binds one address with `SO_REUSEADDR` (`SO_REUSEPORT` stays off) and returns
/// the listening socket.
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

/// Binds every address in `addrs`. When the first address has port `0`, the
/// port chosen by the kernel is reused for all subsequent addresses so every
/// returned listener shares the same port.
fn bind_all_same_port(addrs: &[SocketAddr]) -> Result<Vec<TcpListener>> {
    let mut listeners = Vec::with_capacity(addrs.len());
    let mut chosen_port: Option<u16> = None;
    for &addr in addrs {
        let effective = if addr.port() == 0 {
            if let Some(p) = chosen_port {
                SocketAddr::new(addr.ip(), p)
            } else {
                addr
            }
        } else {
            addr
        };
        let listener = bind_one(effective)?;
        if chosen_port.is_none() {
            chosen_port = Some(
                listener
                    .local_addr()
                    .context("read bound local address")?
                    .port(),
            );
        }
        listeners.push(listener);
    }
    Ok(listeners)
}

/// Runs server listener tasks in a `JoinSet` with `try_join` semantics: as soon
/// as any task returns an error (or panics), all remaining tasks are aborted
/// and that error is returned.
pub async fn run_join_set<F>(tasks: Vec<F>) -> Result<()>
where
    F: std::future::Future<Output = Result<()>> + Send + 'static,
{
    let mut set = tokio::task::JoinSet::new();
    for task in tasks {
        set.spawn(task);
    }
    while let Some(res) = set.join_next().await {
        match res {
            Ok(Ok(())) => {}
            Ok(Err(err)) => {
                set.abort_all();
                return Err(err);
            }
            Err(join_err) => {
                set.abort_all();
                return Err(anyhow!("server task panicked: {join_err}"));
            }
        }
    }
    Ok(())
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
/// replace the wildcard in strategy (c) so the agent stays reachable from the
/// cluster network while the loopback addresses are guarded.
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

        let held = SocketAddr::from((Ipv4Addr::LOCALHOST, port));
        let res = bind_v4_with_reuse(held);
        assert!(
            res.is_err(),
            "second bind on the guarded loopback address must fail"
        );

        drop(listeners);
        bind_v4_with_reuse(held).expect("loopback address is free after the guard drops");
    }

    #[tokio::test]
    async fn primary_loopback_binds_only_127_0_0_1() {
        let port = free_port();
        let listen = format!("127.0.0.1:{port}");
        let listeners = bind_listen(&listen).expect("bind 127.0.0.1");
        assert_eq!(listeners.len(), 1, "only 127.0.0.1 should be bound");
        assert_eq!(
            listeners[0].local_addr().unwrap(),
            SocketAddr::from((Ipv4Addr::LOCALHOST, port))
        );
    }

    #[tokio::test]
    async fn port_zero_gives_same_port_on_all_listeners() {
        let listeners = bind_listen("0.0.0.0:0").expect("bind port 0");
        assert!(!listeners.is_empty());
        let first_port = listeners[0].local_addr().unwrap().port();
        assert_ne!(first_port, 0);
        for l in &listeners {
            assert_eq!(l.local_addr().unwrap().port(), first_port);
        }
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
            socket.bind(held).and_then(|()| socket.listen(8)).is_err(),
            "second bind on the guarded IPv6 loopback must fail"
        );
        assert!(
            bind_v4_with_reuse(SocketAddr::from((Ipv4Addr::LOCALHOST, port))).is_err(),
            "second bind on the guarded IPv4 loopback must fail"
        );
        drop(listeners);
    }

    #[tokio::test]
    async fn run_join_set_returns_error_when_second_task_fails() {
        let t1 = async {
            tokio::time::sleep(std::time::Duration::from_secs(60)).await;
            Ok(())
        };
        let t2 = async { Err(anyhow!("second listener failed")) };
        let res = run_join_set(vec![
            Box::pin(t1) as std::pin::Pin<Box<dyn std::future::Future<Output = Result<()>> + Send>>,
            Box::pin(t2),
        ])
        .await;
        assert!(res.is_err());
        assert!(res
            .unwrap_err()
            .to_string()
            .contains("second listener failed"));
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
