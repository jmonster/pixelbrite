use std::{
    io::ErrorKind,
    net::Ipv4Addr,
    sync::{Arc, Mutex},
    time::{Duration, Instant, SystemTime},
};

use anyhow::{Context, Result, bail, ensure};
use iroh::{
    Endpoint, EndpointAddr, SecretKey,
    endpoint::{Connection, ConnectionError},
};
use serde::{Deserialize, Serialize};
use tokio::{
    net::{TcpListener, TcpStream},
    sync::Notify,
    task::{JoinHandle, JoinSet},
    time::{sleep, timeout},
};

use tokio_util::sync::CancellationToken;

use crate::{
    Events,
    invitation::Invitation,
    wire::{self, DIAL_AGAIN, FORWARD, HostInfo, JOIN, Join, NOT_ADMITTED, OPEN, Welcome, lost, reached},
};

const DIAL_LIMIT: Duration = Duration::from_secs(15);
/// After a long suspension, start a fresh connection even if the old one still appears open.
const AWAY_LIMIT: Duration = Duration::from_secs(10);

/// A device's side of its admission, to keep somewhere safe: whoever has the key is the device.
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Link {
    #[serde(with = "wire::hex_key")]
    pub secret_key: SecretKey,
    pub host: EndpointAddr,
    pub relay_traffic: bool,
    /// The loopback port on the device. It never changes, so programs can save its address.
    pub port: u16,
    #[doc(hidden)]
    #[serde(skip)]
    pub relay_only_for_testing: bool,
}

/// What a device gets for its invitation.
#[derive(Serialize)]
pub struct Joined {
    pub link: Link,
    /// What the host's program says to the device, such as a code to sign in with.
    pub welcome: String,
}

impl std::fmt::Debug for Joined {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Joined").field("link", &self.link).finish_non_exhaustive()
    }
}

#[derive(Clone, Debug, Serialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum DeviceEvent {
    /// The host's addresses or relays changed. Keep the new link in place of the old one.
    Link { link: Box<Link> },
    /// How the traffic travels now: `direct` or `relay`.
    Path { path: &'static str, address: String },
    /// The connection to the host ended. The next use dials it again.
    Left,
    /// The host doesn't admit this device, or doesn't any longer.
    NotAdmitted,
    /// Another program took the port while this one was suspended, and gets what is sent there. The
    /// device takes the port back once it is free.
    PortUnavailable,
}

/// Present a trusted invitation and wait for the host to approve this device.
pub async fn join(invitation: &str, name: &str) -> Result<Joined> {
    let Invitation { info: HostInfo { host, relay_traffic }, secret, .. } = Invitation::from_text(invitation)?;
    let secret_key = SecretKey::generate();
    let endpoint = wire::endpoint(secret_key.clone(), host.relay_urls().cloned())?.bind().await?;
    let asked = timeout(DIAL_LIMIT, async {
        let connection = endpoint.connect(host.clone(), JOIN).await?;
        if !relay_traffic {
            ensure!(reached(&connection).await, "no direct path");
        }
        let (mut send, recv) = connection.open_bi().await?;
        send.write_all(&serde_json::to_vec(&Join { secret, name: wire::device_name(name) })?).await?;
        send.finish()?;
        anyhow::Ok((connection, recv))
    });
    let joined = async {
        let (connection, mut recv) = asked.await.context("the computer can't be reached")??;
        let answer = tokio::select! {
            answer = recv.read_to_end(wire::MESSAGE_LIMIT) => answer,
            _ = lost(&connection), if !relay_traffic => bail!("no direct path"),
        };
        if let Some(ConnectionError::ApplicationClosed(close)) = connection.close_reason() {
            if close.error_code == NOT_ADMITTED.into() {
                bail!("the host refused the request or the invitation has expired");
            }
            bail!("the host closed the connection");
        }
        serde_json::from_slice(&answer?).context("the computer didn't answer")
    }
    .await;
    // This key is about to be used again, and a relay knows only the last to come with it.
    let _ = timeout(Duration::from_secs(1), endpoint.close()).await;
    let Welcome { text: welcome } = joined?;
    let port = wire::port_of(SecretKey::generate().to_bytes());
    Ok(Joined { link: Link { secret_key, host, relay_traffic, port, relay_only_for_testing: false }, welcome })
}

/// Listens on the link's loopback port and carries what connects there to the host.
pub struct Device {
    dialer: Arc<Dialer>,
    resumed: Arc<Notify>,
    paused: Mutex<Option<SystemTime>>,
    listening: JoinHandle<()>,
}

struct Dialer {
    endpoint: Endpoint,
    link: tokio::sync::Mutex<Link>,
    stopped: CancellationToken,
    current: tokio::sync::Mutex<Option<Connection>>,
    failed: Mutex<Option<Instant>>,
    events: Events<DeviceEvent>,
}

impl Drop for Device {
    fn drop(&mut self) {
        self.dialer.stopped.cancel();
        self.listening.abort();
    }
}

impl Device {
    pub async fn start(link: Link, events: impl Into<Events<DeviceEvent>>) -> Result<Self> {
        ensure!(link.port != 0, "a nonzero device port is required");
        wire::validate_relays(link.host.relay_urls())?;
        let listener = listen(link.port).await.with_context(|| format!("port {} is in use", link.port))?;
        let mut endpoint = wire::endpoint(link.secret_key.clone(), link.host.relay_urls().cloned())?;
        if link.relay_only_for_testing {
            endpoint = endpoint.clear_ip_transports();
        }
        let endpoint = endpoint.bind().await?;
        let port = link.port;
        let dialer = Arc::new(Dialer {
            endpoint,
            link: tokio::sync::Mutex::new(link),
            stopped: CancellationToken::new(),
            current: Default::default(),
            failed: Default::default(),
            events: events.into(),
        });
        // Dialed before the first use, which then waits for less.
        dialer.spawn({
            let dialer = dialer.clone();
            async move {
                let _ = dialer.connection().await;
            }
        });
        let resumed = Arc::new(Notify::new());
        let listening = tokio::spawn(accept(listener, port, dialer.clone(), resumed.clone()));
        Ok(Self { dialer, resumed, paused: Default::default(), listening })
    }

    /// The system is about to suspend this program.
    pub fn pause(&self) {
        *self.paused.lock().unwrap() = Some(SystemTime::now());
    }

    /// The program runs again. The system may have closed its sockets, and its network may be another.
    pub fn resume(&self) {
        // The wall clock, because the monotonic one stands still while a device sleeps.
        let away = self.paused.lock().unwrap().take().and_then(|paused| paused.elapsed().ok());
        self.resumed.notify_one();
        let dialer = self.dialer.clone();
        self.dialer.spawn(async move {
            if away.is_some_and(|away| away > AWAY_LIMIT)
                && let Some(connection) = dialer.current.lock().await.take()
            {
                connection.close(DIAL_AGAIN.into(), b"was away");
            }
            dialer.endpoint.network_change().await;
            let _ = dialer.connection().await;
        });
    }

    /// Learns the host's addresses and relays from its pass, in case they changed while this device
    /// couldn't reach it. The pass of another host changes nothing, so every device may get each.
    pub fn update(&self, pass: &str) -> Result<()> {
        let Invitation { info, by_pass, .. } = Invitation::from_text(pass)?;
        ensure!(by_pass, "expected a pass");
        let dialer = self.dialer.clone();
        self.dialer.spawn(async move {
            // The host itself tells a connected device, and sooner.
            let current = dialer.current.lock().await;
            if current.as_ref().is_none_or(|open| open.close_reason().is_some()) {
                dialer.keep(info).await;
            }
        });
        Ok(())
    }

    pub async fn close(mut self) {
        self.dialer.stopped.cancel();
        self.listening.abort();
        let _ = (&mut self.listening).await;
        let _ = timeout(Duration::from_secs(1), self.dialer.endpoint.close()).await;
    }
}

async fn listen(port: u16) -> std::io::Result<TcpListener> {
    TcpListener::bind((Ipv4Addr::LOCALHOST, port)).await
}

async fn accept(mut listener: TcpListener, port: u16, dialer: Arc<Dialer>, resumed: Arc<Notify>) {
    let mut streams = JoinSet::new();
    loop {
        tokio::select! {
            _ = dialer.events.failed() => return,
            _ = streams.join_next(), if !streams.is_empty() => continue,
            accepted = listener.accept(), if streams.len() < wire::STREAM_LIMIT => {
                if let Ok((tcp, _)) = accepted {
                    streams.spawn(carry(tcp, dialer.clone()));
                    continue;
                }
                sleep(Duration::from_millis(100)).await;
            }
            // iOS takes the port from a suspended app, whose socket still looks open.
            _ = resumed.notified() => {}
        }
        // The old listener goes first: both have the same port.
        drop(listener);
        let mut is_taken = false;
        listener = loop {
            match listen(port).await {
                Ok(listener) => break listener,
                Err(error) if error.kind() == ErrorKind::AddrInUse && !is_taken => {
                    is_taken = true;
                    dialer.events.send(DeviceEvent::PortUnavailable);
                }
                Err(_) => {}
            }
            sleep(Duration::from_millis(if is_taken { 1000 } else { 100 })).await;
        };
    }
}

async fn carry(tcp: TcpStream, dialer: Arc<Dialer>) {
    // A connection that ended just now is replaced once.
    for _ in 0..2 {
        let Ok(connection) = dialer.connection().await else { return };
        if let Ok((mut send, recv)) = connection.open_bi().await
            && send.write_all(&[OPEN]).await.is_ok()
        {
            return wire::forward(tcp, send, recv).await;
        }
    }
}

impl Dialer {
    fn spawn(&self, task: impl Future<Output = ()> + Send + 'static) {
        let stopped = self.stopped.clone();
        tokio::spawn(async move {
            stopped.run_until_cancelled(task).await;
        });
    }

    /// The connection to the host, dialed if there is none.
    async fn connection(self: &Arc<Self>) -> Result<Connection> {
        let asked = Instant::now();
        let mut current = self.current.lock().await;
        if let Some(open) = current.as_ref().filter(|open| open.close_reason().is_none()) {
            return Ok(open.clone());
        }
        // Everyone who waited for a dial shares its outcome.
        if self.failed.lock().unwrap().is_some_and(|failed| failed > asked) {
            bail!("the host can't be reached");
        }
        let (host, relay_traffic) = {
            let link = self.link.lock().await;
            (link.host.clone(), link.relay_traffic)
        };
        let dialed = timeout(DIAL_LIMIT, async {
            let connection = self.endpoint.connect(host, FORWARD).await?;
            if !relay_traffic && !reached(&connection).await {
                bail!("no direct path");
            }
            Ok(connection)
        });
        match dialed.await {
            Ok(Ok(connection)) => {
                connection.set_receive_window(wire::FORWARD_WINDOW.into());
                self.spawn(self.clone().follow(connection.clone(), relay_traffic));
                *current = Some(connection.clone());
                Ok(connection)
            }
            failed => {
                *self.failed.lock().unwrap() = Some(Instant::now());
                failed.context("the host doesn't answer")?
            }
        }
    }

    async fn follow(self: Arc<Self>, connection: Connection, relay_traffic: bool) {
        let paths = wire::follow_path(&connection, |path, address| {
            self.events.send(DeviceEvent::Path { path, address });
        });
        let addresses = async {
            while let Ok(mut recv) = connection.accept_uni().await {
                if let Ok(bytes) = recv.read_to_end(wire::MESSAGE_LIMIT).await
                    && let Ok(info) = serde_json::from_slice::<HostInfo>(&bytes)
                    && info.validate().is_ok()
                    && self.current.lock().await.as_ref().is_some_and(|c| c.stable_id() == connection.stable_id())
                {
                    self.keep(info).await;
                }
            }
        };
        tokio::select! {
            biased;
            _ = connection.closed() => {}
            _ = lost(&connection), if !relay_traffic => connection.close(DIAL_AGAIN.into(), b"no direct path"),
            _ = paths => {}
            _ = addresses => {}
        }
        let refused = matches!(connection.closed().await, ConnectionError::ApplicationClosed(close) if close.error_code == NOT_ADMITTED.into());
        self.events.send(if refused { DeviceEvent::NotAdmitted } else { DeviceEvent::Left });
    }

    async fn keep(&self, HostInfo { host, relay_traffic }: HostInfo) {
        let mut link = self.link.lock().await;
        if host.id != link.host.id || (host == link.host && relay_traffic == link.relay_traffic) {
            return;
        }
        for relay in host.relay_urls().filter(|url| !link.host.relay_urls().any(|old| old == *url)) {
            let config = Arc::new(iroh::RelayConfig::from(relay.clone()));
            self.endpoint.insert_relay(relay.clone(), config).await;
        }
        for old in link.host.relay_urls().filter(|old| !host.relay_urls().any(|url| url == *old)) {
            self.endpoint.remove_relay(old).await;
        }
        link.host = host;
        link.relay_traffic = relay_traffic;
        self.events.send(DeviceEvent::Link { link: Box::new(link.clone()) });
    }
}
