package metadata

import "strings"

// labelNames translates IGDB genres, themes and game modes, so the labels of
// emulated games read like the Steam store's in the same language (and
// merge with them: "Indie" becomes the store's "Indépendant" in French).
var labelNames = map[string]map[string]string{
	"en": {
		"Role-playing (RPG)":                 "RPG",
		"Hack and slash/Beat 'em up":         "Hack and slash",
		"Real Time Strategy (RTS)":           "Real-time strategy",
		"Turn-based strategy (TBS)":          "Turn-based strategy",
		"Simulator":                          "Simulation",
		"Card & Board Game":                  "Card and board game",
		"Massively Multiplayer Online (MMO)": "MMO",
		"Single player":                      "Single-player",
		"Multiplayer":                        "Multi-player",
		"Co-operative":                       "Co-op",
		"Split screen":                       "Split screen",
	},
	"fr": {
		"Action":                             "Action",
		"Adventure":                          "Aventure",
		"Arcade":                             "Arcade",
		"Card & Board Game":                  "Cartes et plateau",
		"Fighting":                           "Combat",
		"Hack and slash/Beat 'em up":         "Beat'em all",
		"Indie":                              "Indépendant",
		"MOBA":                               "MOBA",
		"Music":                              "Musique",
		"Pinball":                            "Flipper",
		"Platform":                           "Plates-formes",
		"Point-and-click":                    "Point-and-click",
		"Puzzle":                             "Réflexion",
		"Quiz/Trivia":                        "Quiz",
		"Racing":                             "Course",
		"Real Time Strategy (RTS)":           "Stratégie en temps réel",
		"Role-playing (RPG)":                 "RPG",
		"Shooter":                            "Tir",
		"Simulator":                          "Simulation",
		"Sport":                              "Sport",
		"Strategy":                           "Stratégie",
		"Tactical":                           "Tactique",
		"Turn-based strategy (TBS)":          "Stratégie au tour par tour",
		"Visual Novel":                       "Visual novel",
		"Single player":                      "Solo",
		"Multiplayer":                        "Multijoueur",
		"Co-operative":                       "Coopération",
		"Split screen":                       "Écran partagé",
		"Massively Multiplayer Online (MMO)": "MMO",
		"Battle Royale":                      "Battle royale",
	},
}

func translate(name, lang string) string {
	l := strings.ToLower(lang)
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	if v, ok := labelNames[l][name]; ok {
		return v
	}
	if v, ok := labelNames["en"][name]; ok {
		return v
	}
	return name
}
