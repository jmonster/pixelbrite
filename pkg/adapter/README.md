# Pixel Brite adapter spec

An adapter adds a source to a Pixel Brite server, such as a streaming service.
The server runs it as a separate program and asks it over HTTP for search
results, lists, lyrics, what to play next, and audio, and to make a change a
member asked for on the service, such as a like or a playlist edit. The
adapter only answers: it never calls the server. The apps show its setup
steps. An adapter can also be an emulator that plays another console's games:
that is a package of a different kind, which [Emulators](#emulators) describes
in full.

Adapters don't know about Pixel Brite's features. Music, Karaoke and the rest
use whatever adapters provide. Make one adapter per source and name it after
the source.

You can write an adapter in any language. In Go, use this module: implement
`adapter.Adapter` and the interface for each capability you serve, then call
`adapter.Main`.

```go
package main

import "pixelbrite.site/adapter"

func main() {
	adapter.Main(func(dir string) adapter.Adapter { return newMyAdapter(dir) })
}
```

`pixelbrite-adapter check PATH` tests an adapter against this spec without a
server. Install it from this folder with `go install ./cmd/pixelbrite-adapter`.
Each run is a new member in a new data folder, set up, reset and forgotten.
Against a real account, pass `-data DIR`: the adapter keeps its data there
between runs, the member stays set up and is neither reset nor forgotten, so
every run is the same member in the same browser.
A Pixel Brite server has the same check as `pixelbrite adapter check PATH`, and
`pixelbrite adapter spec` prints the version of this spec it implements.

## The adapter folder

An adapter is a folder, named after its ID, that holds `adapter.json` and a
program for each platform:

```json
{
  "id": "tones",
  "name": "Tones",
  "version": "1.0.0",
  "capabilities": {"status": "1", "search": "1", "live": "1"},
  "live": {"pace": "reader", "streams": 0, "seek": true},
  "programs": {"darwin-arm64": "tones", "linux-amd64": "linux-amd64/tones", "windows-amd64": "tones.exe"}
}
```

| Field | Meaning |
|---|---|
| `id` | Lowercase letters, digits and hyphens. The server's API uses it to name the adapter. `library` is taken by the server's own music. |
| `name` | Shown in the apps. |
| `version` | Numbers between dots, such as `1.4.2` or `2026.12.12`. The server shows it and installs an update only when its version is newer: compared part by part, as numbers. |
| `capabilities` | Each capability you serve and the versions of it you speak: `"1"` or `"1-3"`. `status` is required. |
| `live` | Required if you serve `live`. See [Live audio](#live-audio). |
| `programs` | The program's path in the folder, with `/` separators, for each platform you support: `darwin-arm64`, `darwin-amd64`, `linux-amd64`, `linux-arm64`, `windows-amd64`, `windows-arm64` (`GOOS-GOARCH`). On Windows, name the `.exe`. |
| `requires` | Optional. Programs the server provides to you, from the list below. |
| `updates` | Optional. The `https://` address of your index, for a server that ships with you: it updates you from there as it does an adapter installed from that address. |

The server provides these programs to adapters that list them in `requires`:

| Name | Program |
|---|---|
| `chrome` | Google Chrome, at the one version the server pins. The server installs one copy, shared by every adapter that requires it, when the owner presses the install step it adds to your status. |

The program's path reaches you in the environment variable `PIXELBRITE_` and
the name in capitals, hyphens as underscores: `PIXELBRITE_CHROME`. It is unset
until the program is installed. The server adds an owner step for it at the
start of your status and reports you not ready until it is there, then
restarts you with the variable set. A server that does not provide a name you
require does not start you and shows the owner that you need a newer server.

The server reads `adapter.json` without running anything. If there's no
program for the server's platform, the adapter shows as unavailable there.

## Packages

A server owner installs an adapter by giving the server a URL. The URL returns
a package, or an index listing one package per platform so the server
downloads only its own:

```json
{"version": "1.0.0",
 "packages": {"darwin-arm64": "https://example.com/tones-1.0.0-darwin-arm64.tar.gz",
              "linux-amd64": "tones-1.0.0-linux-amd64.tar.zst"}}
```

Relative URLs in an index resolve against the index URL. Downloads use HTTPS.

The server checks each adapter that is on for a newer version once a day and
when the owner asks, at the address it was installed from (or its `updates`),
and switches to it once nothing plays on the running one. An index's
`version`, the version of the packages it lists, lets the server skip the
download when it has that version; without it, the server downloads the
package to learn its version.

A package is a tar or zip archive, optionally compressed with gzip, zstd, xz or
bzip2. The server tells the format from the contents, not the file name or
content type. Put `adapter.json` at the top of the archive or inside a single
top-level folder. One package can hold programs for several platforms. The
server won't unpack entries or links that point outside the package, or device
files. There are no checksums; TLS covers integrity.

## Starting and stopping

The server runs the program for its platform like this:

```
PROGRAM -listen SOCKET -data DIR -capabilities status=1,search=1,live=1
```

- `SOCKET` is a Unix socket path. Listen on it and serve the HTTP requests
  below. The requests don't depend on the socket, so they work over any byte
  stream.
- `DIR` is your data folder. It's kept across restarts and updates, and the
  program starts in it. Keep everything you store there, and leave the rest of
  the computer alone.
- `-capabilities` is the version the server picked for each capability: the
  newest one you both speak. A capability with no version in common is left
  out.
- The environment is not the server's. It holds what the system gives any
  program (`PATH`, the home and temporary folders, the user's name, the
  language and the time zone), the proxy and certificate settings, the
  variables of the programs you require, and every variable whose name starts
  with `PIXELBRITE_ADAPTER_`, which is how a server's owner hands you a
  setting.

Then print one line to stdout and flush it (stdout is usually buffered when
it isn't a terminal):

- `ready` once you accept connections on `SOCKET`.
- `incompatible REASON` if you can't serve a capability at the version given.
  Then exit.

The server waits 30 seconds for that line and ignores stdout after it. Stderr
goes to the server's log.

The server keeps your stdin open. When it closes, stop everything you started
and exit, so you never outlive the server. To stop you (turned off, updated,
removed, or the server shutting down), the server closes stdin, waits 5
seconds, then kills you. On macOS and Linux you run as the leader of your own
process group, and the server kills the whole group once you've exited or been
killed, so leftover helpers go too. If you use a launcher script, `exec` the
program so it gets stdin.

You may download helper programs into your data folder and start child
processes. If you exit, the server restarts you, waiting from 1 second up to 1
minute between attempts while you keep failing. It doesn't restart an adapter
that answered `incompatible`. An adapter that stops answering `/status` (see
below) is stopped and restarted the same way.

## Versions

Each capability has its own version. All are currently 1. A change that
existing adapters or servers couldn't handle adds a new version of that
capability, and both sides keep speaking the older versions they still
support.

These changes don't add a version, so be ready for them:

- New fields in a JSON object. Ignore fields you don't know.
- New setup step kinds and item kinds.
- New capabilities.

## Members

The server makes requests for the profiles signed in to it. A request for a
member has a `Member` header: a random handle for that profile and this
adapter, 32 lowercase hex characters, safe to use as a folder name. It's never
a user ID, email or token, and it doesn't change. A request without the header
is for the server itself. Shared profiles (guest mode, the public demo) never
get a handle. When a profile is deleted, the server sends `DELETE /member` with
its handle, and you delete everything you keep for it.

If you have member steps, keep each member's state separate by handle, and
serve several members at once when each has their own account. Don't
authenticate requests; the server decides who can make them.

In Go, `adapter.Members` does this: it refuses a request without a valid
handle, loads each member's account from `members/HANDLE` in your data folder
the first time a request names them, deletes that folder on `DELETE /member`,
and gives `Status` its change notice. `adapters/tones` uses it.

## HTTP requests

Requests and responses are JSON unless noted. Errors use a 4xx or 5xx status
and `{"message": "..."}`. 404 means the item doesn't exist, or for lyrics, that
there are none. The apps show setup and playback error messages; the rest go
to the server's log.

### `status` capability

#### `GET /status`

```json
{"revision": 7, "status": {"name": "Tones", "ready": false, "setup": [Step]}}
```

- `revision` goes up with every change to any member's status.
- `name` is the display name.
- `stream_group`, when present, is an opaque value shared by accounts
  that draw on the same stream limit. Use a random value for the
  lifetime of this adapter process. Only the server uses it.
- `ready` means you can serve this member now. Without a member, it means you
  can serve members who finished their steps.
- `unavailable`, if present, is one sentence saying why you can't run on this
  computer. The apps show it instead of setup steps; leave `setup` out.
- `setup` lists, in order, what it takes to become ready. Leave it out if
  there's nothing to set up. The server's own view (no `Member` header) lists
  every step, owner and member alike. That's how the server learns who does
  each step, and it refuses steps it hasn't seen there.

With `?after=R`, wait until `revision` is greater than `R` and answer then, or
answer after 25 seconds. The server keeps one of these open without a member,
and when the revision rises it asks again for the members it's showing. If
that request goes unanswered for 35 seconds, the server treats the adapter as
stopped. A request without `after` must answer within 3 seconds, or the apps
show the adapter as not answering.

A `Step`:

| Field | Type | Meaning |
|---|---|---|
| `id` | string | Used in `POST /setup/{id}`. |
| `kind` | string | `web_sign_in`, `secret` or `action`. |
| `audience` | string | `owner`: done once for the server, by an owner. `member`: each member does it for their own account. |
| `title` | string | What the step asks for. |
| `button` | string | The button label. |
| `detail` | string, optional | More explanation. For `secret`, the text of the link to `url`. |
| `url` | string, optional | For `web_sign_in`, the sign-in page (HTTPS). For `secret`, where to get the value. |
| `done` | bool | The step is done for this member (for owner steps, for the server). |
| `busy` | bool, optional | An `action` is running. |
| `error` | string, optional | Why the last attempt failed (a pairing timed out, the service ended the session), until it's tried again. The apps show it. |
| `signed_in` | array, optional | For `web_sign_in`, the cookies any one of which shows the person signed in: `{"name": "sp_dc", "host": "open.spotify.com"}` is a cookie with that name and a value that a browser sends to that host. A `name` ending in `*` matches every name with that prefix. |

Kinds:

- `web_sign_in`: the app opens `url` in a private browser session. When the
  person is done signing in, the app sends every cookie the session holds to
  `POST /setup/{id}` as the value, a JSON array:

  ```json
  [{"name": "sid", "value": "…", "domain": ".example.com", "path": "/", "expires": "2027-01-01T00:00:00Z", "secure": true, "http_only": true}]
  ```

  A `domain` that starts with a dot also covers subdomains. A cookie without
  `expires` lasts only for the session. Answer 204 if the cookies sign them
  in, or an error saying why; the app shows it.

  The app sends the jar on its own once it holds a cookie in `signed_in` and
  no page is loading, and keeps Done for the person to send it themselves.
  List in `signed_in` exactly the cookies your own check requires
  (`adapter.SignedIn` reads the same list), so the jar the app sends is one
  you accept; leave it out when no cookie shows the sign-in.
  `adapter.WebSignIn` keeps a member's jar in a file in their folder, refuses
  one without a `signed_in` cookie, and keeps why the service signed them out
  to show on the step until they sign in again.
- `secret`: the person types a value, such as an API key.
- `action`: a button. While `busy`, `detail` says what to do in the meantime.

#### `POST /setup/{id}`

Body `{"value": "..."}`, empty for `action` steps. A member step carries the
member's handle. Answer 204, or an error whose message says what went wrong.
Raise the revision to announce the new state.

#### `DELETE /setup/{id}`

Undo a finished step so it can be done again: sign out, remove a saved key, or
forget a pairing. A member step carries the member's handle. Answer 204 or an
error, and raise the revision.

#### `DELETE /member`

Carries the handle of a deleted profile. Stop whatever you run for that member
and delete everything you keep for them. Answer 204.

### Items

Lists hold typed items:

```json
{"kind": "track", "id": "…", "title": "…", "artist": "…", "album": "…", "duration_ms": 215005, "artwork": "https://…", "isrc": "USUM70905526"}
```

- `kind` is `artist`, `album`, `track`, `playlist`, `folder`, `video` or
  `file`. Ignore kinds you don't know.
- `id` is unique within your adapter and stays the same: the server passes it
  back to browse, lyrics and play, possibly much later. It can be any
  non-empty text except `.` and `..`. Requests carry it percent-encoded as one
  path segment (`/` arrives as `%2F`), or as a query value.
- `artwork` is an absolute URL. The server fetches and serves it.
- Fill in a track's `title`, `artist`, `album` and `duration_ms` accurately.
  If you have no lyrics, the server uses them to look lyrics up.
- Give a track's `isrc` when your service reports it: automatic picks never
  repeat a song in any version, and the recording code is the first check.

A listing can link to its primary artist and release with browse IDs
`artist_id` and `album_id`. Optional details include `release_type`, ISO
date `released`, `disc` and track `number`. A nonempty `unavailable` gives
the reason a listed track cannot play. A placement can carry an `entry`
identifier within the list, ISO timestamp `added`, `pinned`, item `count`
and the service's `section` title. These describe the listing only.

### `search` capability: `GET /search?q=QUERY&kind=KIND`

Answer `{"items": [Item]}`, best match first, or an empty list. Tracks alone
are fine.

`kind`, which may repeat, names the kinds of item the caller wants, such as
`track` for Karaoke, which sings only songs. It is a hint: answer other kinds
too if your service searches them together, and the caller drops them.
Without `kind`, answer the kinds you search best, as your service's own
search shows them. In Go, implement `adapter.KindSearcher` beside `Searcher`
to receive the kinds. An adapter implementing `SearchPager` may also
return `next`. Continue the same query and kinds with `cursor` set to that
value. Without a cursor the first results are returned.

### `browse` capability: `GET /browse?id=ID&cursor=CURSOR`

List what's in item `id` (an artist, album, playlist or folder), or your top
level when there's no `id`. Answer `{"items": [Item], "next": "CURSOR"}`. The
server passes `next` back as `cursor` for the next page. An optional `container` item names the page itself, with the requested ID. An explicit `refresh=1` asks for a fresh listing. Leave `next` out on
the last page.

### `catalog` capability

When a service offers stable ordered browse pages, declare `catalog`
along with `browse`. The server indexes each member's pages as they
open them. A complete list can then be sorted or searched locally.
An explicit refresh starts a new revision. A cursor from a different
revision cannot continue that list. The server removes the private
index when the member unlinks the account.

### `library` capability

A member's library is their own on your service: liked songs, saved albums
and followed artists. The server asks for a change only after the member
chose it in an app and confirmed it.

`POST /library` takes a member and an item ID in `{"item":"…"}`.
Answer with that item, its current `action` (`like`, `unlike`, `save`,
`unsave`, `follow` or `unfollow`) and an opaque `revision`. Offer only
what this account can do on the item. An unsupported item answers 404.

After confirmation the client sends those three fields back. Consume
the revision once, recheck the current action and perform it once.
Answer with the item and applied action, omitting the revision. Return
409 for stale or uncertain changes. The client must read current state
before offering another change. Never repeat a write on a timeout.

### `playlist_edit` capability

The playlists are the member's own on your service. The server asks for an
edit only when the member makes it in an app.

`POST /playlist` takes the profile's handle. Send `{"playlist":"…"}`
to open the editor or `{"playlist":""}` to check for creation. The reply
names that `playlist`, its `title`, an opaque single-use `revision` and
the `actions` available to this member on this playlist.

Send back `playlist` and `revision` with one offered `action`.
`create` makes an empty playlist. `rename` takes `title`. `add` takes
a listed `track`. `remove` takes an occurrence's `entry`. `move` takes
`entry` and `anchor` and places the first just before the second, or
just after it with `after: true`. Occurrence IDs must survive reordering.
Return the resulting `playlist`, `title` and `applied` action only on
confirmation. After a stale revision or a lost response return 409
and require a fresh read. Do not issue a second write.

### `lyrics` capability: `GET /lyrics/{id}`

```json
{"synced": true, "lines": [{"start_ms": 12000, "words": "…"}]}
```

For untimed text, set `synced` to false and every `start_ms` to 0. Answer 404
if you have no lyrics for the track, and the server looks elsewhere.

### `continuation` capability: `GET /continuation?played=ID&played=ID`

Answer `{"items": [Item]}`: what to play after the listed items, which come
oldest first. Automatic pickers, such as Karaoke's Auto switch, call it once
for each song that ends a queue.

- Answer with your service's own continuation for the last listed item: its
  autoplay, radio or mix, as its own player would play next. Never rank songs
  yourself; the picker that calls you applies the listener's exclusions.
- Make one read of your service per call, through the requests its own
  player makes, and answer everything that read yields, best first, up to
  about 50 tracks. The caller keeps the list for that item and takes every
  later pick from it, so don't page.
- Reuse what you already hold for that track. If looking up its lyrics
  fetched a response that also carries the continuation, answer from it.
- Leave out the listed items. Other versions of a song are the caller's to
  drop, using `title`, `artist` and `isrc`.
- If your service has no continuation for the item, answer an empty list. An
  account that isn't set up answers an error, as for search.

### `idle` capability: `POST /idle`

When the server needs memory, release the member's unused player. Keep
the sign-in, active playback and pending requests. In Go implement
`IdleReleaser`. The adapter still owns its ordinary idle timeout.

### `sequence` capability

A live service offers `sequence` when its own player goes from one track to
the next by itself. The adapter captures several tracks without stopping and
says where in the audio each one began, so the songs joined again are what the
player played. Between two tracks drop no frame, add none and insert no
silence.

- `POST /sequence` starts one. Its body is `{"run":"RUN","item":"ID",
  "start_ms":0}`: a name for the run, the track to start with, and where in it
  to start (`start_ms` is left out or zero unless the manifest declares
  `seek`). Answer with the same header and records as `live`, at one rate.
- `POST /sequence/next` with `{"run":"RUN","item":"ID"}` names the track that
  follows the one playing. The server sends it once the listener's player asks
  for it, about 25 seconds before the end, and never more than one ahead. The
  same track can follow itself. Have your player go on to it and answer 204, or
  404 when the run is over.
- An `s` record says which track the audio after it belongs to. Send
  `{"id":"ID"}` before the first audio, and again at the frame where you saw
  your player begin the next track. What you see is late, so hold the newest
  audio near a track's end until you know whose it is. A boundary a few
  milliseconds off only moves the moment the title changes. Send `{}` when the
  track playing is over and you wait for the next one.
- Return when a track has played to its end and your player will not go on to
  the next one. The server then plays that one with `live`.

A boundary to a track other than the next one named ends the run. When the
request ends, stop your player and leave its queue as it was.

In Go implement `SequencePlayer`: call `SetRate` once, `Begin` for each track,
and `End` for `{}`. `adapters/tones` is an example.

### `live` capability: `GET /play/{id}`

Play the track and return when it ends.

- If it fails before any audio, answer a 4xx or 5xx with a message.
- Otherwise answer 200 with a `Sample-Rate` header (Hz, such as `44100`) and
  a body of records. Each record is a type byte, the payload's length as a
  4-byte little-endian unsigned integer, and the payload:
  - `a`: audio, the next bytes of interleaved stereo float32 little-endian
    frames.
  - `l`, optional: the exact length of the audio this play sends, before the
    first `a` record. Its payload is a JSON object, `{"frames": N}`, N frames
    at the `Sample-Rate`. State it when your service's own player tells you
    the track's length more exactly than `duration_ms` (services often list
    whole seconds): the server cuts audio past it and pads a short ending with
    silence, so a track's timeline is exact. In Go, call `adapter.SetLength`
    after `SetRate` and before the first `Write`.
  - `e`: the end, always the last record. Its payload is a JSON object: `{}`
    when the track played to the end, or `{"message": "..."}` when it failed.

  In Python, a record is `kind + struct.pack("<I", len(payload)) + payload`.
  The server skips record types it doesn't know. A body that stops before its
  `e` record counts as a failure, so any HTTP framing works: chunked, a
  `Content-Length`, or closing the connection.
- The server closes the connection to stop a track early. Stop playing then.
- If you declare `seek`, `?start_ms=N` starts N milliseconds in.

An optional `Source-Codec` response header names the codec the player
decoded before capture when known. The sample rate describes the capture.

## Live audio

`live` in `adapter.json`:

| Field | Meaning |
|---|---|
| `pace` | `reader`: you produce audio as fast as the server reads it, and the connection's flow control paces you. `realtime`: you produce audio at playback speed no matter what, and anything the server hasn't read within your buffer is lost. |
| `streams` | How many tracks you can play at once for one member; 0 means no limit. The server refuses more, across all features. |
| `seek` | Whether `/play` takes `start_ms`. Without it, tracks play from the start. |

## Emulators

An adapter can also be an emulator, which adds a console to the server's
games. It has no program and answers no requests. It brings a
[libretro](https://docs.libretro.com) core, the form most emulators come in,
and the server's game host runs it: the host streams the picture and sound to
the apps, passes on their controllers, and keeps each game's save. Once a
server's owner has installed it, that console's games play in every app that
plays games.

```json
{
  "id": "gameboy",
  "name": "Game Boy",
  "version": "1.0.0",
  "emulator": {
    "systems": ["gb", "gbc"],
    "cores": {"darwin-arm64": "gameboy_libretro.dylib", "linux-amd64": "gameboy_libretro.so"},
    "states": "1",
    "rewind": true,
    "simultaneous": 8
  }
}
```

`id`, `name`, `version` and `updates` mean what they mean for any adapter, and
[packages](#packages) are the same. There are no `capabilities`, `live`,
`programs` or `requires`. `adapters/gameboy` is this one, complete.

| `emulator` field | Meaning |
|---|---|
| `systems` | The [consoles](#consoles) whose games it plays. |
| `files` | Optional. The extensions of the game files it opens, in lower case and without the dot. Without it, those listed for its consoles. |
| `cores` | The core's path in the folder for each platform you support: `darwin-arm64`, `darwin-amd64` and `linux-amd64`. |
| `states` | Optional. A name for the form of the core's save states, such as its version. The host restores a state only in a core that has the same name for it, so change it when older states no longer load. Without it, players have no save states, and each session starts from the game's own save. |
| `rewind` | Optional. `true` if a state is small and quick enough to make one every frame, in at most 4 ms. Players can then go back. |
| `support` | Optional. A folder in the package with the files that the core looks for in its system directory. |
| `options` | Optional. The core's own options, by name, for those that should not have their default. |
| `screens` | Optional, for a console with more than one screen. See [Screens](#screens). |
| `players` | Optional. How many controllers the core reads, up to 4. Without it, 1. |
| `controller` | Optional. The number of the libretro device each player holds, for a core that doesn't use the standard one, the RetroPad (1). |
| `simultaneous` | Optional. How many of its games the server runs at once, up to 8, until its owner chooses. Without it, 1. |

A server refuses an emulator with a field it doesn't know, rather than run it
without what the field asks for.

An emulator that an owner installs plays its consoles' games from then on,
also where Pixel Brite has an emulator of its own. Each emulator keeps saves of
its own, so a game starts without those from the other, which has them again
once this one is turned off or removed.

### Consoles

| ID | Console | Extensions |
|---|---|---|
| `nes` | NES | `nes`, `fds` |
| `snes` | Super Nintendo | `sfc`, `smc` |
| `n64` | Nintendo 64 | `z64`, `n64`, `v64` |
| `gamecube` | GameCube | `iso`, `gcm`, `gcz`, `rvz`, `wia`, `ciso` |
| `wii` | Wii | `iso`, `wbfs`, `gcz`, `rvz`, `wia`, `ciso` |
| `wiiu` | Wii U | `wud`, `wux` |
| `gb` | Game Boy | `gb`, `gbc` |
| `gbc` | Game Boy Color | `gbc`, `gb` |
| `gba` | Game Boy Advance | `gba` |
| `nds` | Nintendo DS | `nds` |
| `3ds` | Nintendo 3DS | `3ds`, `cci`, `cxi`, `3dsx`, `cia` |
| `gamewatch` | Game & Watch | `mgw` |
| `genesis` | Sega Genesis | `gen`, `md`, `smd` |
| `sms` | Sega Master System | `sms` |
| `gg` | Sega Game Gear | `gg` |
| `32x` | Sega 32X | `32x` |
| `saturn` | Sega Saturn | `chd` |
| `dreamcast` | Dreamcast | `chd` |
| `psx` | PlayStation | `chd`, `pbp` |
| `ps2` | PlayStation 2 | `iso`, `chd`, `cso` |
| `psp` | PSP | `iso`, `cso`, `chd`, `pbp` |
| `pce` | TurboGrafx-16 | `pce` |
| `a26` | Atari 2600 | `a26` |
| `a78` | Atari 7800 | `a78` |

### Screens

`screens` says where the console's screens are in the one picture the core
draws. The apps cut them out and place them to fit the display:

```json
"screens": [
  {"x": 0, "y": 0, "width": 256, "height": 192},
  {"x": 0, "y": 192, "width": 256, "height": 192, "touch": true}
]
```

Any unit will do, because together the screens have to fill the picture. A core
that draws at four times the size needs no other numbers. Set the core's
options so that it always draws this layout, with no gap and no border.
`touch` marks the screen a player touches.

### What the game host does

The host is an ordinary libretro front end with these limits:

- **One game to a process.** The core is loaded for each game and never loads a
  second one. It must not open windows or start programs, and it writes only in
  its save directory. A game in a ZIP is unpacked for it, unless `files` has
  `zip`.
- **Picture.** Draw with the CPU in any of libretro's three pixel formats, or
  ask for a graphics card with `SET_HW_RENDER`: OpenGL's core profile up to 4.1
  (4.5 on Linux) or Vulkan, with a `create_device` in the negotiation
  interface. The host sizes the picture to each player's stream, so draw at the
  size the console looks best at, up to 4096 pixels high with the CPU and 8192
  with a graphics card.
- **Sound.** Any sample rate. The number of samples has to match it.
- **Controllers.** The RetroPad with its sticks and triggers, rumble, and
  `RETRO_DEVICE_POINTER` for the touch screen. There is no keyboard, mouse or
  light gun.
- **Saves.** The host keeps `RETRO_MEMORY_SAVE_RAM`, `RETRO_MEMORY_RTC` and
  every file in the save directory: for each game up to 64 MB, which have to
  compress to 8. It reads them while the game runs and once more after
  `retro_unload_game`. In the next session the files are back before
  `retro_load_game` and the memory right after it, and the game may run on
  another computer.
- **States.** A state is what `retro_serialize` writes, and it has to be the
  whole console: after `retro_unserialize`, also in a new process, the same
  buttons must give the same picture and sound.
- **Achievements.** RetroAchievements reads the console's memory from
  `SET_MEMORY_MAPS`, or else from `RETRO_MEMORY_SYSTEM_RAM`.
- **Errors.** When `retro_load_game` returns false, the player reads the last
  line the core logged as an error. Say what is wrong with the file.
- **Not there.** Disc control, subsystems, the virtual file system, cameras,
  microphones and netplay. A core has to do without them.

On macOS a core has to run on macOS 14 and be signed, for which the ad hoc
signature that the linker makes is enough. On Linux it has the C and C++
libraries of Ubuntu 25.04 (glibc 2.41) and zlib. Link anything else statically.

### Checking an emulator

`pixelbrite-adapter check -game FILE PATH` plays a game with the core for this
computer, without a server. It presses the buttons in turn, starts the game
again with its save, and compares what follows a save state with what followed
it before, also in a new process. It needs a C compiler. Choose a game that
within 12 seconds shows something, makes a sound and saves. The check draws
with the CPU: of a core that can draw only with a graphics card, it checks what
the core says of itself.
