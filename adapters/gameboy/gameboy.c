/* A Game Boy for Pixel Brite. SameBoy emulates the console, and this file gives it to the game
 * host as a libretro core, which is all that an emulator has to be: see "Emulators" in
 * pkg/adapter/README.md.
 *
 * The host loads the core for each game into a process of its own, so there is one game here. It
 * calls retro_set_*, retro_init and retro_load_game, then retro_run once a frame until the player
 * stops, then retro_unload_game and retro_deinit. */
#include <string.h>

#include "Core/gb.h"
#include "libretro/libretro.h"

#include "boot.h"

enum { WIDTH = 160, HEIGHT = 144, SAMPLE_RATE = 48000 };

static GB_gameboy_t gb;
static uint32_t picture[WIDTH * HEIGHT];
static int16_t sound[SAMPLE_RATE / 10][2]; /* more than a frame has */
static size_t samples;

static retro_environment_t environment;
static retro_video_refresh_t show;
static retro_audio_sample_batch_t play;
static retro_input_poll_t read_controllers;
static retro_input_state_t button;
static retro_set_rumble_state_t set_rumble;

void retro_set_environment(retro_environment_t callback) { environment = callback; }
void retro_set_video_refresh(retro_video_refresh_t callback) { show = callback; }
void retro_set_audio_sample(retro_audio_sample_t callback) { (void)callback; }
void retro_set_audio_sample_batch(retro_audio_sample_batch_t callback) { play = callback; }
void retro_set_input_poll(retro_input_poll_t callback) { read_controllers = callback; }
void retro_set_input_state(retro_input_state_t callback) { button = callback; }

unsigned retro_api_version(void) { return RETRO_API_VERSION; }

void retro_get_system_info(struct retro_system_info *info)
{
    *info = (struct retro_system_info){
        .library_name = "SameBoy",
        .library_version = GB_VERSION,
        .valid_extensions = "gb|gbc",
        .need_fullpath = false, /* the host reads the game and passes it in memory */
    };
}

void retro_get_system_av_info(struct retro_system_av_info *info)
{
    *info = (struct retro_system_av_info){
        .geometry = {WIDTH, HEIGHT, WIDTH, HEIGHT, (float)WIDTH / HEIGHT},
        .timing = {GB_get_usual_frame_rate(&gb), SAMPLE_RATE},
    };
}

static uint32_t encode_color(GB_gameboy_t *console, uint8_t red, uint8_t green, uint8_t blue)
{
    (void)console;
    return (uint32_t)red << 16 | (uint32_t)green << 8 | blue;
}

static void keep_sample(GB_gameboy_t *console, GB_sample_t *sample)
{
    (void)console;
    if (samples == sizeof(sound) / sizeof(*sound)) return;
    sound[samples][0] = sample->left;
    sound[samples][1] = sample->right;
    samples++;
}

static void rumble(GB_gameboy_t *console, double strength)
{
    (void)console;
    set_rumble(0, RETRO_RUMBLE_STRONG, (uint16_t)(strength * UINT16_MAX));
}

/* The last error a core logs is the reason a player reads when its game doesn't open. */
static bool refuse(const char *reason)
{
    struct retro_log_callback log;
    if (environment(RETRO_ENVIRONMENT_GET_LOG_INTERFACE, &log)) log.log(RETRO_LOG_ERROR, "%s\n", reason);
    return false;
}

bool retro_load_game(const struct retro_game_info *game)
{
    enum retro_pixel_format format = RETRO_PIXEL_FORMAT_XRGB8888;
    struct retro_rumble_interface motors;
    if (!environment(RETRO_ENVIRONMENT_SET_PIXEL_FORMAT, &format)) return refuse("The host has no XRGB8888 pictures");
    if (!game || game->size < 0x150) return refuse("The file is too short for a Game Boy game");

    /* The cartridge says whether it was made for the Game Boy Color. */
    bool color = ((const uint8_t *)game->data)[0x143] & 0x80;
    GB_init(&gb, color ? GB_MODEL_CGB_E : GB_MODEL_DMG_B);
    if (color) GB_load_boot_rom_from_buffer(&gb, cgb_boot, sizeof(cgb_boot));
    else GB_load_boot_rom_from_buffer(&gb, dmg_boot, sizeof(dmg_boot));
    GB_set_rgb_encode_callback(&gb, encode_color);
    GB_set_pixels_output(&gb, picture);
    GB_set_sample_rate(&gb, SAMPLE_RATE);
    GB_apu_set_sample_callback(&gb, keep_sample);
    if (environment(RETRO_ENVIRONMENT_GET_RUMBLE_INTERFACE, &motors)) {
        set_rumble = motors.set_rumble_state;
        GB_set_rumble_mode(&gb, GB_RUMBLE_CARTRIDGE_ONLY);
        GB_set_rumble_callback(&gb, rumble);
    }
    GB_load_rom_from_buffer(&gb, game->data, game->size);
    return true;
}

void retro_run(void)
{
    static const struct { unsigned button; GB_key_mask_t key; } keys[] = {
        {RETRO_DEVICE_ID_JOYPAD_RIGHT, GB_KEY_RIGHT_MASK}, {RETRO_DEVICE_ID_JOYPAD_LEFT, GB_KEY_LEFT_MASK},
        {RETRO_DEVICE_ID_JOYPAD_UP, GB_KEY_UP_MASK},       {RETRO_DEVICE_ID_JOYPAD_DOWN, GB_KEY_DOWN_MASK},
        {RETRO_DEVICE_ID_JOYPAD_A, GB_KEY_A_MASK},         {RETRO_DEVICE_ID_JOYPAD_B, GB_KEY_B_MASK},
        {RETRO_DEVICE_ID_JOYPAD_START, GB_KEY_START_MASK}, {RETRO_DEVICE_ID_JOYPAD_SELECT, GB_KEY_SELECT_MASK},
    };
    GB_key_mask_t held = 0;
    read_controllers();
    for (size_t i = 0; i < sizeof(keys) / sizeof(*keys); i++)
        if (button(0, RETRO_DEVICE_JOYPAD, 0, keys[i].button)) held |= keys[i].key;
    GB_set_key_mask(&gb, held);

    samples = 0;
    GB_run_frame(&gb);
    show(picture, WIDTH, HEIGHT, WIDTH * sizeof(*picture));
    play(sound[0], samples);
}

/* The host keeps the save memory and the clock as the game's save, while it runs and when it
 * stops, and puts them back after retro_load_game. A core that keeps files instead has only to
 * write them in the save directory. Achievements read the console's own memory. */
void *retro_get_memory_data(unsigned type)
{
    switch (type) {
    case RETRO_MEMORY_SAVE_RAM: return gb.cartridge_type->has_battery ? gb.mbc_ram : NULL;
    case RETRO_MEMORY_RTC: return gb.cartridge_type->has_rtc ? GB_GET_SECTION(&gb, rtc) : NULL;
    case RETRO_MEMORY_SYSTEM_RAM: return gb.ram;
    default: return NULL;
    }
}

size_t retro_get_memory_size(unsigned type)
{
    switch (type) {
    case RETRO_MEMORY_SAVE_RAM: return gb.cartridge_type->has_battery ? gb.mbc_ram_size : 0;
    case RETRO_MEMORY_RTC: return gb.cartridge_type->has_rtc ? GB_SECTION_SIZE(rtc) : 0;
    case RETRO_MEMORY_SYSTEM_RAM: return gb.ram_size;
    default: return 0;
    }
}

/* A state has to hold everything: from it the same buttons give the same pictures and the same
 * sound, also in another process. SameBoy's own state has the console, but not how far its sound
 * output was, which would be heard, so that goes along. Raise "states" in adapter.json with any
 * change after which older ones no longer load. */
struct sound_output {
    unsigned sample_cycles;
    uint32_t cycles_since_render, sample_fraction;
    GB_band_limited_t band_limited[GB_N_CHANNELS];
    double dac_discharge[GB_N_CHANNELS];
    bool edge_triggered[GB_N_CHANNELS];
    GB_double_sample_t highpass_diff;
};

size_t retro_serialize_size(void) { return GB_get_save_state_size(&gb) + sizeof(struct sound_output); }

bool retro_serialize(void *data, size_t size)
{
    size_t console = GB_get_save_state_size(&gb);
    struct sound_output output;
    if (size < console + sizeof(output)) return false;
    GB_save_state_to_buffer(&gb, data);
    memset(&output, 0, sizeof(output));
    output.sample_cycles = gb.apu_output.sample_cycles;
    output.cycles_since_render = gb.apu_output.cycles_since_render;
    output.sample_fraction = gb.apu_output.sample_fraction;
    memcpy(output.band_limited, gb.apu_output.band_limited, sizeof(output.band_limited));
    memcpy(output.dac_discharge, gb.apu_output.dac_discharge, sizeof(output.dac_discharge));
    memcpy(output.edge_triggered, gb.apu_output.edge_triggered, sizeof(output.edge_triggered));
    output.highpass_diff = gb.apu_output.highpass_diff;
    memcpy((uint8_t *)data + console, &output, sizeof(output));
    return true;
}

bool retro_unserialize(const void *data, size_t size)
{
    struct sound_output output;
    if (size <= sizeof(output) || GB_load_state_from_buffer(&gb, data, size - sizeof(output))) return false;
    memcpy(&output, (const uint8_t *)data + size - sizeof(output), sizeof(output));
    gb.apu_output.sample_cycles = output.sample_cycles;
    gb.apu_output.cycles_since_render = output.cycles_since_render;
    gb.apu_output.sample_fraction = output.sample_fraction;
    memcpy(gb.apu_output.band_limited, output.band_limited, sizeof(output.band_limited));
    memcpy(gb.apu_output.dac_discharge, output.dac_discharge, sizeof(output.dac_discharge));
    memcpy(gb.apu_output.edge_triggered, output.edge_triggered, sizeof(output.edge_triggered));
    gb.apu_output.highpass_diff = output.highpass_diff;
    return true;
}

void retro_reset(void) { GB_reset(&gb); }
void retro_unload_game(void) { GB_free(&gb); }

/* The host calls these too, and there is nothing for them to do here. */
void retro_init(void) {}
void retro_deinit(void) {}
void retro_set_controller_port_device(unsigned port, unsigned device) { (void)port, (void)device; }
