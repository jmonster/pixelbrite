/* Plays a game with a libretro core as Pixel Brite's game host does, but as fast as it goes and
 * without showing it, and writes what happened to stdout for the emulator check in this folder's
 * parent. Each line is a word and its values, with tabs between them.
 *
 *   frontend CORE SUPPORT [-o NAME=VALUE]... [-d DEVICE] [-p X,Y] [GAME SAVE STEP...]
 *
 * SUPPORT is the core's system directory, DEVICE what each player holds, and X,Y the point of the
 * picture that a touch presses. SAVE is a folder that keeps the game's save between runs. A STEP is
 *
 *   idle:FRAMES play:FRAMES   run the game without buttons, or with them pressed in turn
 *   saved                     say what the game keeps as its save
 *   state:FILE restore:FILE   make a save state, or go back to one, after a frame if it has to be
 *   cost:TIMES                time that many save states */
#include <dlfcn.h>
#include <math.h>
#include <stdarg.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <time.h>

/* The part of libretro.h that is used here. */
enum {
    GET_CAN_DUPE = 3, SET_MESSAGE = 6, SHUTDOWN = 7, SET_PERFORMANCE_LEVEL = 8, GET_SYSTEM_DIRECTORY = 9, SET_PIXEL_FORMAT = 10,
    SET_INPUT_DESCRIPTORS = 11, SET_HW_RENDER = 14, GET_VARIABLE = 15, SET_VARIABLES = 16, GET_VARIABLE_UPDATE = 17,
    GET_LIBRETRO_PATH = 19, GET_RUMBLE_INTERFACE = 23, GET_INPUT_DEVICE_CAPABILITIES = 24, GET_LOG_INTERFACE = 27,
    GET_CORE_ASSETS_DIRECTORY = 30, GET_SAVE_DIRECTORY = 31, SET_SYSTEM_AV_INFO = 32, SET_SUBSYSTEM_INFO = 34, SET_CONTROLLER_INFO = 35,
    SET_MEMORY_MAPS = 36, SET_GEOMETRY = 37, GET_LANGUAGE = 39, GET_AUDIO_VIDEO_ENABLE = 47, GET_FASTFORWARDING = 49,
    GET_INPUT_BITMASKS = 51, GET_CORE_OPTIONS_VERSION = 52, SET_CORE_OPTIONS = 53, SET_CORE_OPTIONS_INTL = 54,
    GET_PREFERRED_HW_RENDER = 56, GET_INPUT_MAX_USERS = 61, SET_CORE_OPTIONS_V2 = 67, SET_CORE_OPTIONS_V2_INTL = 68,
    GET_SAVESTATE_CONTEXT = 72, GET_JIT_CAPABLE = 74, GET_TARGET_SAMPLE_RATE = 81, SET_SERIALIZATION_QUIRKS = 87,
    EXPERIMENTAL = 0x10000,
};
enum { JOYPAD = 1, ANALOG = 5, POINTER = 6, ALL_BUTTONS = 256 };
enum { B = 1 << 0, START = 1 << 3, LEFT = 1 << 6, RIGHT = 1 << 7, A = 1 << 8 };
struct game { const char *path; const void *data; size_t size; const char *meta; };
struct system { const char *name, *version, *extensions; bool need_fullpath, block_extract; };
struct geometry { unsigned width, height, max_width, max_height; float aspect; };
struct av { struct geometry geometry; double fps, rate; };
struct variable { const char *key, *value; };
struct choice { const char *value, *label; };
struct option { const char *key, *title, *info; struct choice choices[128]; const char *fallback; };
struct option_v2 { const char *key, *title, *short_title, *info, *short_info, *category; struct choice choices[128]; const char *fallback; };
struct options_v2 { void *categories; struct option_v2 *options; };
struct hw_render {
    int type;
    void *reset, *framebuffer, *address;
    bool depth, stencil, bottom_left_origin;
    unsigned major, minor;
};

static struct {
    void (*init)(void), (*deinit)(void), (*run)(void), (*reset)(void), (*unload_game)(void);
    unsigned (*api_version)(void);
    void (*get_system_info)(struct system *);
    void (*get_system_av_info)(struct av *);
    void (*set_environment)(bool (*)(unsigned, void *));
    void (*set_video_refresh)(void (*)(const void *, unsigned, unsigned, size_t));
    void (*set_audio_sample)(void (*)(int16_t, int16_t));
    void (*set_audio_sample_batch)(size_t (*)(const int16_t *, size_t));
    void (*set_input_poll)(void (*)(void));
    void (*set_input_state)(int16_t (*)(unsigned, unsigned, unsigned, unsigned));
    void (*set_controller_port_device)(unsigned, unsigned);
    bool (*load_game)(const struct game *);
    void *(*get_memory_data)(unsigned);
    size_t (*get_memory_size)(unsigned);
    size_t (*serialize_size)(void);
    bool (*serialize)(void *, size_t);
    bool (*unserialize)(const void *, size_t);
} core;

static const char *core_path, *support, *save;
static char files[4096], complaint[1024];
static struct { const char *key, *value; } options[1024];
static int option_count, pixel_format, frame, frames;
static bool pressing;
static unsigned device = JOYPAD, asked[4];
static double touch_x, touch_y;
static struct av av;
static struct { uint64_t hash, all; unsigned width, height, count; bool colorful; } picture;
static struct { uint64_t hash; unsigned long long count; double loud[4]; unsigned long long heard[4]; } sound;

static uint64_t mix(uint64_t hash, uint64_t value) { return (hash ^ value) * 1099511628211u; }

static const char *option(const char *key)
{
    for (int i = 0; i < option_count; i++) if (!strcmp(options[i].key, key)) return options[i].value;
    return NULL;
}

static void set_option(const char *key, const char *value)
{
    if (!value || option(key) || option_count == sizeof(options) / sizeof(*options)) return;
    options[option_count].key = strdup(key);
    options[option_count++].value = strdup(value);
}

static void offer(const char *key, const struct choice *choices, const char *fallback)
{
    printf("option\t%s\t", key);
    for (int i = 0; i < 128 && choices[i].value; i++) printf("%s%s", i ? "|" : "", choices[i].value);
    printf("\n");
    set_option(key, fallback ? fallback : choices[0].value);
}

static void log_line(int level, const char *format, ...)
{
    char line[1024];
    va_list values;
    va_start(values, format);
    vsnprintf(line, sizeof(line), format, values);
    va_end(values);
    fputs(line, stderr);
    if (level < 3) return;
    for (char *c = line; *c; c++) if (*c == '\n' || *c == '\t') *c = ' ';
    strcpy(complaint, line);
}

static bool set_rumble(unsigned port, unsigned motor, uint16_t strength)
{
    (void)strength;
    return port < 4 && motor < 2;
}

static bool environment(unsigned command, void *data)
{
    switch (command & ~EXPERIMENTAL) {
    case GET_CAN_DUPE: case GET_JIT_CAPABLE: *(bool *)data = true; return true;
    case GET_VARIABLE_UPDATE: case GET_FASTFORWARDING: *(bool *)data = false; return true;
    case SET_MESSAGE: fprintf(stderr, "%s\n", *(const char **)data); return true;
    case SHUTDOWN: printf("shutdown\n"); return true;
    case GET_SYSTEM_DIRECTORY: case GET_CORE_ASSETS_DIRECTORY: *(const char **)data = support; return true;
    case GET_SAVE_DIRECTORY: *(const char **)data = files; return true;
    case GET_LIBRETRO_PATH: *(const char **)data = core_path; return true;
    case SET_PIXEL_FORMAT: pixel_format = *(int *)data; return pixel_format >= 0 && pixel_format <= 2;
    case SET_HW_RENDER: {
        const struct hw_render *hw = data;
        printf("gpu\t%d\t%u\t%u\n", hw->type, hw->major, hw->minor);
        return false;
    }
    case GET_VARIABLE: {
        struct variable *variable = data;
        variable->value = variable->key ? option(variable->key) : NULL;
        return variable->value != NULL;
    }
    case SET_VARIABLES:
        for (const struct variable *v = data; v && v->key; v++) {
            const char *choices = v->value ? strstr(v->value, "; ") : NULL;
            if (!choices) continue;
            char first[256] = "";
            snprintf(first, sizeof(first), "%.*s", (int)strcspn(choices + 2, "|"), choices + 2);
            printf("option\t%s\t%s\n", v->key, choices + 2);
            set_option(v->key, first);
        }
        return true;
    case SET_CORE_OPTIONS: case SET_CORE_OPTIONS_INTL:
        for (const struct option *o = (command & ~EXPERIMENTAL) == SET_CORE_OPTIONS ? data : *(void **)data; o && o->key; o++)
            offer(o->key, o->choices, o->fallback);
        return true;
    case SET_CORE_OPTIONS_V2: case SET_CORE_OPTIONS_V2_INTL: {
        const struct options_v2 *all = (command & ~EXPERIMENTAL) == SET_CORE_OPTIONS_V2 ? data : *(void **)data;
        for (const struct option_v2 *o = all ? all->options : NULL; o && o->key; o++) offer(o->key, o->choices, o->fallback);
        return true;
    }
    case GET_RUMBLE_INTERFACE: *(bool (**)(unsigned, unsigned, uint16_t))data = set_rumble; return true;
    case GET_INPUT_DEVICE_CAPABILITIES: *(uint64_t *)data = 1 << JOYPAD | 1 << ANALOG | 1 << POINTER; return true;
    case GET_LOG_INTERFACE: *(void (**)(int, const char *, ...))data = log_line; return true;
    case SET_SYSTEM_AV_INFO: av = *(struct av *)data; return true;
    case SET_GEOMETRY: av.geometry = *(struct geometry *)data; return true;
    case GET_LANGUAGE: case GET_PREFERRED_HW_RENDER: case GET_SAVESTATE_CONTEXT: *(unsigned *)data = 0; return true;
    case GET_AUDIO_VIDEO_ENABLE: *(int *)data = 3; return true;
    case GET_CORE_OPTIONS_VERSION: *(unsigned *)data = 2; return true;
    case GET_INPUT_MAX_USERS: *(unsigned *)data = 4; return true;
    case GET_TARGET_SAMPLE_RATE: *(unsigned *)data = 48000; return true;
    case GET_INPUT_BITMASKS: case SET_PERFORMANCE_LEVEL: case SET_INPUT_DESCRIPTORS: case SET_SUBSYSTEM_INFO:
    case SET_CONTROLLER_INFO: case SET_MEMORY_MAPS: case SET_SERIALIZATION_QUIRKS: return true;
    default: return false;
    }
}

static void video(const void *data, unsigned width, unsigned height, size_t pitch)
{
    if (!data || data == (void *)-1) return; /* the last picture again */
    uint64_t hash = mix(width, height);
    uint32_t first = 0;
    for (unsigned y = 0; y < height; y++) {
        const uint8_t *row = (const uint8_t *)data + y * pitch;
        for (unsigned x = 0; x < width; x++) {
            uint32_t pixel = pixel_format == 1 ? ((const uint32_t *)row)[x] & 0xFFFFFF : ((const uint16_t *)row)[x];
            if (!x && !y) first = pixel;
            picture.colorful |= pixel != first;
            hash = mix(hash, pixel);
        }
    }
    picture.count += !picture.count || hash != picture.hash;
    picture.hash = hash;
    picture.all = mix(picture.all, hash);
    picture.width = width;
    picture.height = height;
}

static size_t audio(const int16_t *samples, size_t count)
{
    int stretch = frames ? frame * 4 / frames : 0;
    for (size_t i = 0; i < count * 2; i++) {
        sound.hash = mix(sound.hash, (uint16_t)samples[i]);
        sound.loud[stretch] += (double)samples[i] * samples[i];
    }
    sound.heard[stretch] += count * 2;
    sound.count += count;
    return count;
}

static void sample(int16_t left, int16_t right) { audio((int16_t[]){left, right}, 1); }
static void poll(void) {}

/* Start, A, right, then B with left, ten frames each with rests between, over and over. */
static unsigned buttons(void)
{
    static const unsigned script[] = {START, 0, A, RIGHT, B | LEFT, 0};
    return pressing ? script[frame % 60 / 10] : 0;
}

static int16_t input(unsigned port, unsigned kind, unsigned index, unsigned id)
{
    unsigned held = port ? 0 : buttons();
    kind &= 0xFF;
    if (port < 4 && kind < 32) asked[port] |= 1u << kind;
    switch (kind) {
    case JOYPAD: return id == ALL_BUTTONS ? (int16_t)held : id < 16 ? held >> id & 1 : 0;
    case ANALOG:
        if (index == 2) return id < 16 && held >> id & 1 ? INT16_MAX : 0;
        return index || id ? 0 : held & RIGHT ? INT16_MAX : held & LEFT ? -INT16_MAX : 0;
    case POINTER:
        if (index || !(held & A)) return 0;
        return id == 0 ? (int16_t)(touch_x * INT16_MAX) : id == 1 ? (int16_t)(touch_y * INT16_MAX) : id <= 3;
    default: return 0;
    }
}

/* What work took since `then`: its own time if a busy computer kept it waiting, and the clock's if
 * it ran on several processors at once. */
struct moment { struct timespec clock, work; };

static struct moment now(void)
{
    struct moment moment;
    clock_gettime(CLOCK_MONOTONIC, &moment.clock);
    clock_gettime(CLOCK_PROCESS_CPUTIME_ID, &moment.work);
    return moment;
}

static double took(struct moment then)
{
    struct moment end = now();
    double clock = end.clock.tv_sec - then.clock.tv_sec + (end.clock.tv_nsec - then.clock.tv_nsec) / 1e9;
    double work = end.work.tv_sec - then.work.tv_sec + (end.work.tv_nsec - then.work.tv_nsec) / 1e9;
    return work < clock ? work : clock;
}

static void run(int count, bool pressed)
{
    struct moment began = now();
    double loud[4];
    frames = count;
    pressing = pressed;
    picture.count = 0;
    picture.all = 0;
    picture.colorful = false;
    memset(&sound, 0, sizeof(sound));
    memset(asked, 0, sizeof(asked));
    for (frame = 0; frame < frames; frame++) core.run();
    double seconds = took(began);
    for (int i = 0; i < 4; i++) loud[i] = sound.heard[i] ? sqrt(sound.loud[i] / sound.heard[i]) : 0;
    printf("ran\t%d\t%.6f\t%u\t%u\t%u\t%d\t%016llx\t%016llx\t%llu\t%016llx\t%.1f\t%.1f\t%.1f\t%.1f\t%.3f\t%.3f\t%x\t%x\t%x\t%x\n", count, seconds,
           picture.width, picture.height, picture.count, picture.colorful, (unsigned long long)picture.hash, (unsigned long long)picture.all,
           sound.count, (unsigned long long)sound.hash, loud[0], loud[1], loud[2], loud[3], av.fps, av.rate,
           asked[0], asked[1], asked[2], asked[3]);
}

static void *read_file(const char *path, size_t *size)
{
    FILE *file = fopen(path, "rb");
    if (!file) return NULL;
    fseek(file, 0, SEEK_END);
    *size = (size_t)ftell(file);
    rewind(file);
    void *data = malloc(*size + 1);
    if (fread(data, 1, *size, file) != *size) *size = 0;
    fclose(file);
    return data;
}

static bool write_file(const char *path, const void *data, size_t size)
{
    FILE *file = fopen(path, "wb");
    bool written = file && fwrite(data, 1, size, file) == size;
    return file && !fclose(file) && written;
}

/* The game's save as its memory holds it: the cartridge's, then its clock. */
static const char *memory_file(unsigned type)
{
    static char path[4096];
    snprintf(path, sizeof(path), "%s/%s", save, type ? "clock" : "memory");
    return path;
}

static size_t saved_size;
static uint8_t *saved;

static void restore_memory(void)
{
    for (unsigned type = 0; type < 2; type++) {
        size_t size = 0, held = core.get_memory_size(type);
        uint8_t *data = read_file(memory_file(type), &size), *memory = held ? core.get_memory_data(type) : NULL;
        if (data && memory) memcpy(memory, data, size < held ? size : held);
        if (type) free(data);
        else saved = data, saved_size = size;
    }
}

static void keep_memory(void)
{
    for (unsigned type = 0; type < 2; type++) {
        size_t size = core.get_memory_size(type);
        const void *memory = size ? core.get_memory_data(type) : NULL;
        if (memory && !write_file(memory_file(type), memory, size)) perror(memory_file(type));
    }
}

/* What the save memory holds, and how much of what was put back is still there. */
static void say_saved(void)
{
    size_t size = core.get_memory_size(0), same = 0;
    const uint8_t *memory = size ? core.get_memory_data(0) : NULL;
    bool used = false;
    for (size_t i = 0; memory && i < size; i++) {
        used |= memory[i] != memory[0];
        same += i < saved_size && memory[i] == saved[i];
    }
    printf("saved\t%zu\t%d\t%zu\t%zu\n", memory ? size : 0, used, saved_size, same);
}

static void step(char *step)
{
    char *value = strchr(step, ':');
    if (value) *value++ = 0;
    if (!strcmp(step, "saved")) return say_saved();
    if (!strcmp(step, "idle") || !strcmp(step, "play")) return run(atoi(value), *step == 'p');
    size_t size = core.serialize_size ? core.serialize_size() : 0;
    if (!strcmp(step, "restore")) {
        uint8_t *data = read_file(value, &size);
        bool restored = data && core.unserialize(data, size);
        if (data && !restored && !frames) {
            frames = 1;
            core.run();
            restored = core.unserialize(data, size);
        }
        printf("restored\t%d\n", restored);
        return free(data);
    }
    uint8_t *data = malloc(size + 1);
    int times = *step == 'c' ? atoi(value) : 1;
    struct moment began = now();
    bool made = size > 0;
    for (int i = 0; made && i < times; i++) made = core.serialize(data, size);
    printf("state\t%d\t%zu\t%.6f\n", made && (*step == 'c' || write_file(value, data, size)), size, took(began) / times);
    free(data);
}

int main(int count, char **arguments)
{
    setvbuf(stdout, NULL, _IOLBF, 0);
    core_path = arguments[1];
    support = arguments[2];
    int next = 3;
    for (; next + 1 < count && arguments[next][0] == '-'; next += 2) {
        char *value = arguments[next + 1];
        switch (arguments[next][1]) {
        case 'o': {
            char *end = strchr(value, '=');
            *end = 0;
            set_option(value, end + 1);
            break;
        }
        case 'd': device = (unsigned)strtoul(value, NULL, 10); break;
        case 'p': sscanf(value, "%lf,%lf", &touch_x, &touch_y); break;
        }
    }
    void *library = dlopen(core_path, RTLD_NOW | RTLD_LOCAL);
    if (!library) {
        printf("broken\t%s\n", dlerror());
        return 0;
    }
#define NEED(name) if (!(*(void **)&core.name = dlsym(library, "retro_" #name))) return printf("missing\tretro_" #name "\n"), 0
    NEED(init); NEED(deinit); NEED(run); NEED(reset); NEED(unload_game); NEED(api_version); NEED(get_system_info);
    NEED(get_system_av_info); NEED(set_environment); NEED(set_video_refresh); NEED(set_audio_sample);
    NEED(set_audio_sample_batch); NEED(set_input_poll); NEED(set_input_state); NEED(set_controller_port_device);
    NEED(load_game); NEED(get_memory_data); NEED(get_memory_size);
    *(void **)&core.serialize_size = dlsym(library, "retro_serialize_size");
    *(void **)&core.serialize = dlsym(library, "retro_serialize");
    *(void **)&core.unserialize = dlsym(library, "retro_unserialize");
    if (!core.serialize || !core.unserialize) core.serialize_size = NULL;

    struct system info = {0};
    core.get_system_info(&info);
    printf("core\t%s\t%s\t%s\t%u\t%d\n", info.name ? info.name : "", info.version ? info.version : "",
           info.extensions ? info.extensions : "", core.api_version(), core.serialize_size != NULL);
    save = next < count - 1 ? arguments[next + 1] : support;
    snprintf(files, sizeof(files), "%s/files", save);
    if (next < count) mkdir(files, 0700);
    core.set_environment(environment);
    core.set_video_refresh(video);
    core.set_audio_sample(sample);
    core.set_audio_sample_batch(audio);
    core.set_input_poll(poll);
    core.set_input_state(input);
    core.init();
    if (next < count) {
        struct game game = {.path = arguments[next]};
        if (!info.need_fullpath) game.data = read_file(game.path, &game.size);
        if (!core.load_game(&game)) {
            printf("refused\t%s\n", complaint);
            return 0;
        }
        for (unsigned port = 0; port < 4; port++) core.set_controller_port_device(port, device);
        core.get_system_av_info(&av);
        restore_memory();
        printf("opened\n");
        for (next += 2; next < count; next++) step(arguments[next]);
        keep_memory();
        core.unload_game();
    }
    core.deinit();
    dlclose(library);
    printf("closed\n");
    return 0;
}
