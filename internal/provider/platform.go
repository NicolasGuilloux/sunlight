package provider

import "strings"

// platformNames are the display names of the usual Platform values.
var platformNames = map[string]string{
	"switch": "Nintendo Switch", "switch2": "Nintendo Switch 2",
	"nes": "NES", "snes": "Super Nintendo", "n64": "Nintendo 64", "gc": "GameCube", "gamecube": "GameCube",
	"wii": "Wii", "wiiu": "Wii U", "gb": "Game Boy", "gbc": "Game Boy Color", "gba": "Game Boy Advance",
	"nds": "Nintendo DS", "3ds": "Nintendo 3DS",
	"ps1": "PlayStation", "psx": "PlayStation", "ps2": "PlayStation 2", "ps3": "PlayStation 3",
	"psp": "PSP", "vita": "PS Vita",
	"genesis": "Mega Drive", "megadrive": "Mega Drive", "saturn": "Saturn", "dreamcast": "Dreamcast",
	"xbox": "Xbox", "pc": "PC",
}

// PlatformName is the display name of a Platform value: a known name, else
// the value with its first letter in upper case ("arcade": "Arcade").
func PlatformName(platform string) string {
	if platform == "" {
		return ""
	}
	if n, ok := platformNames[strings.ToLower(platform)]; ok {
		return n
	}
	return strings.ToUpper(platform[:1]) + platform[1:]
}
