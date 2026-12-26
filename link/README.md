# Pixel Brite Link

Link forwards a TCP port to paired devices over [Iroh](https://github.com/n0-computer/iroh).
Each device gets a stable `localhost` address for the remote service.

[Clanker](https://github.com/jmonster/clanker) uses Link to connect its iPhone app to its Mac app.
The app uses the same URL on Wi-Fi and cellular. Its WebSocket and HTTP
connections each get a separate stream on one encrypted QUIC connection.
[Dumbpipe](https://github.com/n0-computer/dumbpipe) opens a new QUIC
connection for each TCP connection.

The host approves each device by public key. Revoking a key closes that
device’s connections immediately. Any app on a paired device can use the
local port, so the service still needs to authenticate users.

[Rust](src/lib.rs) · [CLI](src/main.rs) · [C and Swift](include/pixelbrite_link.h) · [License](LICENSE)
