package i18n

import "testing"

func TestNegotiate(t *testing.T) {
	for _, c := range []struct{ query, accept, def, want string }{
		{"", "", "", "en"},
		{"", "", "fr", "fr"},
		{"", "", "de", "en"},
		{"fr", "en", "en", "fr"},
		{"de", "fr-FR", "en", "fr"},
		{"", "fr-CA,fr;q=0.9,en;q=0.8", "en", "fr"},
		{"", "de-DE, en-GB;q=0.7", "fr", "en"},
		{"", "de-DE", "fr", "fr"},
		{"", "fr;q=0, en", "fr", "en"},
		{"FR_fr", "", "en", "fr"},
	} {
		if got := Negotiate(c.query, c.accept, c.def); got != c.want {
			t.Errorf("Negotiate(%q, %q, %q) = %q, want %q", c.query, c.accept, c.def, got, c.want)
		}
	}
}

func TestText(t *testing.T) {
	txt := New(SteamRemoveWaiting, New(BusyGameRunning, "Hades"))
	if got := txt.String("en"); got != "Steam restarts to remove the game, without its dialog, as soon as no game or stream is running (Hades is running)." {
		t.Errorf("en %q", got)
	}
	if got := txt.String("fr-FR"); got != "Steam redémarrera pour supprimer le jeu, sans fenêtre de confirmation, dès qu'aucun jeu ni stream ne sera en cours (Hades est en cours)." {
		t.Errorf("fr %q", got)
	}
	if got := New(SteamPromptSize, Bytes(13e9)).String("fr"); got != "Taille estimée : 13 Go." {
		t.Errorf("bytes %q", got)
	}
	if got := Raw("Mon jeu").String("en"); got != "Mon jeu" {
		t.Errorf("raw %q", got)
	}
	if !Raw("").IsZero() || (Text{}).Ptr() != nil || New("unknown.key").String("fr") != "unknown.key" {
		t.Error("empty and unknown texts")
	}
}

// Every message exists in every language, with the same verbs.
func TestCatalogComplete(t *testing.T) {
	for key, m := range catalog {
		en, ok := m[English]
		if !ok {
			t.Errorf("%s: no English", key)
		}
		for _, l := range []string{French} {
			s, ok := m[l]
			if !ok {
				t.Errorf("%s: no %s", key, l)
				continue
			}
			if verbs(s) != verbs(en) {
				t.Errorf("%s: %s verbs %q, English %q", key, l, verbs(s), verbs(en))
			}
		}
	}
}

func verbs(s string) string {
	var v []byte
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '%' {
			v = append(v, s[i+1])
			i++
		}
	}
	return string(v)
}

func TestFormatBytes(t *testing.T) {
	const gb = 1e9
	for n, want := range map[int64]string{512: "512 o", 1500: "1,5 Ko", 412 * gb: "412 Go", 3 * gb / 2: "1,5 Go", 2000 * gb: "2 To",
		// Mewenn's free space: 6.5 TB, as Apple platforms show it (5.9 TiB).
		6_501_000_000_000: "6,5 To"} {
		if got := FormatBytes(n, "fr"); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", n, got, want)
		}
	}
	if got := FormatBytes(412*gb, "en"); got != "412 GB" {
		t.Errorf("english %q", got)
	}
}
