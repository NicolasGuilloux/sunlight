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
	BusyGameRunning        = "busy.game_running"         // game name
	BusyGameStarting       = "busy.game_starting"        // game name
	BusySteamApp           = "busy.steam_app"            // appid
	BusyStreaming          = "busy.streaming"            //
	BusyStreamStarting     = "busy.stream_starting"      //
	BusyStreamingLog       = "busy.streaming_log"        //
	BusyStreamUnknown      = "busy.stream_unknown"       // technical error
	BusySunshineApp        = "busy.sunshine_app"         // app command
	BusySunshineAppUnknown = "busy.sunshine_app_unknown" // technical error

	// Sunshine status (GET /v1/sunshine).
	SunshineOK            = "sunshine.ok"
	SunshineInternalError = "sunshine.internal_error" // clock time
	SunshineBadAnswer     = "sunshine.bad_answer"
	SunshineDown          = "sunshine.down" // port
	SunshineRestarting    = "sunshine.restarting"
	SunshineNotSupported  = "sunshine.not_supported"

	// Steam "where to install" prompt.
	SteamPromptWhere   = "steam.prompt.where"    // game name
	SteamPromptSize    = "steam.prompt.size"     // Bytes
	SteamPromptFree    = "steam.prompt.free"     // Bytes
	SteamPromptNoSpace = "steam.prompt.no_space" // Bytes

	// Why a game launch failed (Session.Error, from its error_code).
	LaunchSteamNoResponse  = "launch.steam_not_responding"
	LaunchSteamLoggedOff   = "launch.steam_logged_off"
	LaunchStartTimeout     = "launch.start_timeout"
	LaunchSteamWaitingUser = "launch.steam_waiting_user" // what Steam waits for (Text)
	LaunchSteamAttention   = "launch.steam_attention"    // what Steam waits for (Text)
	LaunchWaitEula         = "launch.wait.eula"
	LaunchWaitOther        = "launch.wait.other" // Steam's step name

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

	BusySunshineApp: {
		English: "Sunshine runs an app (%s)",
		French:  "Sunshine exécute une application (%s)",
	},
	BusySunshineAppUnknown: {
		English: "cannot tell whether Sunshine runs an app (%s)",
		French:  "impossible de savoir si Sunshine exécute une application (%s)",
	},

	SunshineOK: {
		English: "Sunshine is running.",
		French:  "Sunshine fonctionne.",
	},
	SunshineInternalError: {
		English: "Sunshine is stuck on an internal error (since %s): launching a game fails until it restarts.",
		French:  "Sunshine est bloqué sur une erreur interne (depuis %s) : le lancement d'un jeu échoue tant qu'il n'a pas redémarré.",
	},
	SunshineBadAnswer: {
		English: "Sunshine answers, but not with a valid response: it may need a restart.",
		French:  "Sunshine répond, mais pas avec une réponse valide : il faut peut-être le redémarrer.",
	},
	SunshineDown: {
		English: "Sunshine does not answer (port %d).",
		French:  "Sunshine ne répond pas (port %d).",
	},
	SunshineRestarting: {
		English: "Sunshine is restarting.",
		French:  "Sunshine redémarre.",
	},
	SunshineNotSupported: {
		English: "Sunlight cannot restart Sunshine on this PC (see --sunshine-restart-cmd).",
		French:  "Sunlight ne sait pas redémarrer Sunshine sur ce PC (voir --sunshine-restart-cmd).",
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

	LaunchSteamNoResponse: {
		English: "Steam did not start the game: the Steam client does not answer commands. Restart Steam on the PC, then try again.",
		French:  "Steam n'a pas lancé le jeu : le client Steam ne répond plus aux commandes. Redémarrez Steam sur le PC, puis réessayez.",
	},
	LaunchSteamLoggedOff: {
		English: "Steam did not start the game: the Steam client is logged off. Restart Steam on the PC (or log in again), then try again.",
		French:  "Steam n'a pas lancé le jeu : le client Steam est déconnecté de son compte. Redémarrez Steam sur le PC (ou reconnectez-vous), puis réessayez.",
	},
	LaunchStartTimeout: {
		English: "The game did not start in time.",
		French:  "Le jeu n'a pas démarré à temps.",
	},
	LaunchSteamWaitingUser: {
		English: "Steam did not start the game: it waited for %s on the PC.",
		French:  "Steam n'a pas lancé le jeu : il attendait %s sur le PC.",
	},
	LaunchSteamAttention: {
		English: "Steam waits for %s on the PC: show the stream to answer.",
		French:  "Steam attend %s sur le PC : affichez le stream pour répondre.",
	},
	LaunchWaitEula: {
		English: "the acceptance of the game's license agreement",
		French:  "l'acceptation du contrat de licence du jeu",
	},
	LaunchWaitOther: {
		English: "an answer (%s)",
		French:  "une réponse (%s)",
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
