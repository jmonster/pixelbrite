package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"pixelbrite.site/adapter"
)

type note struct {
	id   string
	name string
	hz   float64
}

// notes are the tracks, in album order. A track's ID is its note's id, which
// never changes.
var notes = []note{
	{"c4", "C4", 261.63},
	{"e4", "E4", 329.63},
	{"g4", "G4", 392.00},
	{"a4", "A4", 440.00},
	{"c5", "C5", 523.25},
}

const (
	albumID    = "tuning-notes"
	albumTitle = "Tuning notes"
	artist     = "Test tones"
	enableStep = "enable"
	sampleRate = 48000
	trackMs    = 20000
	// pageSize keeps the album to several browse pages, to show the cursor.
	pageSize = 2
)

// tones keeps whether each member turned tones on as a file, on, in their
// folder (members/HANDLE in the data folder), so it survives restarts.
// adapter.Members checks each member handle, loads a member's account the
// first time a request names them, and deletes their folder when the server
// forgets them.
type tones struct {
	members adapter.Members[*account]
}

// account is one member's state.
type account struct {
	flag string // exists while tones are on
	mu   sync.Mutex
	on   bool
}

var errNoMember = errors.New("each member turns on test tones for their own account")

func newTones(dir string) *tones {
	t := &tones{}
	t.members.Dir = dir
	t.members.NoMember = errNoMember
	t.members.Open = func(folder string) *account {
		a := &account{flag: filepath.Join(folder, "on")}
		_, err := os.Stat(a.flag)
		a.on = err == nil
		return a
	}
	return t
}

// Status shows the one member step. Without a member it's the server's view,
// which is ready: the adapter serves any member who finished the step.
func (t *tones) Status(member string) (adapter.Status, <-chan struct{}) {
	changed := t.members.Changed()
	done := false
	if a, err := t.members.Get(member); err == nil {
		done = a.isOn()
	}
	return adapter.Status{
		Name:  "Tones",
		Ready: member == "" || done,
		Setup: []adapter.Step{{
			ID: enableStep, Kind: adapter.StepAction, Audience: adapter.AudienceMember,
			Title: "Turn on test tones for your account", Button: "Turn on", Done: done,
		}},
	}, changed
}

func (t *tones) Setup(_ context.Context, member, step, _ string) error {
	return t.turn(member, step, true)
}

func (t *tones) Reset(_ context.Context, member, step string) error {
	return t.turn(member, step, false)
}

// turn turns tones on or off for member and tells the server to ask for
// status again.
func (t *tones) turn(member, step string, on bool) error {
	if step != enableStep {
		return fmt.Errorf("there is no step %q for this account", step)
	}
	a, err := t.members.Get(member)
	if err != nil {
		return err
	}
	if err := a.set(on); err != nil {
		return err
	}
	t.members.Notify()
	return nil
}

func (t *tones) Forget(_ context.Context, member string) error { return t.members.Forget(member) }

func (a *account) isOn() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.on
}

func (a *account) set(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if on {
		if err := os.MkdirAll(filepath.Dir(a.flag), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(a.flag, nil, 0o600); err != nil {
			return err
		}
	} else if err := os.Remove(a.flag); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	a.on = on
	return nil
}

func (t *tones) ready(member string) error {
	if st, _ := t.Status(member); !st.Ready {
		return errors.New("turn on test tones in this adapter's setup first")
	}
	return nil
}

func track(n note) adapter.Item {
	return adapter.Item{Kind: adapter.KindTrack, ID: n.id, Title: fmt.Sprintf("%s (%g Hz)", n.name, n.hz),
		Artist: artist, Album: albumTitle, DurationMs: trackMs}
}

func album() adapter.Item {
	return adapter.Item{Kind: adapter.KindAlbum, ID: albumID, Title: albumTitle, Artist: artist}
}

func find(id string) (note, bool) {
	for _, n := range notes {
		if n.id == id {
			return n, true
		}
	}
	return note{}, false
}

// Search returns tracks whose title contains the query, plus the album if
// its title does.
func (t *tones) Search(_ context.Context, member, query string) ([]adapter.Item, error) {
	if err := t.ready(member); err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	items := []adapter.Item{}
	if q == "" {
		return items, nil
	}
	for _, n := range notes {
		if it := track(n); strings.Contains(strings.ToLower(it.Title), q) {
			items = append(items, it)
		}
	}
	if strings.Contains(strings.ToLower(albumTitle), q) {
		items = append(items, album())
	}
	return items, nil
}

// Browse shows the album at the top level and its tracks inside it, pageSize
// at a time. The cursor is the index of the page's first track.
func (t *tones) Browse(_ context.Context, member, id, cursor string) (adapter.Page, error) {
	if err := t.ready(member); err != nil {
		return adapter.Page{}, err
	}
	switch id {
	case "":
		return adapter.Page{Items: []adapter.Item{album()}}, nil
	case albumID:
		from, err := strconv.Atoi(cursor)
		if cursor == "" {
			from, err = 0, nil
		}
		if err != nil || from < 0 || from > len(notes) {
			return adapter.Page{}, fmt.Errorf("the cursor %q is not one this adapter gave", cursor)
		}
		to := min(from+pageSize, len(notes))
		page := adapter.Page{}
		for _, n := range notes[from:to] {
			page.Items = append(page.Items, track(n))
		}
		if to < len(notes) {
			page.Next = strconv.Itoa(to)
		}
		return page, nil
	}
	return adapter.Page{}, adapter.ErrNotFound
}

// Lyrics are synced: each line starts at its start_ms.
func (t *tones) Lyrics(_ context.Context, member, id string) (adapter.Lyrics, error) {
	if err := t.ready(member); err != nil {
		return adapter.Lyrics{}, err
	}
	n, ok := find(id)
	if !ok {
		return adapter.Lyrics{}, adapter.ErrNotFound
	}
	return adapter.Lyrics{Synced: true, Lines: []adapter.Line{
		{StartMs: 0, Words: n.name},
		{StartMs: trackMs / 2, Words: fmt.Sprintf("%g hertz", n.hz)},
	}}, nil
}

// Continue picks the note after the last one played, wrapping around.
func (t *tones) Continue(_ context.Context, member string, played []string) ([]adapter.Item, error) {
	if err := t.ready(member); err != nil {
		return nil, err
	}
	next := 0
	if len(played) > 0 {
		for i, n := range notes {
			if n.id == played[len(played)-1] {
				next = (i + 1) % len(notes)
			}
		}
	}
	return []adapter.Item{track(notes[next])}, nil
}

// Play writes the note's sine wave from startMs to the end. With pace
// "reader" in adapter.json, it writes as fast as the server reads. It stops
// when ctx ends, which is how the server stops a track early.
func (t *tones) Play(ctx context.Context, member, id string, startMs int64, out adapter.PCM) error {
	n, ok := find(id)
	if !ok {
		return adapter.ErrNotFound
	}
	if err := t.ready(member); err != nil {
		return err
	}
	out.SetRate(sampleRate)
	return playNote(ctx, n, startMs, out)
}

// PlaySequence writes one note after another without a gap: the first from
// startMs, then each the server asks for. When it has asked for none yet, the
// note playing ends and the next one waits.
func (t *tones) PlaySequence(ctx context.Context, member, id string, startMs int64, next <-chan string, out adapter.SequencePCM) error {
	if err := t.ready(member); err != nil {
		return err
	}
	out.SetRate(sampleRate)
	for ; ; startMs = 0 {
		n, ok := find(id)
		if !ok {
			return adapter.ErrNotFound
		}
		if err := out.Begin(id); err != nil {
			return err
		}
		if err := playNote(ctx, n, startMs, out); err != nil {
			return err
		}
		select {
		case id = <-next:
			continue
		default:
		}
		if err := out.End(); err != nil {
			return err
		}
		select {
		case id = <-next:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func playNote(ctx context.Context, n note, startMs int64, out adapter.PCM) error {
	const chunk = sampleRate / 10 // frames per write: a tenth of a second
	buf := make([]byte, chunk*8)  // two float32 samples per frame
	end := int64(trackMs) * sampleRate / 1000
	for frame := max(startMs, 0) * sampleRate / 1000; frame < end; {
		if err := ctx.Err(); err != nil {
			return err
		}
		frames := min(chunk, end-frame)
		for i := range frames {
			v := float32(0.2 * math.Sin(2*math.Pi*n.hz*float64(frame+i)/sampleRate))
			binary.LittleEndian.PutUint32(buf[i*8:], math.Float32bits(v))
			binary.LittleEndian.PutUint32(buf[i*8+4:], math.Float32bits(v))
		}
		if _, err := out.Write(buf[:frames*8]); err != nil {
			return err
		}
		frame += frames
	}
	return nil
}
