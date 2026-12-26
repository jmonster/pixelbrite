//! What both ends agree on.

use std::time::Duration;

use anyhow::{Result, ensure};
use futures_util::StreamExt;
use iroh::{
    Endpoint, EndpointAddr, RelayMode, RelayUrl, SecretKey, TransportAddr,
    endpoint::{
        Builder, Connection, IdleTimeout, NetReportConfig, PortmapperConfig, QuicTransportConfig, RecvStream,
        SendStream, presets,
    },
};
use serde::{Deserialize, Serialize};
use tokio::net::TcpStream;

/// Carries TCP connections, one to a stream, for devices the host has admitted.
pub const FORWARD: &[u8] = b"pixelbrite/link/1";
/// Admits a device. Anyone may open it, and it does nothing without a valid invitation or the pass.
pub const JOIN: &[u8] = b"pixelbrite/link/join/1";

/// The host closed the connection because it hasn't admitted the device.
pub const NOT_ADMITTED: u32 = 1;
/// The direct path is gone and relays may not take over, or the device was away for too long.
pub const DIAL_AGAIN: u32 = 2;

/// Opens every stream, because a peer hears of a stream only once something is sent on it.
pub const OPEN: u8 = 0;

/// A silent peer is given up after this long.
const IDLE: Duration = Duration::from_secs(12);
const KEEP_ALIVE: Duration = Duration::from_secs(4);
const BUFFER: usize = 64 << 10;
pub const MESSAGE_LIMIT: usize = 16 << 10;
pub const STREAM_LIMIT: usize = 128;
/// How much may wait to be read on all of a connection's streams. One stream holds up to 1.25 MB, so
/// this leaves room for many that a program has stopped reading, such as paused downloads.
pub const FORWARD_WINDOW: u32 = 64 << 20;

/// Picks the port of a new link, below those that Linux, macOS and Windows hand out by themselves.
pub fn port_of(id: [u8; 32]) -> u16 {
    20_000 + u16::from_be_bytes([id[0], id[1]]) % 12_000
}

/// What a device sends to be admitted.
#[derive(Serialize, Deserialize)]
pub struct Join {
    pub secret: [u8; 32],
    pub name: String,
}

pub fn device_name(name: &str) -> String {
    name.chars()
        .filter(|c| {
            !c.is_control() && !matches!(c, '\u{200b}'..='\u{200f}' | '\u{2028}'..='\u{202e}' | '\u{2060}'..='\u{206f}')
        })
        .take(64)
        .collect()
}

/// The host's answer, once its program has admitted the device.
#[derive(Serialize, Deserialize)]
pub struct Welcome {
    pub text: String,
}

/// A snapshot of the host's advertised addresses and relay policy.
#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct HostInfo {
    pub host: EndpointAddr,
    pub relay_traffic: bool,
}

impl HostInfo {
    pub fn validate(&self) -> Result<()> {
        ensure!(self.host.addrs.iter().all(|addr| addr.is_ip() || addr.is_relay()), "unsupported address");
        validate_relays(self.host.relay_urls())
    }
}

pub fn validate_relays<'a>(relays: impl Iterator<Item = &'a RelayUrl>) -> Result<()> {
    for (i, url) in relays.enumerate() {
        ensure!(i < 16, "too many relays");
        let local = matches!(url.host_str(), Some("127.0.0.1" | "[::1]"));
        ensure!(
            (url.scheme() == "https" || (local && url.scheme() == "http"))
                && url.host().is_some()
                && url.username().is_empty()
                && url.password().is_none()
                && url.query().is_none()
                && url.fragment().is_none(),
            "use an HTTPS relay without credentials, query or fragment"
        );
    }
    Ok(())
}

pub fn endpoint(secret_key: SecretKey, relays: impl IntoIterator<Item = RelayUrl>) -> Result<Builder> {
    let transport = QuicTransportConfig::builder()
        .max_idle_timeout(Some(IdleTimeout::try_from(IDLE)?))
        .default_path_max_idle_timeout(IDLE)
        .default_path_keep_alive_interval(KEEP_ALIVE)
        .max_concurrent_bidi_streams((STREAM_LIMIT as u32).into())
        .max_concurrent_uni_streams(4u32.into())
        // Only an authenticated forwarding connection needs a large receive window.
        .receive_window((64u32 << 10).into())
        .datagram_receive_buffer_size(None)
        .build();
    let mut report = NetReportConfig::default();
    report.captive_portal_check = false;
    Ok(Endpoint::builder(presets::Minimal)
        .secret_key(secret_key)
        .transport_config(transport)
        .portmapper_config(PortmapperConfig::Disabled)
        .net_report_config(report)
        // An empty map keeps the transport available if a pass adds the first relay.
        .relay_mode(RelayMode::custom(relays)))
}

/// Passes bytes between a TCP connection and a stream until both directions have ended.
pub async fn forward(tcp: TcpStream, send: SendStream, recv: RecvStream) {
    // The programs at each end decide when a packet is worth sending.
    let _ = tcp.set_nodelay(true);
    let mut carried = Carried { tcp, send, recv, is_whole: false };
    let Carried { tcp, send, recv, .. } = &mut carried;
    let copied = tokio::io::copy_bidirectional_with_sizes(tcp, &mut tokio::io::join(recv, send), BUFFER, BUFFER).await;
    carried.is_whole = copied.is_ok();
}

/// A TCP connection and its stream. Closing them would tell each end that everything had arrived, so
/// they end with an error if they are dropped before that.
struct Carried {
    tcp: TcpStream,
    send: SendStream,
    recv: RecvStream,
    is_whole: bool,
}

impl Drop for Carried {
    fn drop(&mut self) {
        if !self.is_whole {
            let _ = self.send.reset(0u32.into());
            let _ = self.recv.stop(0u32.into());
            let _ = self.tcp.set_zero_linger();
        }
    }
}

fn is_direct(connection: &Connection) -> bool {
    connection.paths().iter().any(|path| path.is_selected() && !path.is_relay())
}

/// Waits until the connection has a direct path. False if it ended before.
pub async fn reached(connection: &Connection) -> bool {
    let mut changes = connection.path_events();
    while !is_direct(connection) {
        if changes.next().await.is_none() {
            return false;
        }
    }
    true
}

/// Waits until a connection that had a direct path has none, or ends.
pub async fn lost(connection: &Connection) {
    let mut changes = connection.path_events();
    while is_direct(connection) {
        if changes.next().await.is_none() {
            return;
        }
    }
}

/// Calls `tell` with the selected path, `direct` or `relay`, and its address, now and on each
/// change. Returns when the connection ends.
pub async fn follow_path(connection: &Connection, tell: impl Fn(&'static str, String)) {
    let mut changes = connection.paths_stream();
    let mut told = None;
    while let Some(paths) = changes.next().await {
        let selected = paths.iter().find(|path| path.is_selected()).map(|path| match path.remote_addr() {
            TransportAddr::Relay(relay) => ("relay", relay.to_string()),
            TransportAddr::Ip(address) => ("direct", address.to_string()),
            other => ("direct", other.to_string()),
        });
        if let Some((path, address)) = selected.clone().filter(|_| selected != told) {
            tell(path, address);
            told = selected;
        }
    }
}

/// Writes a secret key as hex, where Iroh would write a list of numbers.
pub mod hex_key {
    use data_encoding::HEXLOWER;
    use iroh::SecretKey;
    use serde::{Deserialize, Deserializer, Serializer, de::Error};

    pub fn serialize<S: Serializer>(key: &SecretKey, serializer: S) -> Result<S::Ok, S::Error> {
        serializer.serialize_str(&HEXLOWER.encode(&key.to_bytes()))
    }

    pub fn deserialize<'de, D: Deserializer<'de>>(deserializer: D) -> Result<SecretKey, D::Error> {
        String::deserialize(deserializer)?.parse().map_err(D::Error::custom)
    }
}
