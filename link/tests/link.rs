//! A host and its devices over a relay of their own.

use std::{net::SocketAddr, time::Duration};

use anyhow::{Context, Result, ensure};
use iroh_relay::server::{RelayConfig, Server, ServerConfig};
use pixelbrite_link::{Device, DeviceEvent, EndpointId, Host, HostConfig, HostEvent, Link, RelayUrl, SecretKey, join};
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    net::{TcpListener, TcpStream},
    sync::mpsc::{UnboundedReceiver, unbounded_channel},
    time::timeout,
};

/// Longer than a host takes to give up a device that went silent.
const SOON: Duration = Duration::from_secs(15);

/// Answers each connection with what it sends.
async fn echo() -> Result<u16> {
    let listener = TcpListener::bind("127.0.0.1:0").await?;
    let port = listener.local_addr()?.port();
    tokio::spawn(async move {
        while let Ok((mut tcp, _)) = listener.accept().await {
            tokio::spawn(async move {
                let (mut read, mut write) = tcp.split();
                tokio::io::copy(&mut read, &mut write).await
            });
        }
    });
    Ok(port)
}

async fn relay() -> Result<(Server, RelayUrl)> {
    let mut config = ServerConfig::default();
    config.relay = Some(RelayConfig::new("127.0.0.1:0".parse::<SocketAddr>()?));
    let relay = Server::spawn(config).await?;
    let url = format!("http://{}/", relay.http_addr().context("relay address")?).parse()?;
    Ok((relay, url))
}

struct Home {
    _relay: Server,
    host: Host,
    events: UnboundedReceiver<HostEvent>,
}

impl Home {
    async fn new(relay_traffic: bool) -> Result<Self> {
        let (relay, url) = relay().await?;
        let (tell, mut events) = unbounded_channel();
        let config = HostConfig {
            secret_key: SecretKey::generate(),
            port: echo().await?,
            relays: vec![url],
            relay_traffic,
            devices: vec![],
        };
        let host = Host::start(config, tell).await?;
        heard(&mut events, |event| matches!(event, HostEvent::Ready { .. }).then_some(())).await?;
        Ok(Self { _relay: relay, host, events })
    }

    async fn invite(&mut self, lifetime: Duration) -> Result<String> {
        self.host.invite(lifetime).await?;
        heard(&mut self.events, invited).await
    }

    /// Joins as a device would, and welcomes it as the host's program would.
    async fn join(&mut self, invitation: &str) -> Result<Link> {
        let (joined, _) = tokio::try_join!(join(invitation, "Phone"), welcome(&self.host, &mut self.events))?;
        assert_eq!(joined.welcome, "come in");
        Ok(joined.link)
    }
}

async fn welcome(host: &Host, events: &mut UnboundedReceiver<HostEvent>) -> Result<EndpointId> {
    let (device, name) = heard(events, joined).await?;
    assert_eq!(name, "Phone");
    ensure!(host.welcome(device, "come in".into()), "the request expired");
    heard(events, |event| matches!(event, HostEvent::Admitted { device: id } if id == device).then_some(())).await?;
    Ok(device)
}

fn invited(event: HostEvent) -> Option<String> {
    if let HostEvent::Invited { invitation } = event { Some(invitation) } else { None }
}

fn joined(event: HostEvent) -> Option<(EndpointId, String)> {
    if let HostEvent::Joined { device, name, .. } = event { Some((device, name)) } else { None }
}

async fn heard<E, T>(events: &mut UnboundedReceiver<E>, wanted: impl Fn(E) -> Option<T>) -> Result<T> {
    timeout(SOON, async {
        while let Some(event) = events.recv().await {
            if let Some(value) = wanted(event) {
                return Ok(value);
            }
        }
        anyhow::bail!("the events ended")
    })
    .await
    .context("nothing heard")?
}

async fn talks(port: u16) -> Result<TcpStream> {
    let mut tcp = TcpStream::connect(("127.0.0.1", port)).await?;
    says(&mut tcp).await?;
    Ok(tcp)
}

async fn says(tcp: &mut TcpStream) -> Result<()> {
    let sent: Vec<u8> = (0..200_000u32).map(|n| n as u8).collect();
    let mut back = vec![0; sent.len()];
    let (mut read, mut write) = tcp.split();
    timeout(SOON, async { tokio::try_join!(write.write_all(&sent), read.read_exact(&mut back)) }).await??;
    ensure!(back == sent, "the bytes changed on the way");
    Ok(())
}

async fn start(link: Link) -> Result<(Device, UnboundedReceiver<DeviceEvent>)> {
    let (tell, events) = unbounded_channel();
    Ok((Device::start(link, tell).await?, events))
}

fn path(event: DeviceEvent) -> Option<&'static str> {
    if let DeviceEvent::Path { path, .. } = event { Some(path) } else { None }
}

#[tokio::test(flavor = "multi_thread")]
async fn an_invitation_admits_one_device_until_it_is_revoked() -> Result<()> {
    let mut home = Home::new(true).await?;
    let invitation = home.invite(SOON).await?;
    let link = home.join(&invitation).await?;
    ensure!(join(&invitation, "Another").await.is_err(), "the invitation admitted a second device");
    let expired = home.invite(Duration::ZERO).await?;
    ensure!(join(&expired, "Late").await.is_err(), "an invitation outlived its time");

    let (device, mut events) = start(link.clone()).await?;
    let mut open = talks(link.port).await?;
    heard(&mut events, |event| (path(event) == Some("direct")).then_some(())).await?;
    says(&mut open).await?;
    device.pause();
    device.resume();
    says(&mut open).await?;
    talks(link.port).await?;

    home.host.revoke(link.secret_key.public());
    ensure!(
        timeout(SOON, open.read(&mut [0])).await?.is_err(),
        "a revoked device's connection stayed open or looks complete"
    );
    heard(&mut events, |event| matches!(event, DeviceEvent::NotAdmitted).then_some(())).await?;
    ensure!(talks(link.port).await.is_err(), "a revoked device got in");
    device.close().await;

    // Someone who only knows where the host is.
    let stranger = Link { secret_key: SecretKey::generate(), port: link.port + 1, ..link };
    let (device, _events) = start(stranger.clone()).await?;
    ensure!(talks(stranger.port).await.is_err(), "a stranger got in");
    device.close().await;
    home.host.close().await;
    Ok(())
}

#[tokio::test(flavor = "multi_thread")]
async fn the_pass_admits_devices_until_another_takes_its_place() -> Result<()> {
    let mut home = Home::new(true).await?;
    let pass = |event| if let HostEvent::Pass { invitation } = event { Some(invitation) } else { None };
    home.host.set_pass(SecretKey::generate());
    let invitation = heard(&mut home.events, pass).await?;
    let first = home.join(&invitation).await?;
    let second = home.join(&invitation).await?;
    for link in [&first, &second] {
        let (device, _events) = start(link.clone()).await?;
        talks(link.port).await?;
        device.close().await;
    }

    let (refused, _) = tokio::join!(join(&invitation, "Phone"), async {
        let (device, _) = heard(&mut home.events, joined).await?;
        home.host.revoke(device);
        anyhow::Ok(())
    });
    ensure!(refused.is_err(), "a device got in that the program turned away");

    // A device that waits for the user, and gives up.
    let waiting = tokio::spawn({
        let invitation = invitation.clone();
        async move { join(&invitation, "Phone").await.is_ok() }
    });
    let asked = |event| if let HostEvent::Joined { device, by_pass: true, .. } = event { Some(device) } else { None };
    let device = heard(&mut home.events, asked).await?;
    waiting.abort();
    let left = |event| if let HostEvent::Left { device } = event { Some(device) } else { None };
    assert_eq!(heard(&mut home.events, left).await?, device);

    let (withdrawn, rotated) = tokio::join!(join(&invitation, "Waiting"), async {
        let id = heard(&mut home.events, asked).await?;
        home.host.set_pass(SecretKey::generate());
        ensure!(!home.host.welcome(id, "too late".into()), "a stale approval was accepted");
        anyhow::Ok(())
    });
    rotated?;
    ensure!(withdrawn.is_err(), "a request survived replacement of the pass");
    ensure!(join(&invitation, "Phone").await.is_err(), "the pass before still admits devices");
    let invitation = heard(&mut home.events, pass).await?;
    home.join(&invitation).await?;
    home.host.close().await;
    Ok(())
}

#[tokio::test(flavor = "multi_thread")]
async fn dropping_a_device_stops_forwarding() -> Result<()> {
    let mut home = Home::new(true).await?;
    let invitation = home.invite(SOON).await?;
    let link = home.join(&invitation).await?;
    let (device, mut events) = start(link.clone()).await?;
    let mut tcp = talks(link.port).await?;
    drop(device);
    timeout(SOON, async { while events.recv().await.is_some() {} }).await?;
    ensure!(TcpStream::connect(("127.0.0.1", link.port)).await.is_err(), "listener survived device");
    ensure!(timeout(SOON, tcp.read(&mut [0])).await?.is_err(), "stream survived device, or looks complete");
    home.host.close().await;
    Ok(())
}

#[tokio::test(flavor = "multi_thread")]
async fn a_relay_carries_traffic_if_the_host_allows_it() -> Result<()> {
    let mut home = Home::new(true).await?;
    let invitation = home.invite(SOON).await?;
    let link = Link { relay_only_for_testing: true, ..home.join(&invitation).await? };
    let (device, mut events) = start(link.clone()).await?;
    talks(link.port).await?;
    assert_eq!(heard(&mut events, path).await?, "relay");
    device.close().await;
    home.host.close().await;
    Ok(())
}

#[tokio::test(flavor = "multi_thread")]
async fn otherwise_a_relay_only_introduces() -> Result<()> {
    let mut home = Home::new(false).await?;
    let invitation = home.invite(SOON).await?;
    let link = Link { relay_only_for_testing: true, ..home.join(&invitation).await? };
    let (device, _events) = start(link.clone()).await?;
    let answer = timeout(Duration::from_secs(3), talks(link.port)).await;
    ensure!(!matches!(answer, Ok(Ok(_))), "the relay carried traffic");
    device.close().await;

    let invitation = home.invite(SOON).await?;
    let link = home.join(&invitation).await?;
    let (device, mut events) = start(link.clone()).await?;
    talks(link.port).await?;
    assert_eq!(heard(&mut events, path).await?, "direct");
    device.close().await;
    home.host.close().await;
    Ok(())
}

#[tokio::test(flavor = "multi_thread")]
async fn a_device_finds_a_restarted_host_without_a_relay() -> Result<()> {
    let (tell, mut events) = unbounded_channel();
    let mut config = HostConfig {
        secret_key: SecretKey::generate(),
        port: echo().await?,
        relays: vec![],
        relay_traffic: true,
        devices: vec![],
    };
    let host = Host::start(config.clone(), tell).await?;
    host.invite(SOON).await?;
    let invitation = heard(&mut events, invited).await?;
    let (joined, _) = tokio::try_join!(join(&invitation, "Phone"), welcome(&host, &mut events))?;
    let link = joined.link;
    config.devices.push(link.secret_key.public());
    let (device, mut heard_there) = start(link.clone()).await?;
    talks(link.port).await?;

    host.close().await;
    heard(&mut heard_there, |event| matches!(event, DeviceEvent::Left).then_some(())).await?;
    let host = Host::start(config, unbounded_channel().0).await?;
    talks(link.port).await?;
    device.close().await;
    host.close().await;
    Ok(())
}

#[tokio::test(flavor = "multi_thread")]
async fn the_pass_leads_a_device_to_the_hosts_new_relay() -> Result<()> {
    let ((_old, old), (_new, new)) = (relay().await?, relay().await?);
    let pass = |event| if let HostEvent::Pass { invitation } = event { Some(invitation) } else { None };
    let secret = SecretKey::generate();
    let mut config = HostConfig {
        secret_key: SecretKey::generate(),
        port: echo().await?,
        relays: vec![old],
        relay_traffic: true,
        devices: vec![],
    };
    let (tell, mut events) = unbounded_channel();
    let host = Host::start(config.clone(), tell).await?;
    host.set_pass(secret.clone());
    let invitation = heard(&mut events, pass).await?;
    let (joined, _) = tokio::try_join!(join(&invitation, "Phone"), welcome(&host, &mut events))?;
    let link = Link { relay_only_for_testing: true, ..joined.link };
    config.devices.push(link.secret_key.public());
    host.close().await;

    config.relays = vec![new];
    let (tell, mut events) = unbounded_channel();
    let host = Host::start(config, tell).await?;
    host.set_pass(secret);
    let invitation = heard(&mut events, pass).await?;
    let (device, mut heard_there) = start(link.clone()).await?;
    ensure!(talks(link.port).await.is_err(), "the old relay still leads to the host");
    device.update(&invitation)?;
    heard(&mut heard_there, |event| matches!(event, DeviceEvent::Link { .. }).then_some(())).await?;
    talks(link.port).await?;
    device.close().await;
    host.close().await;
    Ok(())
}

#[tokio::test(flavor = "multi_thread")]
async fn a_running_device_can_learn_its_first_relay() -> Result<()> {
    let mut home = Home::new(true).await?;
    home.host.set_pass(SecretKey::generate());
    let pass = heard(&mut home.events, |event| match event {
        HostEvent::Pass { invitation } => Some(invitation),
        _ => None,
    })
    .await?;
    let mut link = home.join(&pass).await?;
    link.host.addrs.clear();
    link.relay_only_for_testing = true;
    let port = link.port;
    let (send, mut events) = pixelbrite_link::Events::channel(8);
    let device = Device::start(link, send).await?;
    device.update(&pass)?;
    timeout(SOON, async {
        while let Some(event) = events.recv().await {
            if matches!(event, DeviceEvent::Link { .. }) {
                return anyhow::Ok(());
            }
        }
        anyhow::bail!("events ended before the relay was added")
    })
    .await??;
    talks(port).await?;
    device.close().await;
    home.host.close().await;
    Ok(())
}
