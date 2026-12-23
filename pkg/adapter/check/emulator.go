package check

import (
	"compress/flate"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"pixelbrite.site/adapter"
)

// frontend is a C program that plays a game with a libretro core as the game
// host does, for the sessions below.
//
//go:embed frontend/frontend.c
var frontend []byte

const (
	// maxSave is the most that a game's save can hold, and maxPacked what the
	// game host makes of it.
	maxSave   = 64 << 20
	maxPacked = 8 << 20
	// maxStateTime is what a state can take to make when one is made every frame.
	maxStateTime = 4 * time.Millisecond
)

// The libretro devices a core reads, as bits of what the frontend counts.
const (
	devicePad     = 1
	devicePointer = 6
	deviceMask    = 0xFF
)

// session is what the core did while the frontend ran it once.
type session struct {
	library, version string
	extensions       []string
	options          map[string][]string
	graphics         string // what it wants to draw with, unless that's the CPU
	opened           bool
	runs             []gameRun
	saves            []savedMemory
	states           []madeState
	restored         []bool
	shutDown         bool
}

// gameRun is a stretch of frames.
type gameRun struct {
	frames          int
	seconds         float64
	width, height   int
	pictures        int    // how many differed from the one before
	colorful        int    // whether one had more than a color
	picture         string // the last one
	movie           string // all of them
	samples         int
	sound           string
	loud            [4]float64 // of each quarter
	fps, sampleRate float64
	asked           [4]uint // the devices it read of each player
}

type savedMemory struct{ size, used, before, same int }

type madeState struct {
	made, size int
	seconds    float64
}

// emulator checks a package that brings one: what its core says of itself,
// and with a game the picture, sound, controls, save and states.
func (c *checker) emulator(dir, work string) {
	e := c.manifest.Emulator
	c.carried("cores", dir, e.Cores)
	support := filepath.Join(work, "support") // the core may write here, so it gets a copy
	if err := os.Mkdir(support, 0o700); err != nil {
		c.fail("core", "%v", err)
		return
	}
	if e.Support != "" {
		if err := os.CopyFS(support, os.DirFS(filepath.Join(dir, filepath.FromSlash(e.Support)))); err != nil {
			c.fail("support", "the folder %s can't be read: %v", e.Support, err)
		}
	}
	core, err := c.manifest.Core(dir)
	if err != nil {
		c.skip("core", "%v", err)
		return
	}
	program, err := buildFrontend(c.ctx, work)
	if err != nil {
		c.skip("core", "%v", err)
		return
	}
	arguments := []string{core, support}
	for _, name := range slices.Sorted(maps.Keys(e.Options)) {
		arguments = append(arguments, "-o", name+"="+e.Options[name])
	}
	if e.Controller > 0 {
		arguments = append(arguments, "-d", fmt.Sprint(e.Controller))
	}
	if x, y, ok := touched(e.Screens); ok {
		arguments = append(arguments, "-p", fmt.Sprintf("%g,%g", x, y))
	}
	play := func(save string, steps ...string) (session, error) {
		all := slices.Clone(arguments)
		if c.opts.Game != "" {
			if err := os.MkdirAll(save, 0o700); err != nil {
				return session{}, err
			}
			all = append(append(all, c.opts.Game, save), steps...)
		}
		return c.session(program, all)
	}

	save, state := filepath.Join(work, "save"), filepath.Join(work, "state")
	steps := []string{"idle:120", "play:600", "saved"}
	if e.States != "" {
		steps = append(steps, "state:"+state, "play:120", "restore:"+state, "play:120", "restore:"+state, "idle:120", "cost:60")
	}
	first, err := play(save, steps...)
	if first.library != "" {
		c.core(first)
	}
	if !first.opened && first.graphics != "" { // it asked for a graphics card first, so what followed says nothing
		c.skip("play", "the core draws with %s, which this check has not; play the game on a server", first.graphics)
		return
	}
	if err != nil {
		c.fail("core", "%v", err)
		return
	}
	if c.opts.Game == "" {
		c.skip("play", "no game to play; name one with -game")
		return
	}
	if first.shutDown {
		c.fail("play", "the core asked to be shut down, which ends the game for the player")
	}
	if !c.game(first.runs[1]) {
		return
	}
	if first.graphics != "" {
		c.skip("graphics", "the core asked for %s, which this check has not, and drew with the CPU instead", first.graphics)
	}
	files, packed := filesIn(save)
	again, err := play(save, "idle:60", "saved")
	if err != nil {
		c.fail("saves", "starting the game again: %v", err)
		return
	}
	after, _ := filesIn(save)
	c.saves(first.saves[0], again.saves[0], files, after, packed)

	switch {
	case e.States == "" && len(first.states) == 0:
		c.skip("states", "adapter.json names no states")
		return
	case first.states[0].made == 0:
		c.fail("states", "the core made none, though adapter.json names them")
		return
	}
	resumed, err := play(filepath.Join(work, "resumed"), "restore:"+state, "play:120")
	if err != nil {
		c.fail("states", "restoring one in a new session: %v", err)
		return
	}
	c.states(first, resumed)
}

// touched is the middle of the screen that a player touches, as a point of
// the whole picture from -1 to 1.
func touched(screens []adapter.Screen) (x, y float64, ok bool) {
	width, height := extent(screens)
	for _, s := range screens {
		if s.Touch {
			return (float64(s.X)+float64(s.Width)/2)/float64(width)*2 - 1, (float64(s.Y)+float64(s.Height)/2)/float64(height)*2 - 1, true
		}
	}
	return 0, 0, false
}

// extent is the size of the picture that screens are in.
func extent(screens []adapter.Screen) (width, height int) {
	for _, s := range screens {
		width, height = max(width, s.X+s.Width), max(height, s.Y+s.Height)
	}
	return width, height
}

// buildFrontend compiles the frontend with the C compiler that whoever builds
// a core has.
func buildFrontend(ctx context.Context, work string) (string, error) {
	compiler, err := exec.LookPath("cc")
	if err != nil {
		return "", errors.New("running the core needs a C compiler, and there is no cc here")
	}
	source, program := filepath.Join(work, "frontend.c"), filepath.Join(work, "frontend")
	if err := os.WriteFile(source, frontend, 0o600); err != nil {
		return "", err
	}
	arguments := []string{"-O2", "-o", program, source, "-lm"}
	switch {
	case runtime.GOOS != "darwin":
		arguments = append(arguments, "-ldl")
	case runtime.GOARCH == "amd64":
		arguments = append(arguments, "-arch", "x86_64")
	}
	if out, err := exec.CommandContext(ctx, compiler, arguments...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("cc could not build the program that runs the core: %w\n%s", err, out)
	}
	return program, nil
}

// session runs the frontend once.
func (c *checker) session(program string, arguments []string) (session, error) {
	ctx, cancel := context.WithTimeout(c.ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, arguments...)
	cmd.Stderr = c.opts.Stderr
	out, failure := cmd.Output()
	if ctx.Err() != nil {
		failure = errors.New("the core took longer than 5 minutes")
	}
	s := session{options: map[string][]string{}}
	where, closed := "while it was opened", false
	for line := range strings.Lines(string(out)) {
		word, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		fields := strings.Split(rest, "\t")
		switch word {
		case "broken":
			return s, fmt.Errorf("the core can't be loaded: %s", rest)
		case "missing":
			return s, fmt.Errorf("the core has no %s, which the game host calls", rest)
		case "core":
			s.library, s.version = fields[0], fields[1]
			s.extensions = strings.Split(strings.ToLower(fields[2]), "|")
			if fields[3] != "1" {
				return s, fmt.Errorf("the core speaks version %s of libretro, and the game host version 1", fields[3])
			}
			where = "before it had a game"
		case "option":
			s.options[fields[0]] = strings.Split(fields[1], "|")
		case "gpu":
			s.graphics = graphics(fields)
		case "refused":
			if rest == "" {
				rest = "it logged no error to say why"
			}
			return s, fmt.Errorf("the core did not open the game: %s", strings.TrimSpace(rest))
		case "opened":
			s.opened, where = true, "in the game's first frames"
		case "ran":
			s.runs = append(s.runs, parseRun(rest))
			where = "while the game ran"
		case "saved":
			var m savedMemory
			_, _ = fmt.Sscan(rest, &m.size, &m.used, &m.before, &m.same)
			s.saves = append(s.saves, m)
		case "state":
			var m madeState
			_, _ = fmt.Sscan(rest, &m.made, &m.size, &m.seconds)
			s.states = append(s.states, m)
			where = "after it made a state"
		case "restored":
			s.restored = append(s.restored, rest == "1")
			where = "after it restored a state"
		case "shutdown":
			s.shutDown = true
		case "closed":
			closed = true
		}
	}
	switch exit := (*exec.ExitError)(nil); {
	case errors.As(failure, &exit) && !exit.Exited():
		return s, fmt.Errorf("the core crashed %s (%w)", where, failure)
	case failure != nil && exit == nil:
		return s, failure
	case !closed:
		return s, fmt.Errorf("the core ended its process %s", where)
	}
	return s, nil
}

func parseRun(line string) gameRun {
	var r gameRun
	_, _ = fmt.Sscanf(strings.ReplaceAll(line, "\t", " "), "%d %g %d %d %d %d %s %s %d %s %g %g %g %g %g %g %x %x %x %x",
		&r.frames, &r.seconds, &r.width, &r.height, &r.pictures, &r.colorful, &r.picture, &r.movie, &r.samples, &r.sound,
		&r.loud[0], &r.loud[1], &r.loud[2], &r.loud[3], &r.fps, &r.sampleRate, &r.asked[0], &r.asked[1], &r.asked[2], &r.asked[3])
	return r
}

// graphics names the kind of drawing a core asked for: a libretro context
// type and version.
func graphics(fields []string) string {
	names := map[string]string{"1": "OpenGL", "3": "OpenGL " + fields[1] + "." + fields[2], "6": "Vulkan"}
	if name := names[fields[0]]; name != "" {
		return name
	}
	return "graphics that no game host has"
}

// core checks what the core says of itself against the manifest.
func (c *checker) core(s session) {
	e := c.manifest.Emulator
	var refused []string
	for _, extension := range e.Extensions() {
		if !slices.Contains(s.extensions, extension) {
			refused = append(refused, extension)
		}
	}
	if len(refused) > 0 {
		c.fail("core", "%s opens %s, and not %s; name those it opens in files", s.library,
			strings.Join(s.extensions, ", "), strings.Join(refused, ", "))
	} else {
		c.ok("core", "%s %s, which opens %s", s.library, s.version, strings.Join(s.extensions, ", "))
	}
	for _, name := range slices.Sorted(maps.Keys(e.Options)) {
		values, known := s.options[name]
		if !known {
			c.fail("options", "the core has no option %s", name)
		} else if !slices.Contains(values, e.Options[name]) {
			c.fail("options", "%s can't be %q; it takes %s", name, e.Options[name], strings.Join(values, ", "))
		}
	}
}

// game judges ten seconds of a game with its buttons pressed, and says
// whether there is a game to judge the rest by.
func (c *checker) game(r gameRun) bool {
	e := c.manifest.Emulator
	switch {
	case r.pictures == 0:
		c.fail("picture", "the core drew none in 12 seconds")
		return false
	case r.colorful == 0:
		c.fail("picture", "the core drew a single color for 12 seconds, so the game did not start")
		return false
	case r.fps <= 0:
		c.fail("picture", "the core gives no frames a second")
		return false
	}
	c.ok("picture", "%d by %d, %.2f times a second", r.width, r.height, r.fps)
	if width, height := extent(e.Screens); width > 0 {
		if said, drawn := float64(width)/float64(height), float64(r.width)/float64(r.height); math.Abs(said/drawn-1) > 0.01 {
			c.fail("screens", "they reach %d by %d, which is not the shape of the %d by %d picture they are in", width, height, r.width, r.height)
		} else {
			c.ok("screens", "%d in the picture", len(e.Screens))
		}
	}

	seconds := float64(r.frames) / r.fps
	if given := float64(r.samples) / seconds; math.Abs(given-r.sampleRate) > r.sampleRate/50 {
		c.fail("sound", "the core gives %.0f samples a second and says it is %.0f", given, r.sampleRate)
	} else if slices.Max(r.loud[:]) < 1 {
		c.skip("sound", "the game was silent for 10 seconds")
	} else {
		c.ok("sound", "%.0f samples a second", r.sampleRate)
	}

	pad := uint(devicePad)
	if e.Controller > 0 {
		pad = uint(e.Controller) & deviceMask
	}
	read := 0
	for read < len(r.asked) && r.asked[read]&(1<<pad) != 0 {
		read++
	}
	players := max(1, e.Players)
	switch _, _, touch := touched(e.Screens); {
	case read == 0:
		c.fail("controls", "the core never read the first player's controller")
	case touch && r.asked[0]&(1<<devicePointer) == 0:
		c.fail("controls", "the core never read RETRO_DEVICE_POINTER, which is how the touch screen reaches it")
	case read < players:
		c.skip("controls", "the core read %d of %d controllers in this game", read, players)
	default:
		c.ok("controls", "read for %d of %d players", players, players)
	}

	if speed := seconds / r.seconds; speed < 1 {
		c.fail("speed", "the game ran at %.1f times its speed on this computer", speed)
	} else {
		c.ok("speed", "%.0f times as fast as the console", speed)
	}
	return true
}

// saves compares what a game kept in its first session with what it had a
// second into its next: its memory, and the files of its save folder.
func (c *checker) saves(first, again savedMemory, before, after map[string]int64, packed int64) {
	var bytes, files int64
	for name, size := range before {
		bytes += size
		if strings.HasPrefix(name, "files"+string(filepath.Separator)) {
			files += size
		}
		if after[name] == 0 && size > 0 {
			c.fail("saves", "%s was gone when the game had started again", name)
			return
		}
	}
	switch {
	case first.used == 0 && files == 0:
		c.skip("saves", "the game saved nothing, so play one that does")
	case bytes > maxSave || packed > maxPacked:
		c.fail("saves", "the save is %d MB, and %d once compressed; the game host keeps up to %d, and %d", bytes>>20, packed>>20, maxSave>>20, maxPacked>>20)
	case again.size != first.size:
		c.fail("saves", "the core gave %d bytes of save memory and %d when the game started again", first.size, again.size)
	case first.used != 0 && again.same < again.size*9/10:
		c.fail("saves", "%d of %d bytes were gone a second after the save was put back, so the core replaced them", again.size-again.same, again.size)
	case files == 0:
		c.ok("saves", "%d bytes of memory came back when the game started again", first.size)
	default:
		c.ok("saves", "%d bytes of memory and %d of files came back when the game started again", first.size, files)
	}
}

// states compares two seconds of play after a state with the same two seconds
// after restoring it, in its own session and in a new one.
func (c *checker) states(first, resumed session) {
	made, next := first.states[0], first.runs[2]
	if !first.restored[0] || !first.restored[1] || !resumed.restored[0] {
		c.fail("states", "the core refused its own state")
		return
	}
	if differs := unlike(next, first.runs[3]); differs != "" {
		c.fail("states", "after restoring one, the same buttons gave %s", differs)
		return
	}
	if differs := unlike(next, resumed.runs[0]); differs != "" {
		c.fail("states", "after restoring one in a new session, the same buttons gave %s", differs)
		return
	}
	c.ok("states", "%d KB; play went on from one just as it did before, also in a new session", (made.size+1023)>>10)
	if idle := first.runs[4]; unlike(next, idle) == "" && next.movie == idle.movie {
		c.skip("reaction", "the game did the same with buttons pressed as without; play one that needs them")
	} else {
		c.ok("reaction", "the game follows the buttons")
	}
	if !c.manifest.Emulator.Rewind {
		return
	}
	took := time.Duration(first.states[1].seconds * float64(time.Second))
	if took > maxStateTime {
		c.fail("rewind", "a state takes %v to make, and one is made every frame", took.Round(100*time.Microsecond))
	} else {
		c.ok("rewind", "a state takes %v to make", took.Round(time.Microsecond))
	}
}

// unlike says how two runs with the same buttons differ: in the last picture,
// or in how loud a quarter was by more than a twentieth. An emulator may leave
// out of its states what nobody sees or hears.
func unlike(a, b gameRun) string {
	if a.picture != b.picture || a.width != b.width || a.height != b.height {
		return "another picture"
	}
	if a.sound == b.sound {
		return ""
	}
	for i := range a.loud {
		if math.Abs(a.loud[i]-b.loud[i]) > max(8, max(a.loud[i], b.loud[i])/20) {
			return "other sound"
		}
	}
	return ""
}

// filesIn lists the files under dir by their path in it, with their sizes, and
// says how much they are once compressed.
func filesIn(dir string) (files map[string]int64, packed int64) {
	files = map[string]int64{}
	var compressed counter
	into, _ := flate.NewWriter(&compressed, flate.DefaultCompression)
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return nil
		}
		if file, err := os.Open(path); err == nil {
			defer file.Close()
			name, _ := filepath.Rel(dir, path)
			files[name], _ = io.Copy(into, file)
		}
		return nil
	})
	_ = into.Close()
	return files, int64(compressed)
}

// counter counts the bytes written to it.
type counter int64

func (c *counter) Write(b []byte) (int, error) {
	*c += counter(len(b))
	return len(b), nil
}
