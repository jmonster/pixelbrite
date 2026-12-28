// Package adaptertest is a fake adapter for testing code that runs adapters.
// The test binary itself acts as the adapter's program. It has an owner step
// ("server_key") and a member step ("member_key"), and a member is ready once
// both are done. It serves every capability, and its live track "endless"
// plays until stopped. Setting Env to "broken" makes it break the spec in
// several ways at once.
package adaptertest

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"pixelbrite.site/adapter"
)

// Env makes a test binary that calls RunFixture act as the fixture adapter.
const Env = "PIXELBRITE_ADAPTER_FIXTURE"

// RunFixture runs this process as the fixture adapter when Env is set, and
// exits when the adapter stops. Call it first in TestMain.
func RunFixture() {
	if os.Getenv(Env) == "" {
		return
	}
	adapter.Main(func(dir string) adapter.Adapter {
		return &fixture{dir: dir, keys: map[string]string{}, broken: os.Getenv(Env) == "broken"}
	})
	os.Exit(0)
}

// fixture is an adapter with an owner step and a member step. A member is
// ready once both are done. Its live track "endless" plays until stopped.
// A broken fixture breaks the spec in several ways at once.
type fixture struct {
	dir     string
	broken  bool
	mu      sync.Mutex
	server  string
	keys    map[string]string
	changed adapter.Notifier
	offers  map[string]adapter.PlaylistResult
}

func (f *fixture) Status(member string) (adapter.Status, <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	serverDone, memberDone := f.server != "", f.keys[member] != ""
	memberAudience := adapter.AudienceMember
	if f.broken {
		memberAudience = ""
	}
	return adapter.Status{Name: "Fixture", Ready: serverDone && (member == "" || memberDone), Setup: []adapter.Step{
		{ID: "server_key", Kind: adapter.StepSecret, Audience: adapter.AudienceOwner, Title: "Server key", Button: "Save", Done: serverDone},
		{ID: "member_key", Kind: adapter.StepSecret, Audience: memberAudience, Title: "Your key", Button: "Save", Done: memberDone},
	}}, f.changed.Wait()
}

func (f *fixture) Setup(_ context.Context, member, step, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case step == "server_key" && member == "":
		f.server = value
	case step == "member_key" && member != "":
		f.keys[member] = value
		// Each member's state lives apart in the data folder.
		_ = os.MkdirAll(filepath.Join(f.dir, "members", member), 0o700)
	default:
		return fmt.Errorf("step %s cannot be done for %q", step, member)
	}
	f.changed.Notify()
	return nil
}

func (f *fixture) Reset(_ context.Context, member, step string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case step == "server_key" && member == "":
		f.server = ""
	case step == "member_key" && member != "":
		delete(f.keys, member)
	default:
		return fmt.Errorf("step %s cannot be undone for %q", step, member)
	}
	f.changed.Notify()
	return nil
}

func (f *fixture) Forget(_ context.Context, member string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.keys, member)
	f.changed.Notify()
	return os.RemoveAll(filepath.Join(f.dir, "members", member))
}

func (f *fixture) ready(member string) error {
	st, _ := f.Status(member)
	if !st.Ready {
		return errors.New("finish setting up first")
	}
	return nil
}

func (f *fixture) Search(_ context.Context, member, q string) ([]adapter.Item, error) {
	if err := f.ready(member); err != nil {
		return nil, err
	}
	if f.broken {
		return []adapter.Item{{Kind: adapter.KindTrack, ID: "t1", Artist: "Band", DurationMs: 1000}}, nil
	}
	return []adapter.Item{
		{Kind: adapter.KindTrack, ID: "t1", Title: q, Artist: "Band", Album: "Record", DurationMs: 1000},
		{Kind: adapter.KindAlbum, ID: "a1", Title: "Record", Artist: "Band"},
		{Kind: adapter.KindTrack, ID: "t2", Title: q + " again", Artist: "Band", DurationMs: 2000},
	}, nil
}

func (f *fixture) EditPlaylist(_ context.Context, member string, change adapter.PlaylistChange) (adapter.PlaylistResult, error) {
	if err := f.ready(member); err != nil {
		return adapter.PlaylistResult{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.offers == nil {
		f.offers = make(map[string]adapter.PlaylistResult)
	}
	if change.Action == "" {
		actions := []string{"rename"}
		if change.Playlist == "" {
			actions = []string{"create"}
		}
		reply := adapter.PlaylistResult{Playlist: change.Playlist, Revision: rand.Text(), Actions: actions}
		f.offers[member] = reply
		return reply, nil
	}
	offer := f.offers[member]
	delete(f.offers, member)
	if offer.Revision == "" || change.Revision != offer.Revision || change.Playlist != offer.Playlist || !slices.Contains(offer.Actions, change.Action) {
		return adapter.PlaylistResult{}, &adapter.StatusError{Code: 409, Message: "Playlist changed"}
	}
	if change.Action == "create" {
		return adapter.PlaylistResult{Playlist: "new", Title: "New playlist", Applied: "create"}, nil
	}
	return adapter.PlaylistResult{Playlist: change.Playlist, Title: change.Title, Applied: "rename"}, nil
}

func (f *fixture) Browse(_ context.Context, member, id, cursor string) (adapter.Page, error) {
	switch {
	case id == "" && cursor == "":
		return adapter.Page{Items: []adapter.Item{{Kind: adapter.KindAlbum, ID: "a1", Title: "Record"}}, Next: "2"}, nil
	case id == "" && cursor == "2":
		return adapter.Page{Items: []adapter.Item{{Kind: adapter.KindPlaylist, ID: "p1", Title: "Mix"}}}, nil
	case id == "p1":
		original := adapter.Item{Kind: adapter.KindTrack, ID: "t1", Entry: "original", Title: "Example Track", Artist: "Example Artist", Album: "Example Album", Released: "2020-02-03", Disc: 1, Number: 1, DurationMs: 180000}
		switch cursor {
		case "":
			return adapter.Page{Items: []adapter.Item{original, {Kind: adapter.KindTrack, ID: "paced", Entry: "service", Title: "Service song", DurationMs: 100}}, Next: "reprise"}, nil
		case "reprise":
			original.Entry = "reprise"
			master := original
			master.ID, master.Entry, master.Released = "t2", "master", "2024-01-01"
			return adapter.Page{Items: []adapter.Item{original, master, {Kind: adapter.KindTrack, ID: "missing", Entry: "missing", Title: "Unavailable", Unavailable: "Not available"}}}, nil
		}
	case id == "a1":
		return adapter.Page{Items: []adapter.Item{{Kind: adapter.KindTrack, ID: "t1", Title: "Song", DurationMs: 1000}}}, nil
	}
	return adapter.Page{}, adapter.ErrNotFound
}

func (f *fixture) Lyrics(_ context.Context, member, id string) (adapter.Lyrics, error) {
	if id != "t1" {
		return adapter.Lyrics{}, adapter.ErrNoLyrics
	}
	if f.broken {
		return adapter.Lyrics{Synced: true, Lines: []adapter.Line{{StartMs: 500, Words: "la la"}, {StartMs: 0, Words: "la"}}}, nil
	}
	return adapter.Lyrics{Synced: true, Lines: []adapter.Line{{StartMs: 0, Words: "la"}, {StartMs: 500, Words: "la la"}}}, nil
}

func (f *fixture) Continue(_ context.Context, member string, played []string) ([]adapter.Item, error) {
	return []adapter.Item{{Kind: adapter.KindTrack, ID: "t2", Title: "Next", DurationMs: 2000}}, nil
}

// Frames is how many frames a finite fixture track plays.
const Frames = 4800

// MinutesFrames is how many frames the fixture's "minutes" track plays: two
// minutes at 48 kHz.
const MinutesFrames = 2 * 60 * 48000

// Play produces as fast as it can, as a realtime adapter does whatever the
// reader does, from startMs (48 frames a millisecond): each frame's left
// sample is its number in the track. Besides t1 and t2, which state their
// length, it plays tracks for live-track tests, whose left samples are their
// number over 65536: "long" plays twice the Frames it states, "unstated"
// states none, and "paced" plays its Frames in ten parts 10 ms apart; and
// "minutes", whose samples are their number over 2^23, states and plays
// MinutesFrames in 100 ms writes.
func (f *fixture) Play(ctx context.Context, member, id string, startMs int64, out adapter.PCM) error {
	if !slices.Contains([]string{"t1", "t2", "endless", "long", "unstated", "paced", "minutes"}, id) {
		return adapter.ErrNotFound
	}
	if err := f.ready(member); err != nil {
		return err
	}
	from := int(max(startMs, 0) * 48)
	out.SetRate(48000)
	plays, length, scale, chunk := Frames, Frames, float32(1), 1
	switch id {
	case "long":
		plays = 2 * Frames
		scale = 1.0 / 65536
	case "unstated", "paced":
		scale = 1.0 / 65536
	case "minutes":
		plays, length, scale, chunk = MinutesFrames, MinutesFrames, 1.0/(1<<23), 4800
	}
	if f.broken {
		length = 480000
	}
	if id != "endless" && id != "unstated" {
		// A finite track states the length it plays from where it starts.
		if err := adapter.SetLength(out, int64(max(length-from, 0))); err != nil {
			return err
		}
	}
	buf := make([]byte, 8*chunk)
	for i := from; id == "endless" || i < plays; {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if id == "paced" && i%(Frames/10) == 0 && i > from {
			time.Sleep(10 * time.Millisecond)
		}
		n := chunk
		if id != "endless" {
			n = min(n, plays-i)
		}
		for j := range n {
			binary.LittleEndian.PutUint32(buf[8*j:], math.Float32bits(float32(i+j)*scale))
		}
		if _, err := out.Write(buf[:8*n]); err != nil {
			return err
		}
		i += n
	}
	return nil
}

// SequenceFrames is how many frames the fixture plays of the nth recording of
// a sequence: never what a list says, nor a whole number of milliseconds.
func SequenceFrames(n int) int { return Frames + 37*n + 1 }

// PlaySequence numbers the frames of the whole capture, over 65536, so each
// one shows which recording it went to. "unstated" plays as another recording.
func (f *fixture) PlaySequence(ctx context.Context, member, id string, startMs int64, next <-chan string, out adapter.SequencePCM) error {
	if err := f.ready(member); err != nil {
		return err
	}
	out.SetRate(48000)
	frame := 0
	for n := 0; ; n++ {
		if id == "unstated" {
			id = "unexpected"
		}
		if err := out.Begin(id); err != nil {
			return err
		}
		block := make([]byte, 8*SequenceFrames(n))
		for i := range SequenceFrames(n) {
			binary.LittleEndian.PutUint32(block[8*i:], math.Float32bits(float32(frame)/65536))
			frame++
		}
		if _, err := out.Write(block); err != nil {
			return err
		}
		select {
		case id = <-next:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Manifest describes the fixture as adapter id: every capability, with
// realtime live audio and one stream per member.
func Manifest(id string) adapter.Manifest {
	return adapter.Manifest{ID: id, Name: "Fixture", Version: "1.0",
		Capabilities: map[string]adapter.Versions{adapter.CapStatus: {Min: 1, Max: 1}, adapter.CapSearch: {Min: 1, Max: 1},
			adapter.CapBrowse: {Min: 1, Max: 1}, adapter.CapPlaylistEdit: {Min: 1, Max: 1}, adapter.CapLyrics: {Min: 1, Max: 1}, adapter.CapContinuation: {Min: 1, Max: 1},
			adapter.CapLive: {Min: 1, Max: 1}},
		Live:     &adapter.Live{Pace: adapter.PaceRealtime, Streams: 1},
		Programs: map[string]string{adapter.Platform(): "bin/fixture"}}
}

// Write makes dir an adapter folder for m whose program is this test binary,
// and has the binary act as the fixture when run. The test binary's TestMain
// calls RunFixture first.
func Write(t *testing.T, dir string, m adapter.Manifest) {
	t.Helper()
	t.Setenv(Env, "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(dir, "bin", "fixture")); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(dir, adapter.ManifestName), b, 0o644); err != nil {
		t.Fatal(err)
	}
}
