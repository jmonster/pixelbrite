use std::{
    collections::{HashMap, HashSet},
    net::{Ipv4Addr, Ipv6Addr},
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};

use anyhow::{Context, Result, ensure};
use iroh::{
    Endpoint, EndpointId, RelayUrl, SecretKey, TransportAddr, Watcher,
    endpoint::{Connection, IncomingAddr, WeakConnectionHandle},
};
use serde::{Deserialize, Serialize};
use subtle::ConstantTimeEq;
use tokio::{
    net::TcpStream,
    sync::{Semaphore, oneshot, watch},
    task::{JoinHandle, JoinSet},
    time::{sleep, timeout},
};

use crate::{
    Events,
    invitation::Invitation,
    wire::{self, DIAL_AGAIN, FORWARD, HostInfo, JOIN, Join, NOT_ADMITTED, OPEN, Welcome, lost, reached},
};

const JOIN_LIMIT: Duration = Duration::from_secs(20);
/// A host that starts or changes networks learns its addresses one after the other.
const SETTLED: Duration = Duration::from_secs(3);
const MAX_CONNECTIONS: usize = 64;
const MAX_JOINS: usize = 16;

#[derive(Clone, Debug, Deserialize)]
pub struct HostConfig {
    /// The host's identity, 32 random bytes in hex. Two running hosts must never share one.
    #[serde(with = "wire::hex_key")]
    pub secret_key: SecretKey,
    /// The loopback port that admitted devices reach.
    pub port: u16,
    /// The relays by which devices find the host. Without any, only devices that already know one
    /// of its addresses can reach it.
    #[serde(default)]
    pub relays: Vec<RelayUrl>,
    /// If false, wait for a direct path before joining or forwarding and close on observed path loss.
    #[serde(default = "yes")]
    pub relay_traffic: bool,
    /// The devices admitted so far.
    #[serde(default)]
    pub devices: Vec<EndpointId>,
}

fn yes() -> bool {
    true
}

#[derive(Clone, Serialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum HostEvent {
    Ready {
        id: EndpointId,
    },
    Invited {
        invitation: String,
    },
    /// The invitation that holds the pass. It comes again when the host's address changes.
    Pass {
        invitation: String,
    },
    /// A request awaiting approval. Do not save this ID until [HostEvent::Admitted].
    Joined {
        device: EndpointId,
        name: String,
        /// Whether it came by the pass, so that nobody has invited it just now.
        by_pass: bool,
    },
    /// The host accepted a welcome. Keep this ID for the next start until revoked.
    Admitted {
        device: EndpointId,
    },
    /// How a device's traffic travels now: `direct` or `relay`.
    Path {
        device: EndpointId,
        path: &'static str,
        address: String,
    },
    /// A device's last connection ended, or it no longer waits for an answer.
    Left {
        device: EndpointId,
    },
}

impl std::fmt::Debug for HostEvent {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Invited { .. } => f.write_str("Invited(..)"),
            Self::Pass { .. } => f.write_str("Pass(..)"),
            _ => std::fmt::Display::fmt(&serde_json::to_value(self).map_err(|_| std::fmt::Error)?, f),
        }
    }
}

pub struct Host {
    endpoint: Endpoint,
    state: Arc<State>,
    accepting: JoinHandle<()>,
    telling: JoinHandle<()>,
}

impl Drop for Host {
    fn drop(&mut self) {
        self.accepting.abort();
        self.telling.abort();
    }
}

struct State {
    port: u16,
    relay_traffic: bool,
    relays: Vec<RelayUrl>,
    access: Mutex<Access>,
    joins: Semaphore,
    streams: Arc<Semaphore>,
    events: Events<HostEvent>,
}

// A pass check and insertion into the waiting list must be atomic with rotation,
// just as the forwarding check and connection registration must be with revocation.
#[derive(Default)]
struct Access {
    devices: HashSet<EndpointId>,
    invitations: HashMap<[u8; 32], Instant>,
    pass: watch::Sender<Option<SecretKey>>,
    joining: HashMap<EndpointId, Pending>,
    connections: Vec<(EndpointId, WeakConnectionHandle)>,
}

struct Pending {
    by_pass: bool,
    connection: WeakConnectionHandle,
    welcome: oneshot::Sender<Vec<u8>>,
}

impl Host {
    pub async fn start(config: HostConfig, events: impl Into<Events<HostEvent>>) -> Result<Self> {
        ensure!(config.port != 0, "a nonzero host port is required");
        wire::validate_relays(config.relays.iter())?;
        let endpoint = || wire::endpoint(config.secret_key.clone(), config.relays.clone());
        // Prefer the same UDP port so saved addresses survive a restart.
        let mut tries = 0;
        let endpoint = loop {
            let same = endpoint()?
                .bind_addr((Ipv4Addr::UNSPECIFIED, config.port))?
                .bind_addr((Ipv6Addr::UNSPECIFIED, config.port))?;
            match same.bind().await {
                Ok(endpoint) => break endpoint,
                // A host that has just stopped may still have it.
                Err(_) if tries < 15 => tries += 1,
                Err(_) => break endpoint()?.bind().await?,
            }
            sleep(Duration::from_millis(200)).await;
        };
        let state = Arc::new(State {
            port: config.port,
            relay_traffic: config.relay_traffic,
            relays: config.relays.clone(),
            access: Mutex::new(Access { devices: config.devices.into_iter().collect(), ..Default::default() }),
            joins: Semaphore::new(MAX_JOINS),
            streams: Arc::new(Semaphore::new(512)),
            events: events.into(),
        });
        endpoint.set_alpns(vec![FORWARD.to_vec(), JOIN.to_vec()]);
        let accepting = tokio::spawn(accept(state.clone(), endpoint.clone()));
        state.tell(HostEvent::Ready { id: endpoint.id() });
        let telling = tokio::spawn(tell_pass(state.clone(), endpoint.clone()));
        Ok(Self { endpoint, state, accepting, telling })
    }

    /// Makes an invitation that admits one device, within `lifetime`.
    pub async fn invite(&self, lifetime: Duration) -> Result<()> {
        let endpoint = &self.endpoint;
        // An invitation without a relay's address wouldn't lead here from another network.
        if !self.state.relays.is_empty() && endpoint.addr().relay_urls().next().is_none() {
            let _ = timeout(Duration::from_secs(5), endpoint.online()).await;
        }
        let secret = SecretKey::generate().to_bytes();
        let invitation =
            Invitation { info: self.state.info(endpoint), secret, by_pass: false }.to_text(endpoint.secret_key())?;
        let now = Instant::now();
        let end = now.checked_add(lifetime).context("invitation lifetime too long")?;
        let mut access = self.state.access.lock().unwrap();
        access.invitations.retain(|_, end| *end > now);
        access.invitations.insert(secret, end);
        self.state.tell(HostEvent::Invited { invitation });
        Ok(())
    }

    /// Replace the shared pass and withdraw pending requests made with the previous one.
    /// Devices already admitted stay admitted until revoked.
    pub fn set_pass(&self, secret: SecretKey) {
        let mut access = self.state.access.lock().unwrap();
        if access.is_pass(&secret.to_bytes()) {
            return;
        }
        access.pass.send_replace(Some(secret));
        access.joining.retain(|device, pending| {
            if pending.by_pass {
                self.state.tell(HostEvent::Left { device: *device });
            }
            !pending.by_pass
        });
    }

    /// Admits a waiting device and sends it the welcome. Returns false if it has
    /// left, was refused, or the JSON answer exceeds 16 KiB.
    pub fn welcome(&self, device: EndpointId, text: String) -> bool {
        let mut access = self.state.access.lock().unwrap();
        let Some(pending) = access.joining.remove(&device) else { return false };
        if text.len() <= wire::MESSAGE_LIMIT
            && let Ok(answer) = serde_json::to_vec(&Welcome { text })
            && answer.len() <= wire::MESSAGE_LIMIT
            && let Some(connection) = pending.connection.upgrade()
            && connection.close_reason().is_none()
            && pending.welcome.send(answer).is_ok()
        {
            access.devices.insert(device);
            access.track(&connection);
            self.state.tell(HostEvent::Admitted { device });
            return true;
        }
        self.state.tell(HostEvent::Left { device });
        false
    }

    /// Removes a device and ends its connections. Rotate any pass it knows first.
    pub fn revoke(&self, device: EndpointId) {
        let mut access = self.state.access.lock().unwrap();
        access.devices.remove(&device);
        if access.joining.remove(&device).is_some() {
            self.state.tell(HostEvent::Left { device });
        }
        for (id, connection) in &access.connections {
            if *id == device
                && let Some(connection) = connection.upgrade()
            {
                connection.close(NOT_ADMITTED.into(), b"not admitted");
            }
        }
    }

    pub async fn close(mut self) {
        self.telling.abort();
        self.accepting.abort();
        let _ = (&mut self.accepting).await;
        let _ = timeout(Duration::from_secs(2), self.endpoint.close()).await;
    }
}

impl State {
    fn tell(&self, event: HostEvent) {
        self.events.send(event);
    }

    fn info(&self, endpoint: &Endpoint) -> HostInfo {
        let mut host = endpoint.addr();
        // The host waits on one relay at a time, and may move to another while a device is away.
        host.addrs.extend(self.relays.iter().cloned().map(TransportAddr::Relay));
        HostInfo { host, relay_traffic: self.relay_traffic }
    }
}

impl Access {
    fn is_pass(&self, secret: &[u8; 32]) -> bool {
        self.pass.borrow().as_ref().is_some_and(|pass| pass.to_bytes().ct_eq(secret).into())
    }

    fn track(&mut self, connection: &Connection) {
        self.connections.retain(|(_, open)| open.upgrade().is_some_and(|open| open.close_reason().is_none()));
        self.connections.push((connection.remote_id(), connection.weak_handle()));
    }
}

async fn accept(state: Arc<State>, endpoint: Endpoint) {
    let mut connections = JoinSet::new();
    loop {
        tokio::select! {
            _ = state.events.failed() => return,
            _ = connections.join_next(), if !connections.is_empty() => {}
            next = endpoint.accept() => {
                let Some(incoming) = next else { return };
                if connections.len() >= MAX_CONNECTIONS {
                    incoming.refuse();
                    continue;
                }
                if !incoming.remote_addr_validated() && matches!(incoming.remote_addr(), IncomingAddr::Ip(_)) {
                    let _ = incoming.retry();
                    continue;
                }
                let state = state.clone();
                let endpoint = endpoint.clone();
                connections.spawn(async move {
                    let Ok(accepting) = incoming.accept() else { return };
                    let Ok(Ok(connection)) = timeout(JOIN_LIMIT, accepting).await else { return };
                    match connection.alpn() {
                        JOIN => admit(&state, &connection).await,
                        FORWARD => forward(&state, &endpoint, &connection).await,
                        _ => connection.close(NOT_ADMITTED.into(), b"unknown protocol"),
                    }
                });
            }
        }
    }
}

async fn forward(state: &State, endpoint: &Endpoint, connection: &Connection) {
    let device = connection.remote_id();
    {
        let mut access = state.access.lock().unwrap();
        if !access.devices.contains(&device) {
            connection.close(NOT_ADMITTED.into(), b"not admitted");
            return;
        }
        access.track(connection);
    }
    if !state.relay_traffic && !matches!(timeout(JOIN_LIMIT, reached(connection)).await, Ok(true)) {
        connection.close(DIAL_AGAIN.into(), b"no direct path");
        return;
    }
    connection.set_receive_window(wire::FORWARD_WINDOW.into());
    tokio::select! {
        biased;
        _ = connection.closed() => {}
        _ = lost(connection), if !state.relay_traffic => connection.close(DIAL_AGAIN.into(), b"no direct path"),
        _ = serve(connection, state) => {}
        _ = tell_addresses(connection, state, endpoint) => {}
        _ = tell_paths(connection, state) => {}
    }
    let mut access = state.access.lock().unwrap();
    access.connections.retain(|(_, c)| {
        c.upgrade().is_some_and(|c| c.stable_id() != connection.stable_id() && c.close_reason().is_none())
    });
    if !access.connections.iter().any(|(id, c)| *id == device && c.upgrade().is_some_and(|c| c.alpn() != JOIN)) {
        state.tell(HostEvent::Left { device });
    }
}

async fn serve(connection: &Connection, state: &State) {
    let mut streams = JoinSet::new();
    let port = state.port;
    loop {
        tokio::select! {
            _ = streams.join_next(), if !streams.is_empty() => {}
            next = connection.accept_bi() => {
                let Ok((send, mut recv)) = next else { return };
                let Ok(permit) = state.streams.clone().try_acquire_owned() else { continue };
                let connection = connection.clone();
                streams.spawn(async move {
                    let _permit = permit;
                    let mut first = [0];
                    if matches!(timeout(JOIN_LIMIT, recv.read_exact(&mut first)).await, Ok(Ok(_)))
                        && first == [OPEN]
                        && connection.close_reason().is_none()
                        && let Ok(tcp) = TcpStream::connect((Ipv4Addr::LOCALHOST, port)).await
                    {
                        wire::forward(tcp, send, recv).await;
                    }
                });
            }
        }
    }
}

/// Tells the invitation that holds the pass whenever either changes.
async fn tell_pass(state: Arc<State>, endpoint: Endpoint) {
    let (mut pass, mut addresses) = (state.access.lock().unwrap().pass.subscribe(), endpoint.watch_addr());
    let mut told = None;
    loop {
        while let Ok(Ok(_)) = timeout(SETTLED, addresses.updated()).await {}
        let secret = pass.borrow_and_update().as_ref().map(SecretKey::to_bytes);
        if let Some(secret) = secret
            && let Ok(invitation) =
                (Invitation { info: state.info(&endpoint), secret, by_pass: true }).to_text(endpoint.secret_key())
            && told.as_ref() != Some(&invitation)
        {
            told = Some(invitation.clone());
            state.tell(HostEvent::Pass { invitation });
        }
        tokio::select! {
            _ = pass.changed() => {}
            changed = addresses.updated() => if changed.is_err() { return },
        }
    }
}

/// Tells the device where the host is, now and whenever that changes. Returns when it is gone.
async fn tell_addresses(connection: &Connection, state: &State, endpoint: &Endpoint) {
    let mut addresses = endpoint.watch_addr();
    let mut told = None;
    loop {
        let info = state.info(endpoint);
        if told.as_ref() != Some(&info)
            && info.host.addrs.iter().any(|address| matches!(address, TransportAddr::Ip(_) | TransportAddr::Relay(_)))
        {
            let Ok(mut send) = connection.open_uni().await else { return };
            let bytes = serde_json::to_vec(&info).expect("addresses are plain JSON");
            if send.write_all(&bytes).await.is_err() || send.finish().is_err() {
                return;
            }
            told = Some(info);
        }
        tokio::select! {
            changed = addresses.updated() => if changed.is_err() { return },
            _ = connection.closed() => return,
        }
    }
}

/// Reports each change of the device's path. Returns when the connection ends.
async fn tell_paths(connection: &Connection, state: &State) {
    let device = connection.remote_id();
    wire::follow_path(connection, |path, address| state.tell(HostEvent::Path { device, path, address })).await;
}

async fn admit(state: &State, connection: &Connection) {
    let Ok(_permit) = state.joins.try_acquire() else {
        connection.close(DIAL_AGAIN.into(), b"busy");
        return;
    };
    let device = connection.remote_id();
    let asked = timeout(JOIN_LIMIT, async {
        if !state.relay_traffic {
            ensure!(reached(connection).await, "no direct path");
        }
        let (send, mut recv) = connection.accept_bi().await?;
        let join: Join = serde_json::from_slice(&recv.read_to_end(1024).await?)?;
        anyhow::Ok((send, join))
    });
    let Ok(Ok((mut send, Join { secret, name }))) = asked.await else {
        connection.close(NOT_ADMITTED.into(), b"invalid request");
        return;
    };
    let (welcome, welcomed) = oneshot::channel();
    {
        let mut access = state.access.lock().unwrap();
        if access.joining.contains_key(&device) || access.devices.contains(&device) {
            connection.close(NOT_ADMITTED.into(), b"already registered");
            return;
        }
        let by_pass = !access.invitations.remove(&secret).is_some_and(|end| end > Instant::now());
        if by_pass && !access.is_pass(&secret) {
            connection.close(NOT_ADMITTED.into(), b"this invitation was used or has expired");
            return;
        }
        access.joining.insert(device, Pending { by_pass, connection: connection.weak_handle(), welcome });
        state.tell(HostEvent::Joined { device, name: wire::device_name(&name), by_pass });
    }
    let wait = async {
        let Ok(answer) = welcomed.await else {
            connection.close(NOT_ADMITTED.into(), b"the computer refused this device");
            return;
        };
        if send.write_all(&answer).await.is_ok() && send.finish().is_ok() {
            let _ = timeout(JOIN_LIMIT, connection.closed()).await;
        }
    };
    tokio::select! {
        biased;
        _ = connection.closed() => {}
        _ = lost(connection), if !state.relay_traffic => connection.close(DIAL_AGAIN.into(), b"no direct path"),
        _ = wait => {}
    }
    let mut access = state.access.lock().unwrap();
    if access
        .joining
        .get(&device)
        .is_some_and(|pending| pending.connection.upgrade().is_some_and(|c| c.stable_id() == connection.stable_id()))
    {
        access.joining.remove(&device);
        state.tell(HostEvent::Left { device });
    }
}
