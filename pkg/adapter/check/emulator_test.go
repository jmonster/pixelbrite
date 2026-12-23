package check

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"pixelbrite.site/adapter"
)

// testCore is a console that shows a dot the d-pad moves, plays a tone and
// counts its frames in its save memory. Each FAULT is a mistake a core makes.
const testCore = `
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <string.h>
#define NONE 0
#define TOUCHES 1
#define REFUSES 2
#define CRASHES 3
#define BLANK 4
#define SLOW_SOUND 5
#define REPLACES 6
#define FORGETS 7
typedef bool (*environment_t)(unsigned, void *);
struct info { const char *name, *version, *extensions; bool full_path, block; };
struct av { unsigned width, height, max_width, max_height; float aspect; double fps, rate; };
struct variable { const char *key, *value; };
static environment_t environment;
static void (*video)(const void *, unsigned, unsigned, size_t);
static size_t (*audio)(const int16_t *, size_t);
static int16_t (*input)(unsigned, unsigned, unsigned, unsigned);
static struct { uint32_t frame, x; } console;
static uint8_t saved[64];
static uint16_t picture[64][64];
unsigned retro_api_version(void) { return 1; }
void retro_get_system_info(struct info *i) { *i = (struct info){"Test", "2", "TST", false, false}; }
void retro_get_system_av_info(struct av *a) { *a = (struct av){64, 64, 64, 64, 1, 60, 48000}; }
void retro_set_environment(environment_t e) {
    static struct variable v[] = {{"test_speed", "Speed; slow|fast"}, {0}};
    environment = e;
    e(16, v);
}
void retro_set_video_refresh(void *f) { video = f; }
void retro_set_audio_sample(void *f) {}
void retro_set_audio_sample_batch(void *f) { audio = f; }
void retro_set_input_poll(void *f) {}
void retro_set_input_state(void *f) { input = f; }
void retro_set_controller_port_device(unsigned p, unsigned d) {}
void retro_init(void) {}
void retro_deinit(void) {}
void retro_reset(void) {}
void retro_unload_game(void) {}
bool retro_load_game(const void *g) {
    int format = 2;
#if FAULT == REFUSES
    struct { void (*log)(int, const char *, ...); } l;
    environment(27, &l);
    l.log(3, "No firmware\n");
    return false;
#endif
    return environment(10, &format);
}
void retro_run(void) {
    int16_t tone[800][2];
#if FAULT == CRASHES
    if (console.frame == 30) *(volatile int *)0 = 0;
#endif
    console.x += input(0, 1, 0, 7);
#if FAULT == TOUCHES
    console.x += input(0, 6, 0, 2);
#endif
    memset(picture, 0, sizeof(picture));
#if FAULT != BLANK
    picture[console.frame++ / 64 % 64][console.x % 64] = 0xFFFF;
#endif
#if FAULT == FORGETS
    static uint32_t hidden;
    picture[63][hidden++ % 64] = 0xFFFF;
#endif
    for (int i = 0; i < 800; i++) tone[i][0] = tone[i][1] = i % 100 < 50 ? 9000 : -9000;
    audio(tone[0], FAULT == SLOW_SOUND ? 700 : 800);
    if (!saved[0]) saved[0] = 1, saved[1]++;
#if FAULT == REPLACES
    if (console.frame == 1) for (int i = 0; i < 64; i++) saved[i] = saved[i] * 3 + i + 7;
#endif
    video(picture, 64, 64, 128);
}
void *retro_get_memory_data(unsigned t) { return t ? NULL : saved; }
size_t retro_get_memory_size(unsigned t) { return t ? 0 : sizeof(saved); }
size_t retro_serialize_size(void) { return sizeof(console); }
bool retro_serialize(void *d, size_t s) { memcpy(d, &console, sizeof(console)); return true; }
bool retro_unserialize(const void *d, size_t s) { memcpy(&console, d, sizeof(console)); return true; }
`

func TestCheckPlaysAGameWithAnEmulatorAndFindsItsMistakes(t *testing.T) {
	compiler, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	good := adapter.Emulator{Systems: []string{"gb"}, Files: []string{"tst"}, States: "1", Rewind: true, Options: map[string]string{"test_speed": "fast"}}
	change := func(edit func(*adapter.Emulator)) adapter.Emulator {
		e := good
		edit(&e)
		return e
	}
	touch := change(func(e *adapter.Emulator) { e.Screens = []adapter.Screen{{Width: 1, Height: 1, Touch: true}} })
	for _, test := range []struct {
		name, fault string
		emulator    adapter.Emulator
		fails       string // the check, and then a part of what it says
	}{
		{"a sound core", "NONE", good, ""},
		{"a sound core with a touch screen", "TOUCHES", touch, ""},
		{"a game it can't open", "REFUSES", good, "core: No firmware"},
		{"a crash", "CRASHES", good, "core: crashed in the game's first frames"},
		{"a black screen", "BLANK", good, "picture: single color"},
		{"too little sound", "SLOW_SOUND", good, "sound: 42000 samples"},
		{"a save it writes over", "REPLACES", good, "saves: replaced them"},
		{"a state that lacks something", "FORGETS", good, "states: another picture"},
		{"a file it doesn't open", "NONE", change(func(e *adapter.Emulator) { e.Files = []string{"tst", "zip"} }), "core: not zip"},
		{"an option it lacks", "NONE", change(func(e *adapter.Emulator) { e.Options = map[string]string{"test_sped": "fast"} }), "options: test_sped"},
		{"a value an option lacks", "NONE", change(func(e *adapter.Emulator) { e.Options = map[string]string{"test_speed": "warp"} }), "options: slow, fast"},
		{"a touch screen it doesn't read", "NONE", touch, "controls: RETRO_DEVICE_POINTER"},
		{"screens of another shape", "NONE", change(func(e *adapter.Emulator) { e.Screens = []adapter.Screen{{Width: 2, Height: 1}} }), "screens: 64 by 64"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			source, core, game := filepath.Join(dir, "core.c"), filepath.Join(dir, "core.lib"), filepath.Join(dir, "game.tst")
			test.emulator.Cores = map[string]string{adapter.Platform(): "core.lib"}
			manifest, _ := json.Marshal(adapter.Manifest{ID: "test", Name: "Test", Version: "1", Emulator: &test.emulator})
			for name, data := range map[string]string{source: testCore, game: "game", filepath.Join(dir, adapter.ManifestName): string(manifest)} {
				if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := exec.Command(compiler, "-w", "-O1", "-fPIC", "-shared", "-DFAULT="+test.fault, "-o", core, source).CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			var failed []string
			Run(t.Context(), dir, Options{Game: game}, func(f Finding) {
				t.Log(f.Outcome, f.Check, f.Message)
				if f.Outcome == Fail {
					failed = append(failed, f.Check+": "+f.Message)
				}
			})
			check, says, _ := strings.Cut(test.fails, ": ")
			if test.fails == "" && len(failed) > 0 || test.fails != "" &&
				(len(failed) != 1 || !strings.HasPrefix(failed[0], check+": ") || !strings.Contains(failed[0], says)) {
				t.Errorf("failed %q, want %q", failed, test.fails)
			}
		})
	}
}
