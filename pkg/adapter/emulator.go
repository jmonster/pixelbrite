package adapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
)

// Emulator is a libretro core that plays the games of one or more consoles. A
// server's game host runs it: it shows the picture, plays the sound, reads the
// controllers and keeps the saves, for each game in a process of its own.
type Emulator struct {
	// Systems are the consoles whose games it plays, by the IDs in Systems.
	Systems []string `json:"systems"`
	// Files are the extensions it opens, in lower case and without the dot.
	// Without them it opens those of its Systems.
	Files []string `json:"files,omitempty"`
	// Cores maps each supported platform, such as darwin-arm64, to the core's
	// slash-separated path inside the package.
	Cores map[string]string `json:"cores"`
	// States names the form of the core's save states: a core restores only
	// those made under the same name. Without a name it has none.
	States string `json:"states,omitempty"`
	// Rewind says that the core's states are small and quick enough to make one
	// every frame, which lets a player go back.
	Rewind bool `json:"rewind,omitempty"`
	// Support is the folder in the package that the core gets as its system
	// directory.
	Support string `json:"support,omitempty"`
	// Options are the core's own options, by name, where the default isn't
	// what's wanted.
	Options map[string]string `json:"options,omitempty"`
	// Screens is where the console's screens are in the picture the core draws,
	// for a console with more than one.
	Screens []Screen `json:"screens,omitempty"`
	// Players is how many controllers it reads. Without a number that's one.
	Players int `json:"players,omitempty"`
	// Controller is the libretro device each player holds, for a core that
	// doesn't take the standard one, the RetroPad.
	Controller int `json:"controller,omitempty"`
	// Simultaneous is how many of its games a server can run at once, until the
	// owner chooses another number. Without one that's one.
	Simultaneous int `json:"simultaneous,omitempty"`
}

// Screen is a place in the picture a core draws, in its pixels.
type Screen struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
	// Touch says that a player points at this one.
	Touch bool `json:"touch,omitzero"`
}

const (
	// maxPlayers is how many controllers a game host reads.
	maxPlayers = 4
	// maxSimultaneous is the most games of one kind a game host runs at once.
	maxSimultaneous = 8
	// maxPicture is the widest and tallest picture a core draws.
	maxPicture = 8192
)

var (
	filePattern   = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	statesPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// UnmarshalJSON refuses a field it doesn't know, since a package that asks
// for one must not seem to get it.
func (e *Emulator) UnmarshalJSON(b []byte) error {
	type fields Emulator
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode((*fields)(e)); err != nil {
		return fmt.Errorf("emulator: %w", err)
	}
	return nil
}

// Opens says whether the core opens a game file with this name.
func (e Emulator) Opens(name string) bool {
	return slices.Contains(e.Extensions(), fileExtension(name))
}

// Extensions are the extensions the core opens: its own Files, or those of its
// Systems.
func (e Emulator) Extensions() []string {
	if len(e.Files) > 0 {
		return e.Files
	}
	var files []string
	for _, id := range e.Systems {
		system, _ := SystemByID(id)
		files = append(files, system.Files...)
	}
	slices.Sort(files)
	return slices.Compact(files)
}

// Core returns the path of the core for this platform inside dir, or an error
// saying the package has none.
func (m Manifest) Core(dir string) (string, error) {
	rel, ok := m.Emulator.Cores[Platform()]
	if !ok {
		return "", fmt.Errorf("%s has no emulator for %s", m.Name, Platform())
	}
	clean, err := programPath(rel)
	if err != nil {
		return "", err
	}
	// A bare file name would be looked for among the system's libraries.
	file, err := filepath.Abs(filepath.Join(dir, filepath.FromSlash(clean)))
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s's emulator for %s is missing", m.Name, Platform())
	}
	return file, nil
}

func (m Manifest) validateEmulator() (errs []error) {
	e := *m.Emulator
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf("emulator "+format, args...)) }
	if len(m.Capabilities) > 0 || m.Live != nil || len(m.Programs) > 0 || len(m.Requires) > 0 {
		errs = append(errs, errors.New("an emulator has no capabilities, live section, programs or requirements"))
	}
	if len(e.Systems) == 0 {
		bad("systems is empty")
	}
	for i, id := range e.Systems {
		if _, known := SystemByID(id); !known {
			bad("system %q is not one Pixel Brite knows", id)
		} else if slices.Contains(e.Systems[:i], id) {
			bad("system %q is listed twice", id)
		}
	}
	for _, file := range e.Files {
		if !filePattern.MatchString(file) {
			bad("file %q is not an extension in lower case without its dot", file)
		}
	}
	if len(e.Cores) == 0 {
		bad("cores is empty")
	}
	for _, platform := range sortedKeys(e.Cores) {
		if _, err := programPath(e.Cores[platform]); err != nil {
			bad("core for %s: %w", platform, err)
		}
	}
	if e.States != "" && !statesPattern.MatchString(e.States) {
		bad("states %q is not up to 64 letters, digits, dots, hyphens and underscores", e.States)
	}
	if e.Rewind && e.States == "" {
		bad("rewind needs states")
	}
	if e.Support != "" {
		if _, err := programPath(e.Support); err != nil {
			bad("support: %w", err)
		}
	}
	touch := 0
	for i, s := range e.Screens {
		if s.X < 0 || s.Y < 0 || s.Width < 1 || s.Height < 1 || s.X+s.Width > maxPicture || s.Y+s.Height > maxPicture {
			bad("screen %d is not a place in a picture of up to %d by %d pixels", i+1, maxPicture, maxPicture)
		}
		if s.Touch {
			touch++
		}
	}
	if touch > 1 {
		bad("screens has more than one to touch")
	}
	if e.Players < 0 || e.Players > maxPlayers {
		bad("players is not between 1 and %d", maxPlayers)
	}
	if e.Controller < 0 {
		bad("controller is negative")
	}
	if e.Simultaneous < 0 || e.Simultaneous > maxSimultaneous {
		bad("simultaneous is not between 1 and %d", maxSimultaneous)
	}
	return errs
}
