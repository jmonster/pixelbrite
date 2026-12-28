// Package adapter implements the Pixel Brite adapter spec in README.md.
// An adapter adds a source, such as a streaming service, to a Pixel Brite
// server, which runs it as a separate program and asks it for search
// results, lists, lyrics, what to play next and audio.
//
// To write an adapter, implement Adapter and the interface for each
// capability you serve, then call Main. The server runs adapters with Start.
package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Capabilities an adapter may serve. Each carries its own version.
const (
	// CapStatus is the adapter's status and setup steps. Every adapter serves it.
	CapStatus = "status"
	// CapSearch answers a query with typed items.
	CapSearch = "search"
	// CapBrowse lists the items in a folder, artist, album or playlist.
	CapBrowse = "browse"
	// CapCatalog lets servers index the pages a member opens.
	CapCatalog = "catalog"
	// CapLibrary exposes only the operations offered for a member and item.
	CapLibrary = "library"
	// CapPlaylistEdit negotiates explicit member edits on the source service.
	CapPlaylistEdit = "playlist_edit"
	// CapLyrics supplies a track's lyrics.
	CapLyrics = "lyrics"
	// CapContinuation picks what to play after the items played.
	CapContinuation = "continuation"
	CapIdle         = "idle"
	// CapLive plays a track as live PCM audio.
	CapLive = "live"
	// CapSequence plays consecutive tracks as one uninterrupted capture.
	CapSequence = "sequence"
)

// Item kinds. An adapter may answer with tracks only.
const (
	KindArtist   = "artist"
	KindAlbum    = "album"
	KindTrack    = "track"
	KindPlaylist = "playlist"
	KindFolder   = "folder"
	KindVideo    = "video"
	KindFile     = "file"
)

// Item is one entry in a list. ID is unique within its adapter and stable:
// the server passes it back to browse, lyrics and play, possibly long after
// the list was read. It is any non-empty text except "." and "..".
type Item struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	Artist     string `json:"artist,omitempty"`
	Album      string `json:"album,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	// Artwork is an absolute URL the server fetches and serves.
	Artwork string `json:"artwork,omitempty"`
	// ISRC is a track's recording code, when the service reports it.
	ISRC        string `json:"isrc,omitempty"`
	ArtistID    string `json:"artist_id,omitempty"`
	AlbumID     string `json:"album_id,omitempty"`
	ReleaseType string `json:"release_type,omitempty"`
	Released    string `json:"released,omitempty"`
	Disc        int    `json:"disc,omitempty"`
	Number      int    `json:"number,omitempty"`
	Unavailable string `json:"unavailable,omitempty"`
	// List metadata describes this occurrence only.
	Entry   string `json:"entry,omitempty"`
	Added   string `json:"added,omitempty"`
	Pinned  bool   `json:"pinned,omitempty"`
	Count   int    `json:"count,omitempty"`
	Section string `json:"section,omitempty"`
}

// Page is a browse answer. Next is passed back to read the following page;
// it is empty on the last one.
type Page struct {
	Complete  bool   `json:"complete,omitempty"`
	Revision  string `json:"revision,omitempty"`
	Container *Item  `json:"container,omitempty"`
	Items     []Item `json:"items"`
	Next      string `json:"next,omitempty"`
}

// Line is one lyric line; StartMs is zero throughout untimed lyrics.
type Line struct {
	StartMs int64  `json:"start_ms"`
	Words   string `json:"words"`
}

// Lyrics are a track's lines; Synced is false for untimed text.
type Lyrics struct {
	Synced bool   `json:"synced"`
	Lines  []Line `json:"lines"`
}

// Setup step kinds. Clients render each kind with their own controls.
const (
	// StepWebSignIn opens URL in a private browser session. When the person
	// finishes, the client sends every cookie the session holds as the
	// step's value, which ParseCookies reads.
	StepWebSignIn = "web_sign_in"
	// StepSecret asks for a typed value; URL explains where to get it.
	StepSecret = "secret"
	// StepAction is a button. Busy says it is running; Detail says what to do meanwhile.
	StepAction = "action"
)

// Who completes a setup step.
const (
	// AudienceOwner steps are completed once for the server, by an owner.
	AudienceOwner = "owner"
	// AudienceMember steps are completed by each member for their own account.
	AudienceMember = "member"
)

// Step is one thing a person does once to make an adapter ready.
type Step struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Audience string `json:"audience"`
	Title    string `json:"title"`
	Button   string `json:"button"` // the label of the step's control
	Detail   string `json:"detail,omitempty"`
	URL      string `json:"url,omitempty"`
	Done     bool   `json:"done"`
	Busy     bool   `json:"busy,omitempty"`
	// SignedIn lists, for a web sign-in, the cookies any one of which shows
	// the person signed in: the adapter accepts a jar that holds one. The
	// client sends the whole jar once it holds one and the page has finished
	// loading. Empty when no cookie shows it; the person then says when they
	// are done.
	SignedIn []SignInMark `json:"signed_in,omitempty"`
	// Error says why the step's last attempt failed, until it is tried again.
	Error string `json:"error,omitempty"`
}

// Status is what an adapter shows to one member, or to the server when no
// member is named: its name, whether it serves requests now, and the steps
// that make it ready, in order. Unavailable is one sentence saying why the
// adapter cannot run on this computer; it then lists no steps.
type Status struct {
	// StreamGroup is an opaque, process-local key shared by members using
	// the same subscription. Only the server's admission control reads it.
	StreamGroup string `json:"stream_group,omitempty"`
	Name        string `json:"name"`
	Ready       bool   `json:"ready"`
	Unavailable string `json:"unavailable,omitempty"`
	Setup       []Step `json:"setup,omitempty"`
}

// Cookie is one cookie from a web sign-in, as the browser held it. Domain
// starts with a dot when the cookie also applies to subdomains. Expires is
// zero for a cookie that lasts only for the session.
type Cookie struct {
	Name     string    `json:"name"`
	Value    string    `json:"value"`
	Domain   string    `json:"domain"`
	Path     string    `json:"path"`
	Expires  time.Time `json:"expires,omitzero"`
	Secure   bool      `json:"secure"`
	HTTPOnly bool      `json:"http_only"`
}

// SignInMark is a cookie a web sign-in holds once the person is signed in:
// one named Name (a name ending in * matches every name with that prefix),
// with a value, that a browser sends to Host: its domain is Host or a domain
// Host is under.
type SignInMark struct {
	Name string `json:"name"`
	Host string `json:"host"`
}

// Marks reports whether c is the cookie m describes.
func (m SignInMark) Marks(c Cookie) bool {
	if c.Value == "" {
		return false
	}
	if prefix, ok := strings.CutSuffix(m.Name, "*"); ok {
		if !strings.HasPrefix(c.Name, prefix) {
			return false
		}
	} else if c.Name != m.Name {
		return false
	}
	d := strings.TrimPrefix(c.Domain, ".")
	return d != "" && (m.Host == d || strings.HasSuffix(m.Host, "."+d))
}

// SignedIn reports whether cookies hold one of marks.
func SignedIn(cookies []Cookie, marks []SignInMark) bool {
	for _, c := range cookies {
		for _, m := range marks {
			if m.Marks(c) {
				return true
			}
		}
	}
	return false
}

// ParseCookies reads a web sign-in step's value: every cookie the person's
// browser session held when they finished.
func ParseCookies(value string) ([]Cookie, error) {
	var cookies []Cookie
	if err := json.Unmarshal([]byte(value), &cookies); err != nil {
		return nil, fmt.Errorf("the sign-in sent no cookie jar: %w", err)
	}
	return cookies, nil
}

// PCM receives live audio: SetRate once, before the first Write, then
// interleaved float32 little-endian stereo frames.
type PCM interface {
	io.Writer
	SetRate(hz float64)
}

// LengthSetter is a PCM that takes the exact length of the audio a play
// sends, in frames at the rate set. A live player that reads the length from
// its service's own player states it once, after SetRate and before its
// first audio; see SetLength. The server then cuts capture past it and pads a
// short ending with silence, so its timeline is exact rather than the whole
// seconds services often list.
type LengthSetter interface {
	SetLength(frames int64) error
}

// SetLength states the length of the audio a play sends on out, when out
// takes it.
func SetLength(out PCM, frames int64) error {
	if l, ok := out.(LengthSetter); ok && frames > 0 {
		return l.SetLength(frames)
	}
	return nil
}

var (
	// ErrNoLyrics means the adapter has no lyrics for a track.
	ErrNoLyrics = errors.New("no lyrics")
	// ErrNotFound means the adapter has no item with that ID.
	ErrNotFound = errors.New("not found")
)

// Adapter is the part every adapter serves. A member is the random handle
// the server issued for one profile, or empty for the server itself; an
// adapter with member steps keeps each member's state apart by it.
type Adapter interface {
	// Status returns what member sees and a channel closed at the next
	// change to any member's status.
	Status(member string) (Status, <-chan struct{})
	// Setup completes step for member with value.
	Setup(ctx context.Context, member, step, value string) error
	// Reset undoes step for member, so it can be completed again; for a
	// sign-in that signs out.
	Reset(ctx context.Context, member, step string) error
	// Forget deletes everything the adapter keeps for member, whose profile
	// is gone. Member is never empty.
	Forget(ctx context.Context, member string) error
}

// Searcher serves CapSearch: items matching query, best match first.
type Searcher interface {
	Search(ctx context.Context, member, query string) ([]Item, error)
}

// KindSearcher is a Searcher that takes the kinds of item the caller wants,
// such as KindTrack alone. The kinds are a hint: it may answer other kinds
// too, which the caller drops. Without kinds the server calls Search.
type KindSearcher interface {
	SearchKinds(ctx context.Context, member, query string, kinds []string) ([]Item, error)
}

// SearchPager returns the next page of the service's own ranked results.
type SearchPager interface {
	SearchPage(ctx context.Context, member, query string, kinds []string, cursor string) (Page, error)
}

type refreshKey struct{}

// WithRefresh marks an explicit refresh of a member's collection.
func WithRefresh(ctx context.Context) context.Context {
	return context.WithValue(ctx, refreshKey{}, true)
}
func RefreshRequested(ctx context.Context) bool { return ctx.Value(refreshKey{}) == true }

// LibraryChange with no Action asks for the available action. A write
// must send back the single-use revision with that action and item.
type LibraryChange struct {
	Item     string `json:"item"`
	Action   string `json:"action,omitempty"`
	Revision string `json:"revision,omitempty"`
}

type LibraryEditor interface {
	Library(context.Context, string, LibraryChange) (LibraryChange, error)
}

// PlaylistChange without an action reads the currently available actions.
// An empty playlist addresses creation. Entry and Anchor name occurrences,
// not recordings. After means move Entry just after Anchor.
type PlaylistChange struct {
	Playlist string `json:"playlist"`
	Action   string `json:"action,omitempty"`
	Revision string `json:"revision,omitempty"`
	Title    string `json:"title,omitempty"`
	Track    string `json:"track,omitempty"`
	Entry    string `json:"entry,omitempty"`
	Anchor   string `json:"anchor,omitempty"`
	After    bool   `json:"after,omitempty"`
}

type PlaylistResult struct {
	Playlist string   `json:"playlist"`
	Title    string   `json:"title,omitempty"`
	Revision string   `json:"revision,omitempty"`
	Actions  []string `json:"actions,omitempty"`
	Applied  string   `json:"applied,omitempty"`
}

type PlaylistEditor interface {
	EditPlaylist(context.Context, string, PlaylistChange) (PlaylistResult, error)
}

// Browser serves CapBrowse: the items in the item id, or the adapter's top
// level when id is empty, from the page cursor names.
type Browser interface {
	Browse(ctx context.Context, member, id, cursor string) (Page, error)
}

// LyricsSource serves CapLyrics. It returns ErrNoLyrics when it has none.
type LyricsSource interface {
	Lyrics(ctx context.Context, member, id string) (Lyrics, error)
}

// Continuer serves CapContinuation: what to play after played, most recent last.
type Continuer interface {
	Continue(ctx context.Context, member string, played []string) ([]Item, error)
}

// IdleReleaser closes unused member resources under memory pressure.
type IdleReleaser interface{ ReleaseIdle(member string) }

// LivePlayer serves CapLive. Play writes id's audio to out from startMs
// (zero unless the manifest declares seek) and returns when it ends.
type LivePlayer interface {
	Play(ctx context.Context, member, id string, startMs int64, out PCM) error
}

// SequencePlayer serves CapSequence: one uninterrupted capture of several
// recordings, in play order. It plays first from startMs (zero unless the
// manifest declares seek). next gives each following recording once the
// listener's player asks for it, shortly before the one playing ends, and
// never more than one ahead; the service then moves on to it by itself. A
// player that cannot do that returns when the recording playing is over, and
// the server plays the next one on its own.
type SequencePlayer interface {
	PlaySequence(ctx context.Context, member, first string, startMs int64, next <-chan string, out SequencePCM) error
}

// SequencePCM receives a sequence. Every frame written belongs to the
// recording begun last.
type SequencePCM interface {
	PCM
	// Begin says that id plays from the next frame written on: the player was
	// seen to move to it there. It ends the recording before it. SetRate comes
	// before the first Begin, and a Begin before any audio.
	Begin(id string) error
	// End says that the recording begun last is over, when the next one is not
	// known yet.
	End() error
}

// Notifier hands out channels closed on the next change. The zero value is ready.
type Notifier struct {
	ch chan struct{}
}

// Wait returns a channel closed by the next Notify. Callers serialize Wait and
// Notify with the lock that guards the state they announce.
func (n *Notifier) Wait() <-chan struct{} {
	if n.ch == nil {
		n.ch = make(chan struct{})
	}
	return n.ch
}

// Notify wakes every waiter.
func (n *Notifier) Notify() {
	if n.ch != nil {
		close(n.ch)
		n.ch = nil
	}
}
