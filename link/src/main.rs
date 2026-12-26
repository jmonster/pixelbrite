//! `pixelbrite-link host` serves a port of this computer for the program that started it, which sends
//! JSON lines and reads events. It ends when standard input closes.
//!
//! `pixelbrite-link join [name]` reads an invitation, gets this computer admitted as a device, and
//! prints its link and the host's welcome.
//! `pixelbrite-link device` reads a link and carries its port to the host.

use std::time::Duration;

use anyhow::{Context, Result, bail};
use futures_util::TryStreamExt;
use pixelbrite_link::{Device, EndpointId, Events, Host, HostConfig, Link, join};
use serde::{Deserialize, Serialize};
use tokio::io::{AsyncWriteExt, Stdin};
use tokio_util::codec::{FramedRead, LinesCodec};

type Input = FramedRead<Stdin, LinesCodec>;

#[derive(Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
enum HostCommand {
    Invite { seconds: u64 },
    Pass { secret: String },
    Welcome { device: EndpointId, text: String },
    Revoke { device: EndpointId },
}

#[derive(Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
enum DeviceCommand {
    Pause,
    Resume,
    Update { pass: String },
}

#[tokio::main]
async fn main() -> Result<()> {
    let mut args = std::env::args().skip(1);
    let mut lines = FramedRead::new(tokio::io::stdin(), LinesCodec::new_with_max_length(1 << 20));
    match args.next().as_deref() {
        Some("host") => host(first(&mut lines).await?, lines).await,
        Some("join") => {
            let name = args.next().unwrap_or_else(|| "A computer".into());
            // Not an argument, which every program on this computer can read.
            let invitation = lines.try_next().await?.context("nothing on standard input")?;
            print(&join(&invitation, &name).await?).await
        }
        Some("device") => device(first(&mut lines).await?, lines).await,
        _ => bail!("usage: pixelbrite-link host | join [name] | device"),
    }
}

async fn host(config: HostConfig, mut lines: Input) -> Result<()> {
    let (events, mut heard) = Events::channel(256);
    let host = Host::start(config, events).await?;
    loop {
        tokio::select! {
            event = heard.recv() => print(&event.context("event reader fell behind")?).await?,
            line = lines.try_next() => match line?.as_deref().map(parse).transpose()? {
                Some(HostCommand::Invite { seconds }) => host.invite(Duration::from_secs(seconds)).await?,
                Some(HostCommand::Pass { secret }) => host.set_pass(secret.parse()?),
                Some(HostCommand::Welcome { device, text }) => { host.welcome(device, text); }
                Some(HostCommand::Revoke { device }) => host.revoke(device),
                None => break,
            },
        }
    }
    host.close().await;
    Ok(())
}

async fn device(link: Link, mut lines: Input) -> Result<()> {
    let (events, mut heard) = Events::channel(256);
    let device = Device::start(link, events).await?;
    print(&serde_json::json!({"type": "ready"})).await?;
    loop {
        tokio::select! {
            event = heard.recv() => print(&event.context("event reader fell behind")?).await?,
            line = lines.try_next() => match line?.as_deref().map(parse).transpose()? {
                Some(DeviceCommand::Pause) => device.pause(),
                Some(DeviceCommand::Resume) => device.resume(),
                // It may be another host's, of a version this one can't read.
                Some(DeviceCommand::Update { pass }) => {
                    if let Err(reason) = device.update(&pass) {
                        eprintln!("this pass changes nothing: {reason:#}");
                    }
                }
                None => break,
            },
        }
    }
    device.close().await;
    Ok(())
}

fn parse<T: for<'a> Deserialize<'a>>(line: &str) -> Result<T> {
    // Serde errors can quote private fields from the command.
    serde_json::from_str(line).map_err(|e| anyhow::anyhow!("invalid input at column {}", e.column()))
}

async fn first<T: for<'a> Deserialize<'a>>(lines: &mut Input) -> Result<T> {
    let line = lines.try_next().await?.context("nothing on standard input")?;
    parse(&line).context("the first line on standard input")
}

async fn print(value: &impl Serialize) -> Result<()> {
    let mut line = serde_json::to_vec(value)?;
    line.push(b'\n');
    let mut stdout = tokio::io::stdout();
    stdout.write_all(&line).await?;
    Ok(stdout.flush().await?)
}
