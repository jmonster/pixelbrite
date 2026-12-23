package adapter

import (
	"path"
	"slices"
	"strings"
)

// System is a console whose games an emulator can play.
type System struct {
	// ID is how manifests and Pixel Brite's libraries name it.
	ID, Name string
	// Files are the extensions its games come with, in lower case and without
	// the dot.
	Files []string
	// Achievements is its number at RetroAchievements.
	Achievements int
}

// Systems are the consoles an emulator can be for.
var Systems = []System{
	{"nes", "NES", []string{"nes", "fds"}, 7},
	{"snes", "Super Nintendo", []string{"sfc", "smc"}, 3},
	{"n64", "Nintendo 64", []string{"z64", "n64", "v64"}, 2},
	{"gamecube", "GameCube", []string{"iso", "gcm", "gcz", "rvz", "wia", "ciso"}, 16},
	{"wii", "Wii", []string{"iso", "wbfs", "gcz", "rvz", "wia", "ciso"}, 19},
	{"wiiu", "Wii U", []string{"wud", "wux"}, 20},
	{"gb", "Game Boy", []string{"gb", "gbc"}, 4},
	{"gbc", "Game Boy Color", []string{"gbc", "gb"}, 6},
	{"gba", "Game Boy Advance", []string{"gba"}, 5},
	{"nds", "Nintendo DS", []string{"nds"}, 18},
	{"3ds", "Nintendo 3DS", []string{"3ds", "cci", "cxi", "3dsx", "cia"}, 62},
	{"gamewatch", "Game & Watch", []string{"mgw"}, 60},
	{"genesis", "Sega Genesis", []string{"gen", "md", "smd"}, 1},
	{"sms", "Sega Master System", []string{"sms"}, 11},
	{"gg", "Sega Game Gear", []string{"gg"}, 15},
	{"32x", "Sega 32X", []string{"32x"}, 10},
	{"saturn", "Sega Saturn", []string{"chd"}, 39},
	{"dreamcast", "Dreamcast", []string{"chd"}, 40},
	{"psx", "PlayStation", []string{"chd", "pbp"}, 12},
	{"ps2", "PlayStation 2", []string{"iso", "chd", "cso"}, 21},
	{"psp", "PSP", []string{"iso", "cso", "chd", "pbp"}, 41},
	{"pce", "TurboGrafx-16", []string{"pce"}, 8},
	{"a26", "Atari 2600", []string{"a26"}, 25},
	{"a78", "Atari 7800", []string{"a78"}, 51},
}

// SystemByID finds the console an ID names.
func SystemByID(id string) (System, bool) {
	i := slices.IndexFunc(Systems, func(s System) bool { return s.ID == id })
	if i < 0 {
		return System{}, false
	}
	return Systems[i], true
}

// fileExtension is name's extension as Systems and manifests write it.
func fileExtension(name string) string {
	_, extension, _ := strings.Cut(path.Ext(name), ".")
	return strings.ToLower(extension)
}
