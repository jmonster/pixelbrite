# Building an adapter

An adapter is a folder that holds `adapter.json` and a program. The server starts the program, the program listens on the Unix socket it is given, and the server asks it for everything over HTTP. `pkg/adapter/README.md` is the spec: follow it over anything here.

## Write one

1. Copy `adapters/tones` to `adapters/NAME`, named after the source, and run `go work use adapters/NAME`. Tones is Go and needs no account. `examples/python` is a smaller one that speaks the protocol with no library: start there in another language. Change the module in `go.mod`, `id`, `name` and `programs` in `adapter.json`, and the program's name in `.gitignore`.
2. In `adapter.json`, list the capabilities the source can serve. In Go, implement the interface for each and remove what you don't serve.

   | The source can | Capability | Go interface |
   |---|---|---|
   | say whether it is ready and what setup it needs | `status`, always | `Adapter` |
   | find items by text | `search` | `Searcher`, and `SearchPager` for more pages |
   | list an artist, album, playlist or folder | `browse` | `Browser` |
   | page those lists in a stable order | `catalog` | none: declare it with `browse` |
   | give a track's lyrics | `lyrics` | `LyricsSource` |
   | say what its own player would play next | `continuation` | `Continuer` |
   | play a track | `live` | `LivePlayer` |
   | go on to the next track by itself | `sequence` | `SequencePlayer` |
   | like, save or follow for a member | `library` | `LibraryEditor` |
   | change a member's playlists | `playlist_edit` | `PlaylistEditor` |
   | release a member's unused player when asked | `idle` | `IdleReleaser` |

3. Write `Status` first. Each setup step is a `web_sign_in` (the app opens the service's sign-in page and sends its cookies), a `secret` (a typed value, such as an API key) or an `action` (a button). The owner does a step once for the server, or each member does it for their own account. `adapter.Members` keeps each member's state in a folder of their own, and `adapter.WebSignIn` keeps their cookies.
4. Give every item an ID that never changes, and every track its exact `title`, `artist`, `album` and `duration_ms`.
5. To play, call `SetRate`, then write interleaved stereo float32 frames until the track ends or the context does. In `adapter.json`, `pace` is `reader` when you make audio as fast as it is read, and `realtime` when you capture a player as it plays. A service that plays only in its web player lists `chrome` in `requires` and uses `pkg/adapter/browser`, which runs a Chrome per profile folder, drives its page and captures its sound.
6. Build into the folder and check it. Fix what the check reports until nothing fails and nothing you serve is skipped:

   ```
   go -C pkg/adapter install ./cmd/pixelbrite-adapter
   cd adapters/NAME && go build -o NAME . && pixelbrite-adapter check -query TEXT -setup STEP=VALUE .
   ```

   A skip usually means a missing `-setup` value or a `-query` with no results. Against a real account add `-data DIR`, so every run is the same signed-in member.
7. To install it, archive the folder (from `adapters`, `tar -czf NAME.tar.gz NAME`) and check the archive the same way. Put it at an HTTPS address and give that address to a server in Settings › Adapters. For several platforms, build and archive each and list them in an index (Packages in the spec). Raise `version` for each update.

## An emulator

An emulator is a different kind of adapter: everything about it is under Emulators in the spec. Start from `adapters/gameboy`, or from the console's existing libretro core, and run `pixelbrite-adapter check -game FILE PATH` with a game that makes sound and saves. Fix the core or `adapter.json` until nothing fails. The check draws with the CPU, so play a core that needs a graphics card on a server too.

## What the check can't catch

- One adapter per source, named after it. An adapter has no UI and converts no media.
- The server calls the adapter. The adapter never calls the server.
- Keep each member's data apart by the `Member` header, and delete it on `DELETE /member`.
- Store everything in the data folder and leave the rest of the computer alone.
- Take settings from setup steps.
- Change a member's account on the service only for a `library` or `playlist_edit` request, and never repeat a write that may have gone through.
