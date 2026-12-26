//! Reach a port on your computer from your own devices, over Iroh.
//!
//! The computer runs a [`Host`] beside a program that listens on a loopback port. A device runs a
//! [`Device`], which listens on a loopback port of its own. Each TCP connection to the device's port
//! becomes one QUIC stream to the computer's, and its bytes pass through as they are.
//!
//! Iroh authenticates both endpoints and encrypts the streams, including on relay paths. Local
//! applications can use the device port, so the server must authenticate its own users. To request
//! admission, present a one-time [invitation](Host::invite) or a shared [pass](Host::set_pass).
//! Persist a device only after [HostEvent::Admitted].
//!
//! Nothing here is stored. The application keeps the host's key and its devices, and each device's
//! [`Link`].

mod device;
mod events;
mod ffi;
mod host;
mod invitation;
mod wire;

pub use device::{Device, DeviceEvent, Joined, Link, join};
pub use events::Events;
pub use host::{Host, HostConfig, HostEvent};
pub use iroh::{EndpointAddr, EndpointId, RelayUrl, SecretKey};
