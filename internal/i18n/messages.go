package i18n

// Message keys. The key of a download hint is also sent as its hint_code.
const (
	// Steam download hints.
	SteamAttentionDialog = "steam.attention_dialog"
	SteamStubAttention   = "steam.stub_attention"
	SteamRestartWaiting  = "steam.restart_waiting" // reason
	SteamRestarting      = "steam.restarting"
	SteamRemoveWaiting   = "steam.remove_waiting" // reason
	SteamRemoving        = "steam.removing"
	SteamDependencyFirst = "steam.dependency_first" // dependency name

	// Why a Steam client restart waits (argument of the hints above).
	BusyGameRunning    = "busy.game_running"    // game name
	BusyGameStarting   = "busy.game_starting"   // game name
	BusySteamApp       = "busy.steam_app"       // appid
	BusyStreaming      = "busy.streaming"       //
	BusyStreamStarting = "busy.stream_starting" //
	BusyStreamingLog   = "busy.streaming_log"   //
	BusyStreamUnknown  = "busy.stream_unknown"  // technical error

	// Steam "where to install" prompt.
	SteamPromptWhere   = "steam.prompt.where"    // game name
	SteamPromptSize    = "steam.prompt.size"     // Bytes
	SteamPromptFree    = "steam.prompt.free"     // Bytes
	SteamPromptNoSpace = "steam.prompt.no_space" // Bytes

	// Confirm prompt options.
	PromptOK     = "prompt.ok"
	PromptCancel = "prompt.cancel"
)

// catalog holds every message in every supported language.
var catalog = map[string]map[string]string{
	SteamAttentionDialog: {
		English: "No reaction from Steam yet: the client may be showing a dialog that needs a click on the PC.",
		French:  "Pas encore de réaction de Steam : le client affiche peut-être une fenêtre qui attend un clic sur le PC.",
	},
	SteamStubAttention: {
		English: "Steam has not picked up the install yet.",
		French:  "Steam n'a pas encore pris l'installation en charge.",
	},
	SteamRestartWaiting: {
		English: "Steam restarts to start the install as soon as no game or stream is running (%s).",
		French:  "Steam redémarrera pour lancer l'installation dès qu'aucun jeu ni stream ne sera en cours (%s).",
	},
	SteamRestarting: {
		English: "Restarting Steam to start the install.",
		French:  "Redémarrage de Steam pour lancer l'installation.",
	},
	SteamRemoveWaiting: {
		English: "Steam restarts to remove the game, without its dialog, as soon as no game or stream is running (%s).",
		French:  "Steam redémarrera pour supprimer le jeu, sans fenêtre de confirmation, dès qu'aucun jeu ni stream ne sera en cours (%s).",
	},
	SteamRemoving: {
		English: "Restarting Steam to remove the game.",
		French:  "Redémarrage de Steam pour supprimer le jeu.",
	},
	SteamDependencyFirst: {
		English: "Steam installs %s first.",
		French:  "Steam installe d'abord %s.",
	},

	BusyGameRunning: {
		English: "%s is running",
		French:  "%s est en cours",
	},
	BusyGameStarting: {
		English: "%s is about to start",
		French:  "%s va démarrer",
	},
	BusySteamApp: {
		English: "Steam app %d is running",
		French:  "le jeu Steam %d est lancé",
	},
	BusyStreaming: {
		English: "a Moonlight client is streaming from Sunshine",
		French:  "un client Moonlight est en stream sur Sunshine",
	},
	BusyStreamStarting: {
		English: "a Moonlight client is starting a stream from Sunshine",
		French:  "un client Moonlight démarre un stream sur Sunshine",
	},
	BusyStreamingLog: {
		English: "a Moonlight client is streaming from Sunshine (its log)",
		French:  "un client Moonlight est en stream sur Sunshine (d'après son journal)",
	},
	BusyStreamUnknown: {
		English: "cannot tell whether Sunshine is streaming (%s, log unreadable)",
		French:  "impossible de savoir si Sunshine est en stream (%s, journal illisible)",
	},

	SteamPromptWhere: {
		English: "Where to install %s?",
		French:  "Où installer %s ?",
	},
	SteamPromptSize: {
		English: "Estimated size: %s.",
		French:  "Taille estimée : %s.",
	},
	SteamPromptFree: {
		English: "%s free",
		French:  "%s libres",
	},
	SteamPromptNoSpace: {
		English: "Not enough space: %s needed",
		French:  "Espace insuffisant : %s nécessaires",
	},

	PromptOK: {
		English: "OK",
		French:  "OK",
	},
	PromptCancel: {
		English: "Cancel",
		French:  "Annuler",
	},
}
