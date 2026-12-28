<img src=".github/banner.jpg" width="100%" alt="Pixel Brite">

# Pixel Brite

Movies, TV, music, books and games in one app.

Pixel Brite is a media server you run on your own computer, and apps that play
your library from it at home or away. It is free to use. Get it at
[pixelbrite.site](https://pixelbrite.site), or open the
[live demo](https://demo.pixelbrite.site/media/) in your browser.

<a href="https://demo.pixelbrite.site/media/"><img src=".github/screens/home.webp" width="100%" alt="Pixel Brite's home screen: a movie to continue, then rows of shows and movies in progress"></a>

<details>
<summary><b>More screenshots: an album, concerts, games, a series and the text interface</b></summary>

<img src=".github/screens/album.webp" width="100%" alt="An album page with its track list">
<img src=".github/screens/concerts.webp" width="100%" alt="Concerts: artists, years and shows in columns beside one show's set list">
<img src=".github/screens/games.webp" width="100%" alt="The games library with box art">
<img src=".github/screens/series.webp" width="100%" alt="A TV series page with its seasons and episodes">
<img src=".github/screens/home-text.webp" width="100%" alt="The same home screen in the text interface, as plain tables">

</details>

## Apps

[Apple TV, iPhone, iPad and Mac](https://apps.apple.com/us/app/pixel-brite/id6757208052) · [Roku](https://channelstore.roku.com/details/845c90aeb7ca1ec7095ef40e15be5748:6de1b58f2edc4380d0e8966b02fa53c1/pixel-brite) · [Android, Google TV and Fire TV](https://dl.pixelbrite.site/native/android/PixelBrite.apk) · Samsung TV coming soon

## What it plays

- **[Movies and TV](https://pixelbrite.site/en/pixel-prism/).** HDR and surround sound, sharper low-resolution video, dialogue you can bring forward, automatic captions, skipping intros and credits, and downloads to watch offline.
- **[Music](https://pixelbrite.site/en/music/).** Lossless albums at original quality that adapt when the connection slows, every song at the same loudness, albums without gaps, and music sent to speakers around the home.
- **[Concerts](https://demo.pixelbrite.site/media/live-music/).** Live concert recordings, browsed by artist, then year, then show, with each show's date, venue and set list.
- **[Music discovery](https://pixelbrite.site/en/music-discovery/).** Find similar songs and albums, create playlists, and keep music playing.
- **[Books](https://pixelbrite.site/en/books/).** EPUB, Kindle, PDF and comic files. Your place, highlights and notes sync to every device, and Read Aloud reads a book to you.
- **Audiobooks and podcasts.** They play in the same app, and an audiobook keeps your place on every device.
- **[Games](https://pixelbrite.site/en/games/).** NES, Super NES, Game Boy, Nintendo 64, 3DS, GameCube and Wii games with box art, PlayStation, Xbox and Switch controllers, and multiplayer across homes. Stop on the TV and resume on your phone.
- **[Karaoke](https://pixelbrite.site/en/karaoke/).** Sing songs from your own music library on Apple TV. The lead vocal is removed as the song plays, and everyone sings into their own phone.
- **[Live TV and recording](https://pixelbrite.site/en/live-tv/).** Live channels, a programme guide, and recordings of one broadcast or a whole series, with an HDHomeRun tuner.

## Around your library

- **[Profiles](https://pixelbrite.site/en/profiles/).** Everyone gets their own watch history and favorites.
- **[Watch Together](https://pixelbrite.site/en/watch-together/).** Watch the same thing across screens.
- **[Siri](https://pixelbrite.site/en/siri/).** Ask for an artist, album, song, movie or show on iPhone, iPad or CarPlay.
- **[Away from home](https://pixelbrite.site/en/web-dashboard/).** Each server gets its own HTTPS address, with no domain, certificate or router setup.
- **[Your other computers](https://pixelbrite.site/en/pixel-satellite/).** Run the server on a NAS and let your gaming PC remove the vocals for Karaoke. An old phone or a Raspberry Pi can play your music on the stereo.
- **[Coming from Plex or Jellyfin](https://pixelbrite.site/en/migrate/).** Import your libraries with their matches, artwork, watched status, resume progress and playlists.
- **[Fast browsing](https://pixelbrite.site/en/library/).** The whole catalog syncs to each Apple device, so browsing, search, sorting and filtering are fast and work offline.
- **Privacy.** We don't sell personal data or build advertising profiles.

## Code in this repository

### Pixel Brite Link

[Link](link) lets an app on your phone reach a TCP service on your
computer through `localhost`. Pair each device once and revoke it individually.

### Adapters

Adapters add sources to a Pixel Brite server, like a streaming service or a TV
provider. An adapter is a small program the server runs and talks to over
HTTP. You can write one in any language.

1. Read the [spec](pkg/adapter/README.md).
2. Copy [adapters/tones](adapters/tones). It plays test tones, needs no
   account, and serves most of the spec.
3. Check it:

```
go -C pkg/adapter install ./cmd/pixelbrite-adapter
pixelbrite-adapter check path/to/adapter
```

The check runs your adapter, calls everything its `adapter.json` declares, and
lists every problem. Use `-setup STEP=VALUE` to complete setup steps and
`-query` to search for something your adapter has. For tones:

```
cd adapters/tones && go build -o tones . && pixelbrite-adapter check -query a4 -setup enable= .
```

To install an adapter, give its package's HTTPS address to your server in
Settings › Adapters. An adapter is a program that runs on the server's
computer with the server's permissions, so install one only from someone you
trust.

[examples/python](examples/python) is the same kind of adapter in Python,
using only the standard library.

### Emulators

An adapter can also be an emulator, which adds a console to your games. It is a
[libretro](https://docs.libretro.com) core and an `adapter.json` that names the
games it plays. Pixel Brite streams them to every app and keeps their saves.

[adapters/gameboy](adapters/gameboy) is a Game Boy, with
[SameBoy](https://github.com/LIJI32/SameBoy) inside. To build it and play its
test game:

```
cd adapters/gameboy && make && make test.gb && pixelbrite-adapter check -game test.gb .
```

The check plays the game with its buttons pressed, starts it again with its
save, and goes back to a save state, and says what is wrong with the picture,
sound, controls, saves or states. The [spec](pkg/adapter/README.md#emulators)
says what the emulator of another console needs.
